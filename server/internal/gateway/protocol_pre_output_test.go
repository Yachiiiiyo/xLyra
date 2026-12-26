package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
)

type preOutputPath struct {
	name     string
	upstream canonicalProtocol
	run      func(context.Context, http.ResponseWriter, *http.Response) (streamCaptureState, bool, error)
}

func preOutputPaths() []preOutputPath {
	adapterPath := func(name string, upstream canonicalProtocol, adapter interface {
		ProxyStream(context.Context, http.ResponseWriter, *http.Response, time.Time, routeengine.Candidate) (streamCaptureState, bool, error)
	}) preOutputPath {
		return preOutputPath{name: name, upstream: upstream, run: func(ctx context.Context, w http.ResponseWriter, resp *http.Response) (streamCaptureState, bool, error) {
			return adapter.ProxyStream(ctx, w, resp, time.Now(), routeengine.Candidate{})
		}}
	}
	return []preOutputPath{
		adapterPath("chat passthrough", canonicalProtocolOpenAIChat, openAIChatProtocolAdapter{}),
		adapterPath("messages passthrough", canonicalProtocolAnthropicMessages, anthropicMessagesProtocolAdapter{}),
		adapterPath("provider messages passthrough", canonicalProtocolAnthropicMessages, providerAnthropicMessagesProtocolAdapter{}),
		adapterPath("gemini passthrough", canonicalProtocolGoogleGemini, &googleProtocolAdapter{downstreamProtocol: canonicalProtocolGoogleGemini}),
		adapterPath("chat to messages", canonicalProtocolOpenAIChat, openAIChatProtocolAdapter{downstreamProtocol: canonicalProtocolAnthropicMessages}),
		adapterPath("chat to responses", canonicalProtocolOpenAIChat, openAIChatProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIResponses}),
		adapterPath("messages to chat", canonicalProtocolAnthropicMessages, anthropicMessagesProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIChat}),
		adapterPath("gemini to chat", canonicalProtocolGoogleGemini, &googleProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIChat}),
	}
}

type preOutputFixture struct {
	role    string
	err     string
	text    string
	tool    string
	think   string
	finish  string
	comment string
}

func preOutputFixtures() map[canonicalProtocol]preOutputFixture {
	data := func(body string) string { return gatewaySSEEvent("", body) }
	event := func(name, body string) string { return gatewaySSEEvent(name, body) }
	messageStart := event("message_start", `{"type":"message_start","message":{"id":"msg_1","model":"m","usage":{"input_tokens":3}}}`)
	return map[canonicalProtocol]preOutputFixture{
		canonicalProtocolOpenAIChat: {
			role:    data(`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`),
			err:     data(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"limit hit"}}`),
			text:    data(`{"id":"c1","choices":[{"index":0,"delta":{"content":"hello"}}]}`),
			tool:    data(`{"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":""}}]}}]}`),
			think:   data(`{"id":"c1","choices":[{"index":0,"delta":{"reasoning_content":"hmm"}}]}`),
			finish:  data(`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`) + data(`{"id":"c1","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":0,"total_tokens":3}}`) + data("[DONE]"),
			comment: ": keepalive\n\n",
		},
		canonicalProtocolAnthropicMessages: {
			role:    messageStart + event("ping", `{"type":"ping"}`) + event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			err:     event("error", `{"type":"error","error":{"type":"rate_limit_error","message":"limit hit"}}`),
			text:    event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`),
			tool:    event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"lookup","input":{}}}`),
			think:   event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`),
			finish:  event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`) + event("message_stop", `{"type":"message_stop"}`),
			comment: ": keepalive\n\n",
		},
		canonicalProtocolGoogleGemini: {
			role:    data(`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]}}],"usageMetadata":{"promptTokenCount":3,"totalTokenCount":3}}`),
			err:     data(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"limit hit"}}`),
			text:    data(`{"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`),
			tool:    data(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_1","name":"lookup","args":{}}}]}}]}`),
			think:   data(`{"candidates":[{"content":{"parts":[{"text":"hmm","thought":true}]}}]}`),
			finish:  data(`{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"totalTokenCount":3}}`),
			comment: ": keepalive\n\n",
		},
	}
}

