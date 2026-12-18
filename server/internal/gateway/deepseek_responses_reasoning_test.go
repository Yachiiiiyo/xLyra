package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	routeengine "xlyra/server/internal/router"
)

func decodeResponsesSSEEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, frame := range strings.Split(body, "\n\n") {
		frame = strings.TrimSpace(frame)
		if frame == "" {
			continue
		}
		var dataLine string
		for _, line := range strings.Split(frame, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "data:") {
				dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		if dataLine == "" || dataLine == "[DONE]" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(dataLine), &payload); err != nil {
			t.Fatalf("decode sse event %q: %v", dataLine, err)
		}
		events = append(events, payload)
	}
	return events
}

func firstReasoningTextFromItem(t *testing.T, item map[string]any) string {
	t.Helper()
	if item["type"] != "reasoning" {
		t.Fatalf("item type = %#v, want reasoning", item["type"])
	}
	content, ok := item["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("reasoning item missing content: %#v", item)
	}
	part, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("reasoning content[0] = %#v", content[0])
	}
	if part["type"] != "reasoning_text" {
		t.Fatalf("reasoning content[0].type = %#v, want reasoning_text", part["type"])
	}
	return rawStringFromAny(part["text"])
}

func TestProxyCanonicalStreamChatReasoningToResponsesStandardLifecycle(t *testing.T) {
	t.Parallel()

	callID := "call_chat_to_responses_lifecycle"
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_reason_1","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":" "}}]}`,
		`data: {"id":"chatcmpl_reason_1","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"reasoning_content":"check "}}]}`,
		`data: {"id":"chatcmpl_reason_1","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"reasoning":"tool"}}]}`,
		`data: {"id":"chatcmpl_reason_1","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"` + callID + `","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"go\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl_reason_1","created":1710000000,"model":"model-a","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	rec, capture, started, err := proxyCanonicalStreamTest(t, stream, canonicalProtocolOpenAIChat, canonicalProtocolOpenAIResponses, canonicalStreamOptions{IncludeUsage: true, RequireUsage: true})
	if err != nil {
		t.Fatalf("proxyCanonicalStream returned error: %v", err)
	}
	if !started || !capture.streamCompleted {
		t.Fatalf("stream incomplete: started=%v capture=%+v", started, capture)
	}

	events := decodeResponsesSSEEvents(t, rec.Body.String())
	reasoningAddedIdx := -1
	reasoningPartAddedIdx := -1
	reasoningDoneIdx := -1
	functionAddedIdx := -1
	var deltas strings.Builder
	var reasoningDoneItem map[string]any
	for idx, ev := range events {
		evType := anyString(ev["type"])
		switch evType {
		case "response.output_item.added":
			item, _ := ev["item"].(map[string]any)
			switch anyString(item["type"]) {
			case "reasoning":
				reasoningAddedIdx = idx
				if item["status"] != "in_progress" {
					t.Fatalf("reasoning added status = %#v, want in_progress", item["status"])
				}
			case "function_call":
				functionAddedIdx = idx
			}
		case "response.content_part.added":
			part, _ := ev["part"].(map[string]any)
			if anyString(part["type"]) == "reasoning_text" {
				reasoningPartAddedIdx = idx
			}
		case "response.reasoning_text.delta":
			if anyString(ev["item_id"]) == "" {
				t.Fatalf("reasoning_text.delta missing item_id: %#v", ev)
			}
			deltas.WriteString(rawStringFromAny(ev["delta"]))
		case "response.reasoning_delta":
			t.Fatalf("unexpected non-standard response.reasoning_delta event: %#v", ev)
		case "response.output_item.done":
			item, _ := ev["item"].(map[string]any)
			if anyString(item["type"]) == "reasoning" {
				reasoningDoneIdx = idx
				reasoningDoneItem = item
			}
		}
	}

	if reasoningAddedIdx < 0 || reasoningPartAddedIdx < 0 || reasoningDoneIdx < 0 || functionAddedIdx < 0 {
		t.Fatalf("missing expected lifecycle events: added=%d part=%d done=%d fn=%d body=%s", reasoningAddedIdx, reasoningPartAddedIdx, reasoningDoneIdx, functionAddedIdx, rec.Body.String())
	}
	if !(reasoningAddedIdx < reasoningPartAddedIdx && reasoningPartAddedIdx < reasoningDoneIdx && reasoningDoneIdx < functionAddedIdx) {
		t.Fatalf("invalid event order: reasoningAdded=%d partAdded=%d reasoningDone=%d functionAdded=%d", reasoningAddedIdx, reasoningPartAddedIdx, reasoningDoneIdx, functionAddedIdx)
	}
	if got := deltas.String(); got != " check tool" {
		t.Fatalf("joined reasoning_text.delta = %q, want %q", got, " check tool")
	}
	if got := firstReasoningTextFromItem(t, reasoningDoneItem); got != " check tool" {
		t.Fatalf("reasoning done text = %q, want %q", got, " check tool")
	}
}

func TestDeepSeekResponsesHydratesReasoningFromChatToResponsesStreamCache(t *testing.T) {
	t.Parallel()

	callID := "call_cross_site_chat_to_deepseek_responses"
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_handoff","created":1710000000,"model":"deepseek-flash","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"plan before calling lookup"}}]}`,
		`data: {"id":"chatcmpl_handoff","created":1710000000,"model":"deepseek-flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"` + callID + `","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`,
		`data: {"id":"chatcmpl_handoff","created":1710000000,"model":"deepseek-flash","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	chatAdapter := openAIChatProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIResponses}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	recorder := httptest.NewRecorder()
	capture, started, err := chatAdapter.ProxyStream(context.Background(), recorder, resp, time.Now(), routeengine.Candidate{})
	if err != nil || !started || !capture.streamCompleted {
		t.Fatalf("chat->responses stream failed: err=%v started=%v capture=%+v", err, started, capture)
	}

	candidate := routeengine.Candidate{
		Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
		Model: routeengine.CandidateModel{UpstreamName: "deepseek-flash", SupportedEndpointTypes: []string{"openai-response"}},
	}
	request := gatewayRequest{
		DownstreamPath: gatewayEndpointResponses,
		Payload: map[string]any{
			"model": "deepseek-flash",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "check status"},
				map[string]any{"type": "function_call", "call_id": callID, "name": "lookup", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": callID, "output": "ok"},
			},
		},
	}
	responsesAdapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
	upstream, err := responsesAdapter.BuildUpstreamPayload(request, candidate)
	if err != nil {
		t.Fatalf("BuildUpstreamPayload returned error: %v", err)
	}

	items := upstream["input"].([]any)
	if len(items) != 4 {
		t.Fatalf("input length = %d, want 4: %#v", len(items), items)
	}
	reasoning := items[1].(map[string]any)
	if _, hasID := reasoning["id"]; hasID {
		t.Fatalf("synthesized reasoning must not fabricate id: %#v", reasoning)
	}
	if got := firstReasoningTextFromItem(t, reasoning); got != "plan before calling lookup" {
		t.Fatalf("hydrated reasoning_text = %q, want cached reasoning", got)
	}
	if items[2].(map[string]any)["call_id"] != callID {
		t.Fatalf("expected function_call after hydrated reasoning: %#v", items[2])
	}
}

func TestDeepSeekResponsesHydratesReasoningFromChatPassthroughStreamCache(t *testing.T) {
	t.Parallel()

	callID := "call_chat_passthrough_to_deepseek_responses"
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_pass","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"passthrough thought"}}]}`,
		`data: {"id":"chatcmpl_pass","created":1710000000,"model":"model-a","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"` + callID + `","type":"function","function":{"name":"run","arguments":"{}"}}]}}]}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	chatAdapter := openAIChatProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIChat}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	recorder := httptest.NewRecorder()
	if _, _, err := chatAdapter.ProxyStream(context.Background(), recorder, resp, time.Now(), routeengine.Candidate{}); err != nil {
		t.Fatalf("ProxyStream returned error: %v", err)
	}

	candidate := routeengine.Candidate{
		Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
		Model: routeengine.CandidateModel{UpstreamName: "deepseek-v4-pro", SupportedEndpointTypes: []string{"openai-response"}},
	}
	request := gatewayRequest{
		DownstreamPath: gatewayEndpointResponses,
		Payload: map[string]any{
			"model": "deepseek-v4-pro",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "hi"},
				map[string]any{"type": "function_call", "call_id": callID, "name": "run", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": callID, "output": "done"},
			},
		},
	}
	responsesAdapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
	upstream, err := responsesAdapter.BuildUpstreamPayload(request, candidate)
	if err != nil {
		t.Fatalf("BuildUpstreamPayload returned error: %v", err)
	}
	items := upstream["input"].([]any)
	if len(items) != 4 {
		t.Fatalf("input length = %d, want 4: %#v", len(items), items)
	}
	if got := firstReasoningTextFromItem(t, items[1].(map[string]any)); got != "passthrough thought" {
		t.Fatalf("hydrated reasoning_text = %q, want passthrough thought", got)
	}
}

func TestDeepSeekResponsesNormalizesSummaryOnlyMisorderedAndMissingReasoning(t *testing.T) {
	t.Parallel()

	candidate := routeengine.Candidate{
		Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
		Model: routeengine.CandidateModel{UpstreamName: "deepseek-v4-flash", SupportedEndpointTypes: []string{"openai-response"}},
	}
	request := gatewayRequest{
		DownstreamPath: gatewayEndpointResponses,
		Payload: map[string]any{
			"model": "deepseek-v4-flash",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "turn 1"},
				map[string]any{
					"type":              "reasoning",
					"id":                "rs_summary_only",
					"summary":           []any{map[string]any{"type": "summary_text", "text": "from summary"}},
					"encrypted_content": "foreign-encrypted",
				},
				map[string]any{"type": "message", "role": "assistant", "content": "reply 1"},
				map[string]any{"type": "message", "role": "user", "content": "turn 2"},
				map[string]any{"type": "function_call", "call_id": "call_order", "name": "lookup", "arguments": "{}"},
				map[string]any{
					"type":    "reasoning",
					"id":      "rs_late",
					"content": []any{map[string]any{"type": "reasoning_text", "text": "   "}},
					"summary": []any{map[string]any{"type": "summary_text", "text": "late summary"}},
				},
				map[string]any{"type": "function_call_output", "call_id": "call_order", "output": "res"},
				map[string]any{"type": "function_call", "call_id": "call_uncached_missing", "name": "write", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "call_uncached_missing", "output": "ok"},
			},
		},
	}

	adapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
	upstream, err := adapter.BuildUpstreamPayload(request, candidate)
	if err != nil {
		t.Fatalf("BuildUpstreamPayload returned error: %v", err)
	}

	items := upstream["input"].([]any)
	if len(items) != 10 {
		t.Fatalf("input length = %d, want 10: %#v", len(items), items)
	}

	if got := firstReasoningTextFromItem(t, items[1].(map[string]any)); got != "from summary" {
		t.Fatalf("summary-only reasoning_text = %q, want from summary", got)
	}

	reorderedReasoning := items[4].(map[string]any)
	if reorderedReasoning["id"] != "rs_late" {
		t.Fatalf("expected rs_late reordered before function_call, got %#v", reorderedReasoning)
	}
	if got := firstReasoningTextFromItem(t, reorderedReasoning); got != "late summary" {
		t.Fatalf("blank reasoning_text backfill = %q, want late summary", got)
	}
	if items[5].(map[string]any)["call_id"] != "call_order" {
		t.Fatalf("expected call_order after reordered reasoning, got %#v", items[5])
	}

	synthesized := items[7].(map[string]any)
	if _, hasID := synthesized["id"]; hasID {
		t.Fatalf("synthesized placeholder must not carry id: %#v", synthesized)
	}
	if got := firstReasoningTextFromItem(t, synthesized); got != deepSeekSyntheticReasoningPlaceholder {
		t.Fatalf("placeholder reasoning_text = %q, want %q", got, deepSeekSyntheticReasoningPlaceholder)
	}
	if items[8].(map[string]any)["call_id"] != "call_uncached_missing" {
		t.Fatalf("expected call_uncached_missing after placeholder, got %#v", items[8])
	}
}

func TestDeepSeekResponsesSkipsReasoningSynthesisWhenThinkingDisabledOrChatDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		model   string
		payload map[string]any
	}{
		{
			name:  "reasoning effort none",
			model: "deepseek-v4-pro",
			payload: map[string]any{
				"model":     "deepseek-v4-pro",
				"reasoning": map[string]any{"effort": "none"},
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": "hi"},
					map[string]any{"type": "message", "id": "item_drop", "role": "assistant", "content": "ok"},
				},
			},
		},
		{
			name:  "thinking disabled",
			model: "deepseek-v4-flash",
			payload: map[string]any{
				"model":    "deepseek-v4-flash",
				"thinking": map[string]any{"type": "disabled"},
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": "hi"},
					map[string]any{"type": "message", "id": "item_drop", "role": "assistant", "content": "ok"},
				},
			},
		},
		{
			name:  "deepseek-chat default",
			model: "deepseek-chat",
			payload: map[string]any{
				"model": "deepseek-chat",
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": "hi"},
					map[string]any{"type": "message", "id": "item_drop", "role": "assistant", "content": "ok"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			candidate := routeengine.Candidate{
				Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
				Model: routeengine.CandidateModel{UpstreamName: tc.model, SupportedEndpointTypes: []string{"openai-response"}},
			}
			request := gatewayRequest{DownstreamPath: gatewayEndpointResponses, Payload: tc.payload}
			adapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
			upstream, err := adapter.BuildUpstreamPayload(request, candidate)
			if err != nil {
				t.Fatalf("BuildUpstreamPayload error: %v", err)
			}
			items := upstream["input"].([]any)
			if len(items) != 2 {
				t.Fatalf("expected no synthetic reasoning item, got %#v", items)
			}
			if _, ok := items[1].(map[string]any)["id"]; ok {
				t.Fatalf("non-msg_ message id should still be stripped: %#v", items[1])
			}
		})
	}
}

func TestChatToDeepSeekResponsesCrossProtocolSynthesizesReasoning(t *testing.T) {
	t.Parallel()

	canonical, err := canonicalRequestFromOpenAIChatPayload(map[string]any{
		"model": "deepseek-v4-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "check"},
			map[string]any{
				"role":    "assistant",
				"content": "",
				"tool_calls": []any{
					map[string]any{
						"id":       "call_chat_to_ds_resp",
						"type":     "function",
						"function": map[string]any{"name": "lookup", "arguments": "{}"},
					},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "call_chat_to_ds_resp", "content": "ok"},
		},
	}, "deepseek-v4-pro")
	if err != nil {
		t.Fatalf("canonicalRequestFromOpenAIChatPayload: %v", err)
	}
	candidate := routeengine.Candidate{
		Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
		Model: routeengine.CandidateModel{UpstreamName: "deepseek-v4-pro", SupportedEndpointTypes: []string{"openai-response"}},
	}
	request := gatewayRequest{
		DownstreamPath: gatewayEndpointChatCompletions,
		Canonical:      &canonical,
	}
	adapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
	upstream, err := adapter.BuildUpstreamPayload(request, candidate)
	if err != nil {
		t.Fatalf("BuildUpstreamPayload: %v", err)
	}
	items := upstream["input"].([]any)
	if len(items) != 5 {
		t.Fatalf("input length = %d, want 5: %#v", len(items), items)
	}
	if got := firstReasoningTextFromItem(t, items[1].(map[string]any)); got != deepSeekSyntheticReasoningPlaceholder {
		t.Fatalf("synthesized reasoning_text = %q, want %q", got, deepSeekSyntheticReasoningPlaceholder)
	}
	if items[2].(map[string]any)["role"] != "assistant" {
		t.Fatalf("expected assistant message after reasoning, got %#v", items[2])
	}
	if items[3].(map[string]any)["type"] != "function_call" {
		t.Fatalf("expected function_call in same assistant turn, got %#v", items[3])
	}
	if items[4].(map[string]any)["type"] != "function_call_output" {
		t.Fatalf("expected function_call_output at end, got %#v", items[4])
	}
}

func TestDeepSeekResponsesTreatsItemReferenceAndRolelessMessageAsBoundaries(t *testing.T) {
	t.Parallel()

	candidate := routeengine.Candidate{
		Site:  routeengine.CandidateSite{SiteType: "deepseek", BaseURL: "https://api.deepseek.com"},
		Model: routeengine.CandidateModel{UpstreamName: "deepseek-v4-pro", SupportedEndpointTypes: []string{"openai-response"}},
	}
	request := gatewayRequest{
		DownstreamPath: gatewayEndpointResponses,
		Payload: map[string]any{
			"model": "deepseek-v4-pro",
			"input": []any{
				map[string]any{"type": "item_reference", "id": "item_ref_1"},
				map[string]any{"type": "message", "content": "implicit user"},
			},
		},
	}
	adapter := newOpenAIResponsesProtocolAdapterForCandidate(request, candidate)
	upstream, err := adapter.BuildUpstreamPayload(request, candidate)
	if err != nil {
		t.Fatalf("BuildUpstreamPayload: %v", err)
	}
	items := upstream["input"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected no synthetic reasoning for boundary items, got %#v", items)
	}
}

func TestResponsesStreamEncoderEncryptedReasoningFallbackAndSummaryLifecycle(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	capture := &streamCaptureState{}
	encoder := newOpenAIResponsesStreamEncoder(canonicalStreamOptions{}, rec, capture)
	for _, event := range []canonicalStreamEvent{
		{Type: canonicalStreamEventCreated, ID: "resp_enc_fallback", Model: "model-a"},
		{Type: canonicalStreamEventReasoningDelta, ReasoningKind: "encrypted_reasoning", Delta: "enc_blob"},
		{Type: canonicalStreamEventReasoningDelta, ReasoningKind: "reasoning_summary", ReasoningEventName: "response.reasoning_summary_text.delta", Delta: "sum"},
		{Type: canonicalStreamEventTextDelta, Delta: "ok"},
		{Type: canonicalStreamEventUsage, Usage: completionUsage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}},
		{Type: canonicalStreamEventCompleted},
	} {
		if err := encoder.EncodeEvent(event); err != nil {
			t.Fatalf("EncodeEvent(%s): %v", event.Type, err)
		}
	}

	body := rec.Body.String()
	assertGatewayBodyContainsAll(t, body,
		`"type":"response.reasoning.encrypted_content.delta"`,
		`"delta":"enc_blob"`,
		`"type":"response.reasoning_summary_part.added"`,
		`"type":"response.reasoning_summary_text.delta"`,
		`"type":"response.reasoning_summary_text.done"`,
		`"type":"response.reasoning_summary_part.done"`,
	)
}

