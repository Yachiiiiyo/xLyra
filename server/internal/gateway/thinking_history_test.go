package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"xlyra/server/internal/upstream"
)

func jsonPayload(t *testing.T, raw string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return payload
}

func TestStripThinkingHistory(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, in, want string }{
		{
			name: "messages tool loop with extended thinking",
			in:   `{"thinking":{"type":"enabled","budget_tokens":2048},"messages":[{"role":"user","content":"q"},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"s"},{"type":"redacted_thinking","data":"d"},{"type":"tool_use","id":"u","name":"n","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"u","content":"r"}]}]}`,
			want: `{"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"q"},{"role":"assistant","content":[{"type":"tool_use","id":"u","name":"n","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"u","content":"r"}]}]}`,
		},
		{
			name: "messages keeps adaptive thinking and drops emptied turns",
			in:   `{"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"q"},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"s"}]},{"role":"user","content":"again"}]}`,
			want: `{"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"q"},{"role":"user","content":"again"}]}`,
		},
		{
			name: "responses",
			in:   `{"input":[{"role":"user","content":"q"},{"type":"reasoning","id":"rs_1","encrypted_content":"x"},{"type":"item_reference","id":"rs_2"},{"type":"item_reference","id":"msg_9"},{"type":"function_call","id":"fc_1","call_id":"c","name":"n","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"o"},{"type":"compaction","encrypted_content":"keep"}]}`,
			want: `{"input":[{"role":"user","content":"q"},{"type":"item_reference","id":"msg_9"},{"type":"function_call","call_id":"c","name":"n","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"o"},{"type":"compaction","encrypted_content":"keep"}]}`,
		},
		{
			name: "chat keeps readable reasoning",
			in:   `{"messages":[{"role":"assistant","content":"a","reasoning_content":"r","reasoning_details":[{"data":"x"}],"tool_calls":[{"id":"c","thought_signature":"s","extra_content":{"google":{"thought_signature":"s"}}}]}]}`,
			want: `{"messages":[{"role":"assistant","content":"a","reasoning_content":"r","tool_calls":[{"id":"c","thought_signature":"skip_thought_signature_validator","extra_content":{"google":{"thought_signature":"skip_thought_signature_validator"}}}]}]}`,
		},
		{
			name: "gemini",
			in:   `{"contents":[{"role":"user","parts":[{"text":"q"}]},{"role":"model","parts":[{"text":"t","thought":true},{"text":"a","thoughtSignature":"s"},{"functionCall":{"name":"f"}},{"functionCall":{"name":"g"}}]}]}`,
			want: `{"contents":[{"role":"user","parts":[{"text":"q"}]},{"role":"model","parts":[{"text":"a"},{"functionCall":{"name":"f"},"thoughtSignature":"skip_thought_signature_validator"},{"functionCall":{"name":"g"}}]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := jsonPayload(t, tc.in)
			got, changed := stripThinkingHistory(payload)
			if !changed || !reflect.DeepEqual(got, jsonPayload(t, tc.want)) {
				raw, _ := json.Marshal(got)
				t.Fatalf("changed = %v, got %s", changed, raw)
			}
			if !reflect.DeepEqual(payload, jsonPayload(t, tc.in)) {
				t.Fatal("the source payload was modified")
			}
			if again, changed := stripThinkingHistory(got); changed && tc.name != "chat keeps readable reasoning" {
				t.Fatalf("second pass changed the payload: %v", again)
			}
		})
	}

	for _, raw := range []string{
		`{"messages":[{"role":"user","content":"signature thinking"},{"role":"assistant","content":"a"}]}`,
		`{"input":"hi"}`,
		`{"input":[{"type":"function_call","id":"fc_1","call_id":"c"}]}`,
		`{"contents":[{"role":"model","parts":[{"text":"a"}]}]}`,
	} {
		if _, changed := stripThinkingHistory(jsonPayload(t, raw)); changed {
			t.Fatalf("nothing to strip in %s", raw)
		}
	}
}

func TestThinkingHistoryRejected(t *testing.T) {
	t.Parallel()

	for message, want := range map[string]bool{
		"messages.1.content.0: Invalid `signature` in `thinking` block":                                                     true,
		"messages.1.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation.":    true,
		"messages.3.content.0: `thinking` or `redacted_thinking` blocks in the latest assistant message cannot be modified": true,
		"The encrypted content gAAA could not be verified. Reason: Encrypted content could not be decrypted or parsed.":     true,
		"Item with id 'rs_123' not found. Items are not persisted when `store` is set to false.":                            true,
		"Item 'fc_1' of type 'function_call' was provided without its required 'reasoning' item: 'rs_1'.":                   true,
		"Function call is missing a thought_signature in functionCall parts.":                                               true,
		"Thought signature is not valid.":                                       true,
		"thinking.budget_tokens: Input should be greater than or equal to 1024": false,
		"Input text data may contain inappropriate content.":                    false,
		"Item with id 'msg_123' not found.":                                     false,
	} {
		result := gatewayAttemptResult{statusCode: http.StatusBadRequest, upstreamFailure: upstream.Failure{Message: message}}
		if got := thinkingHistoryRejected(result); got != want {
			t.Errorf("%q = %v, want %v", message, got, want)
		}
		result.responseStarted = true
		if thinkingHistoryRejected(result) {
			t.Errorf("%q was retried after output started", message)
		}
	}
	if !thinkingHistoryRejected(gatewayAttemptResult{upstreamErrorCode: "invalid_encrypted_content"}) {
		t.Error("the error code alone was not recognized")
	}
}

func TestCanRetryWithoutThinking(t *testing.T) {
	t.Parallel()

	rejected := gatewayAttemptResult{errorMessage: "Invalid signature in thinking block"}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	later := time.Now().Add(time.Minute)
	for name, tc := range map[string]struct {
		ctx      context.Context
		found    bool
		deadline time.Time
		want     bool
	}{
		"ready":          {context.Background(), true, later, true},
		"no deadline":    {context.Background(), true, time.Time{}, true},
		"nothing to cut": {context.Background(), false, later, false},
		"cancelled":      {cancelled, true, later, false},
		"no budget left": {context.Background(), true, time.Now().Add(time.Second), false},
	} {
		if got := canRetryWithoutThinking(tc.ctx, &thinkingHistory{found: tc.found}, rejected, tc.deadline); got != tc.want {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
}

const (
	rejectedEncryptedContent = `{"error":{"message":"The encrypted content could not be verified.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`
	rejectedSignature        = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid ` + "`signature` in `thinking`" + ` block"}}`
	thinkingResponsesOK      = `{"id":"resp_1","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"fine"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
	thinkingMessagesOK       = `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"fine"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`
)

func TestRouteGroupRetriesWithoutForeignReasoning(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t,
		attemptSite{slug: "a", models: []string{"m-a"}, endpoints: `"openai-response"`, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError)}},
		attemptSite{slug: "b", models: []string{"m-b"}, endpoints: `"openai-response"`, replies: []attemptReply{failing(http.StatusBadRequest, rejectedEncryptedContent), {body: thinkingResponsesOK}}},
	)
	f.member("m-a")
	f.member("m-b")

	recorder := f.responses(context.Background(), `{"model":"team-model","input":[{"role":"user","content":"q"},{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"gAAA"},{"type":"message","id":"msg_0","role":"assistant","content":[{"type":"output_text","text":"a"}]},{"role":"user","content":"next"}]}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got, want := f.calls(), []string{"a m-a@a sk-test-a", "a m-a@a sk-test-a", "b m-b@b sk-test-b", "b m-b@b sk-test-b"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for index, want := range []bool{true, true, true, false} {
		if _, found := stripThinkingHistory(f.payloads[index]); found != want {
			t.Errorf("call %d carries reasoning = %v, want %v", index, found, want)
		}
	}
	for _, event := range f.events() {
		if len(event) > 10 && event[:10] == "cooldown b" {
			t.Fatalf("the rejection cooled the seat: %s", event)
		}
	}
}

func TestMessagesRetriesOnceWithoutForeignThinking(t *testing.T) {
	t.Parallel()

	body := `{"model":"m-a","max_tokens":64,"messages":[{"role":"user","content":"q"},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"other"},{"type":"text","text":"a"}]},{"role":"user","content":"next"}]}`
	for name, tc := range map[string]struct {
		replies []attemptReply
		status  int
		calls   int
	}{
		"recovers":       {[]attemptReply{failing(http.StatusBadRequest, rejectedSignature), {body: thinkingMessagesOK}}, http.StatusOK, 2},
		"stops at two":   {[]attemptReply{failing(http.StatusBadRequest, rejectedSignature)}, http.StatusBadRequest, 2},
		"other failures": {[]attemptReply{failing(http.StatusBadRequest, attemptBadRequest)}, http.StatusBadRequest, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAttemptFixture(t, attemptSite{slug: "a", models: []string{"m-a"}, endpoints: `"anthropic-messages"`, replies: tc.replies})
			recorder := httptest.NewRecorder()
			f.handler.Messages(recorder, f.request(context.Background(), gatewayEndpointMessages, "application/json", body))
			if recorder.Code != tc.status || len(f.payloads) != tc.calls {
				t.Fatalf("status = %d, calls = %d, body = %s, events = %v", recorder.Code, len(f.payloads), recorder.Body.String(), f.events())
			}
			if _, found := stripThinkingHistory(f.payloads[0]); !found {
				t.Fatal("the first call must carry the original thinking")
			}
		})
	}
}