func TestPreOutputHoldFailsOverBeforeContent(t *testing.T) {
	t.Parallel()

	for _, path := range preOutputPaths() {
		fixture := preOutputFixtures()[path.upstream]
		done := gatewaySSEEvent("", "[DONE]")
		cases := []struct {
			name      string
			body      string
			endReason string
			failure   bool
		}{
			{"error first", fixture.err, "upstream_stream_error", true},
			{"role then error", fixture.role + fixture.err, "upstream_stream_error", true},
			{"done only", done, "upstream_stream_empty", false},
			{"empty", "", "upstream_stream_empty", false},
			{"role then eof", fixture.role, "upstream_stream_empty", false},
			{"role then done", fixture.role + done, "upstream_stream_empty", false},
			{"comments only", fixture.comment + fixture.comment, "upstream_stream_empty", false},
		}
		for _, tc := range cases {
			t.Run(path.name+"/"+tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				capture, started, err := path.run(context.Background(), rec, gatewayStreamTestResponse(tc.body))
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if started || rec.Body.Len() != 0 {
					t.Fatalf("started=%v body=%q, want nothing committed", started, rec.Body.String())
				}
				if capture.endReason != tc.endReason || capture.streamCompleted || capture.sawDone || streamSucceeded(capture) {
					t.Fatalf("capture = %+v, want %s", capture, tc.endReason)
				}
				if (capture.semanticFailure != nil) != tc.failure {
					t.Fatalf("semantic failure = %v", capture.semanticFailure)
				}
			})
		}
	}
}

func TestPreOutputHoldCommitsOnOutput(t *testing.T) {
	t.Parallel()

	for _, path := range preOutputPaths() {
		fixture := preOutputFixtures()[path.upstream]
		cases := map[string]string{
			"text after comments":    fixture.comment + fixture.role + fixture.text + fixture.finish,
			"tool call first":        fixture.tool + fixture.finish,
			"reasoning first":        fixture.role + fixture.think + fixture.text + fixture.finish,
			"error after output":     fixture.role + fixture.text + fixture.err,
			"legitimate empty reply": fixture.role + fixture.finish,
		}
		for name, body := range cases {
			t.Run(path.name+"/"+name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				capture, started, _ := path.run(context.Background(), rec, gatewayStreamTestResponse(body))
				if !started || capture.semanticFailure != nil {
					t.Fatalf("started=%v capture=%+v body=%q", started, capture, rec.Body.String())
				}
				if name != "error after output" && !capture.streamCompleted {
					t.Fatalf("capture = %+v body=%q, want completed", capture, rec.Body.String())
				}
				if strings.HasSuffix(path.name, "passthrough") {
					if want := unheldPassthroughBody(t, path.upstream, body); rec.Body.String() != want {
						t.Fatalf("body = %q, want byte identical %q", rec.Body.String(), want)
					}
				}
				if strings.HasSuffix(path.name, "passthrough") && rec.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" {
					t.Fatalf("headers = %v", rec.Header())
				}
			})
		}
	}
}

func unheldPassthroughBody(t *testing.T, protocol canonicalProtocol, body string) string {
	t.Helper()

	sanitize := sanitizeChatEventBlock
	switch protocol {
	case canonicalProtocolAnthropicMessages:
		sanitize = sanitizeAnthropicEventBlock
	case canonicalProtocolGoogleGemini:
		return body
	}
	var out strings.Builder
	capture := streamCaptureState{}
	exit := newProtocolSSEExit(context.Background(), &out, nil, &capture, sanitize)
	if err := exit.Write([]byte(body)); err != nil {
		t.Fatalf("sanitize: %v", err)
	}
	if err := exit.Finish(); err != nil {
		t.Fatalf("sanitize: %v", err)
	}
	return out.String()
}

func TestPreOutputHoldDecisions(t *testing.T) {
	t.Parallel()

	chat, messages, gemini := canonicalProtocolOpenAIChat, canonicalProtocolAnthropicMessages, canonicalProtocolGoogleGemini
	tests := []struct {
		name     string
		protocol canonicalProtocol
		line     string
		want     responsesPreOutputDisposition
	}{
		{"blank", chat, "\n", responsesPreOutputDefer},
		{"comment", chat, ": ping\n", responsesPreOutputDefer},
		{"event name", messages, "event: content_block_delta\n", responsesPreOutputDefer},
		{"unparseable data", chat, "data: {broken\n", responsesPreOutputCommit},
		{"unknown object", chat, `data: {"vendor":"x"}`, responsesPreOutputCommit},
		{"telemetry", chat, `data: {"type":"vendor.timing"}`, responsesPreOutputDefer},
		{"refusal", chat, `data: {"choices":[{"delta":{"refusal":"no"}}]}`, responsesPreOutputCommit},
		{"images", chat, `data: {"choices":[{"delta":{"images":[{"type":"image_url"}]}}]}`, responsesPreOutputCommit},
		{"empty delta", chat, `data: {"choices":[{"delta":{}}],"error":""}`, responsesPreOutputDefer},
		{"finish error", chat, `data: {"choices":[{"delta":{},"finish_reason":"error"}]}`, responsesPreOutputDefer},
		{"empty thinking block", messages, `data: {"type":"content_block_start","content_block":{"type":"thinking","thinking":""}}`, responsesPreOutputDefer},
		{"empty text delta", messages, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":""}}`, responsesPreOutputDefer},
		{"stop reason", messages, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, responsesPreOutputCommit},
		{"inline data", gemini, `data: {"candidates":[{"content":{"parts":[{"inlineData":{"data":"eA=="}}]}}]}`, responsesPreOutputCommit},
		{"blocked prompt", gemini, `data: {"promptFeedback":{"blockReason":"SAFETY"}}`, responsesPreOutputCommit},
		{"non sse body", chat, `{"id":"x"}`, responsesPreOutputCommit},
		{"non sse error", chat, `{"error":{"message":"x"}}`, responsesPreOutputFail},
	}
	for _, tc := range tests {
		hold := preOutputHold{protocol: tc.protocol}
		if got, _, _ := hold.inspect([]byte(tc.line)); got != tc.want {
			t.Errorf("%s: disposition = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestPreOutputHoldLimitAndReadError(t *testing.T) {
	t.Parallel()

	comment := ":" + strings.Repeat("x", 1<<20) + "\n"
	rec := httptest.NewRecorder()
	capture, started, err := proxyUpstreamStream(context.Background(), rec, gatewayStreamTestResponse(strings.Repeat(comment, 17)), time.Now())
	if !errors.Is(err, errResponsesPreOutputTooLarge) || started || capture.endReason != "upstream_stream_preoutput_too_large" {
		t.Fatalf("started=%v err=%v endReason=%q", started, err, capture.endReason)
	}

	resp := gatewayStreamTestResponse("")
	resp.Body = &lateReadErrorBody{data: []byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")}
	capture, started, err = proxyUpstreamStream(context.Background(), rec, resp, time.Now())
	if !errors.Is(err, io.ErrUnexpectedEOF) || started || streamCompletedAfterReadError(capture, err) || rec.Body.Len() != 0 {
		t.Fatalf("started=%v err=%v capture=%+v", started, err, capture)
	}
}

func TestPreOutputHoldEndsAtDoneWhileUpstreamStaysOpen(t *testing.T) {
	t.Parallel()

	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	go func() { _, _ = io.WriteString(writer, "data: [DONE]\n\n") }()
	resp := gatewayStreamTestResponse("")
	resp.Body = reader
	type outcome struct {
		capture streamCaptureState
		started bool
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		capture, started, err := proxyUpstreamStream(context.Background(), httptest.NewRecorder(), resp, time.Now())
		done <- outcome{capture, started, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || got.started || got.capture.endReason != "upstream_stream_empty" || got.capture.sawDone {
			t.Fatalf("outcome = %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("empty stream waited for the upstream to close")
	}
}

func TestPreOutputHoldPassesOversizedOutputLine(t *testing.T) {
	t.Parallel()

	body := `data: {"candidates":[{"content":{"parts":[{"inlineData":{"data":"` + strings.Repeat("A", responsesPreOutputMaxLine+1<<20) + "\"}}]},\"finishReason\":\"STOP\"}]}\n\n"
	rec := httptest.NewRecorder()
	adapter := &googleProtocolAdapter{downstreamProtocol: canonicalProtocolGoogleGemini}
	capture, started, err := adapter.ProxyStream(context.Background(), rec, gatewayStreamTestResponse(body), time.Now(), routeengine.Candidate{})
	if err != nil || !started || rec.Body.String() != body {
		t.Fatalf("started=%v err=%v endReason=%q bytes=%d want=%d", started, err, capture.endReason, rec.Body.Len(), len(body))
	}
}

func TestHandleStreamResponseClassifiesPreOutputErrorAndEmptyStream(t *testing.T) {
	t.Parallel()

	fixture := preOutputFixtures()[canonicalProtocolOpenAIChat]
	run := func(body string) gatewayAttemptResult {
		return Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
			context.Background(), httptest.NewRecorder(), "req-pre-output", uuid.New(), uuid.New(),
			routeengine.Candidate{Site: routeengine.CandidateSite{SiteType: "openai"}},
			openAIChatProtocolAdapter{}, gatewayStreamTestResponse(body),
			gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointChatCompletions, stream: true}, time.Now(),
		)
	}
	limited := run(fixture.role + fixture.err)
	if limited.success || limited.responseStarted || limited.errorType != "upstream_credential_limited" {
		t.Fatalf("limited = %#v", limited)
	}
	empty := run(fixture.role + gatewaySSEEvent("", "[DONE]"))
	if empty.success || empty.responseStarted || empty.errorType != "upstream_stream_empty" || !upstreamStreamFailure(empty) {
		t.Fatalf("empty = %#v", empty)
	}
}

func TestForwardGatewayRequestFailsOverFromErrorFirstStream(t *testing.T) {
	fixture := preOutputFixtures()[canonicalProtocolOpenAIChat]
	healthy := fixture.role + fixture.text + fixture.finish
	bodies := []string{fixture.role + fixture.err, healthy}
	session := httptest.NewRecorder()
	for index, body := range bodies {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)
		handler, candidate := pluginUpstreamFixture(t, "acme.example/chat", server.URL, []string{"127.0.0.1"}, true, nil, 1)
		result := handler.forwardGatewayRequest(context.Background(), session, "req-failover", index+1, uuid.New(), uuid.New(), candidate, gatewayRequest{DownstreamPath: gatewayEndpointChatCompletions, Stream: true}, nil, openAIChatProtocolAdapter{})
		if index == 0 && (result.success || result.responseStarted || session.Body.Len() != 0) {
			t.Fatalf("first attempt = %#v body=%q", result, session.Body.String())
		}
		if index == 1 && (!result.success || session.Body.String() != healthy) {
			t.Fatalf("second attempt = %#v body=%q", result, session.Body.String())
		}
	}
}

func TestFirstOutputWatchdogIgnoresNonContent(t *testing.T) {
	t.Parallel()

	fixtures := preOutputFixtures()
	responsesCreated := gatewaySSEEvent("", `{"type":"response.created","response":{"id":"resp_1","model":"m"}}`)
	cases := map[string]struct {
		protocol gatewayProtocolAdapter
		body     string
	}{
		"chat passthrough":     {openAIChatProtocolAdapter{}, fixtures[canonicalProtocolOpenAIChat].comment + fixtures[canonicalProtocolOpenAIChat].role},
		"messages passthrough": {anthropicMessagesProtocolAdapter{}, fixtures[canonicalProtocolAnthropicMessages].role},
		"chat to messages":     {openAIChatProtocolAdapter{downstreamProtocol: canonicalProtocolAnthropicMessages}, fixtures[canonicalProtocolOpenAIChat].role},
		"responses to chat":    {openAIResponsesProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIChat}, responsesCreated},
		"responses":            {openAIResponsesProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIResponses}, responsesCreated},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reader, writer := io.Pipe()
			t.Cleanup(func() { _ = writer.Close() })
			go func() { _, _ = io.WriteString(writer, tc.body) }()
			rec := httptest.NewRecorder()
			result := Handler{logger: gatewayDiscardLogger(), activeStreamTimeout: 200 * time.Millisecond}.handleStreamResponse(
				withFirstOutputTimeout(context.Background(), 100*time.Millisecond), rec, "req-watchdog", uuid.New(), uuid.New(),
				routeengine.Candidate{Site: routeengine.CandidateSite{SiteType: "openai"}},
				tc.protocol, &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: reader},
				gatewayAttemptResult{attempt: 1, stream: true}, time.Now(),
			)
			if result.responseStarted || rec.Body.Len() != 0 || result.errorType != upstreamFirstOutputTimeoutErrorType {
				t.Fatalf("result = %#v body=%q", result, rec.Body.String())
			}
		})
	}
}
