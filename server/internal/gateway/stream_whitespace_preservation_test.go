package gateway

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"xlyra/server/internal/textxform"
)

func buildWhitespaceSourceSSE(t *testing.T, from canonicalProtocol, chunks []string) string {
	t.Helper()

	var builder strings.Builder
	switch from {
	case canonicalProtocolGoogleGemini:
		for _, chunk := range chunks {
			payload, err := json.Marshal(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{
						"role":  "model",
						"parts": []any{map[string]any{"text": chunk}},
					},
				}},
			})
			if err != nil {
				t.Fatalf("marshal gemini chunk: %v", err)
			}
			builder.WriteString("data: ")
			builder.Write(payload)
			builder.WriteString("\n\n")
		}
		builder.WriteString(`data: {"candidates":[{"finishReason":"STOP","content":{"parts":[]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":9,"totalTokenCount":11}}` + "\n\n")
	case canonicalProtocolOpenAIChat:
		builder.WriteString(`data: {"id":"chatcmpl_ws","created":1710000000,"model":"gpt-5.4","choices":[{"index":0,"delta":{"role":"assistant"}}]}` + "\n\n")
		for _, chunk := range chunks {
			payload, err := json.Marshal(map[string]any{
				"id":      "chatcmpl_ws",
				"created": 1710000000,
				"model":   "gpt-5.4",
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"content": chunk},
				}},
			})
			if err != nil {
				t.Fatalf("marshal chat chunk: %v", err)
			}
			builder.WriteString("data: ")
			builder.Write(payload)
			builder.WriteString("\n\n")
		}
		builder.WriteString(`data: {"id":"chatcmpl_ws","created":1710000000,"model":"gpt-5.4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":9,"total_tokens":11}}` + "\n\n")
		builder.WriteString("data: [DONE]\n\n")
	case canonicalProtocolOpenAIResponses:
		builder.WriteString(gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_ws","created_at":1710000000,"model":"gpt-5.4"}}`))
		for _, chunk := range chunks {
			payload, err := json.Marshal(map[string]any{
				"type":          "response.output_text.delta",
				"item_id":       "msg_ws",
				"output_index":  0,
				"content_index": 0,
				"delta":         chunk,
			})
			if err != nil {
				t.Fatalf("marshal responses chunk: %v", err)
			}
			builder.WriteString(gatewaySSEEvent("response.output_text.delta", string(payload)))
		}
		builder.WriteString(gatewaySSEEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_ws","created_at":1710000000,"model":"gpt-5.4","output":[],"usage":{"input_tokens":2,"output_tokens":9,"total_tokens":11}}}`))
	case canonicalProtocolAnthropicMessages:
		builder.WriteString(gatewaySSEEvent("message_start", `{"type":"message_start","message":{"id":"msg_ws","model":"claude-sonnet-4-5","role":"assistant","usage":{"input_tokens":2}}}`))
		builder.WriteString(gatewaySSEEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
		for _, chunk := range chunks {
			payload, err := json.Marshal(map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": chunk},
			})
			if err != nil {
				t.Fatalf("marshal anthropic chunk: %v", err)
			}
			builder.WriteString(gatewaySSEEvent("content_block_delta", string(payload)))
		}
		builder.WriteString(gatewaySSEEvent("content_block_stop", `{"type":"content_block_stop","index":0}`))
		builder.WriteString(gatewaySSEEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`))
		builder.WriteString(gatewaySSEEvent("message_stop", `{"type":"message_stop"}`))
	default:
		t.Fatalf("unsupported source protocol %s", from)
	}
	return builder.String()
}

func extractDownstreamTextDeltas(t *testing.T, to canonicalProtocol, sseBody string) ([]string, string) {
	t.Helper()

	var deltas []string
	var doneText string
	normalized := strings.ReplaceAll(sseBody, "\r\n", "\n")
	for _, block := range strings.Split(normalized, "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		_, data, commentOnly, done, _ := parseSSEEventBlock([]byte(block + "\n\n"))
		if commentOnly || done || len(data) == 0 {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatalf("unmarshal downstream SSE frame %q: %v", block, err)
		}
		switch to {
		case canonicalProtocolGoogleGemini:
			candidates, _ := payload["candidates"].([]any)
			for _, rawCandidate := range candidates {
				candidate, _ := rawCandidate.(map[string]any)
				content, _ := candidate["content"].(map[string]any)
				parts, _ := content["parts"].([]any)
				for _, rawPart := range parts {
					part, _ := rawPart.(map[string]any)
					if thought, _ := part["thought"].(bool); thought {
						continue
					}
					if text, ok := part["text"].(string); ok {
						deltas = append(deltas, text)
					}
				}
			}
		case canonicalProtocolOpenAIChat:
			choices, _ := payload["choices"].([]any)
			if len(choices) == 0 {
				continue
			}
			choice, _ := choices[0].(map[string]any)
			delta, _ := choice["delta"].(map[string]any)
			if content, ok := delta["content"].(string); ok {
				deltas = append(deltas, content)
			}
		case canonicalProtocolOpenAIResponses:
			eventType, _ := payload["type"].(string)
			switch eventType {
			case "response.output_text.delta":
				if delta, ok := payload["delta"].(string); ok {
					deltas = append(deltas, delta)
				}
			case "response.output_text.done":
				if text, ok := payload["text"].(string); ok {
					doneText = text
				}
			}
		case canonicalProtocolAnthropicMessages:
			eventType, _ := payload["type"].(string)
			if eventType != "content_block_delta" {
				continue
			}
			delta, _ := payload["delta"].(map[string]any)
			if deltaType, _ := delta["type"].(string); deltaType == "text_delta" {
				if text, ok := delta["text"].(string); ok {
					deltas = append(deltas, text)
				}
			}
		default:
			t.Fatalf("unsupported target protocol %s", to)
		}
	}
	return deltas, doneText
}

func TestProxyCanonicalStreamPreservesWhitespaceChunksAcrossAllProtocols(t *testing.T) {
	t.Parallel()

	chunks := []string{"###", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	wantText := "### 标题\n\n* **重点**\n\n---"
	protocols := []canonicalProtocol{
		canonicalProtocolGoogleGemini,
		canonicalProtocolOpenAIChat,
		canonicalProtocolOpenAIResponses,
		canonicalProtocolAnthropicMessages,
	}

	for _, from := range protocols {
		for _, to := range protocols {
			t.Run(string(from)+"_to_"+string(to), func(t *testing.T) {
				t.Parallel()

				sourceSSE := buildWhitespaceSourceSSE(t, from, chunks)
				rec, capture, started, err := proxyCanonicalStreamTest(t, sourceSSE, from, to, canonicalStreamOptions{})
				if err != nil {
					t.Fatalf("proxyCanonicalStream(%s->%s) error: %v", from, to, err)
				}
				if !started || !capture.streamCompleted {
					t.Fatalf("proxyCanonicalStream(%s->%s) incomplete: started=%v capture=%+v body=%q", from, to, started, capture, rec.Body.String())
				}
				gotDeltas, doneText := extractDownstreamTextDeltas(t, to, rec.Body.String())
				if !reflect.DeepEqual(gotDeltas, chunks) {
					t.Fatalf("deltas(%s->%s) = %#v, want %#v\nbody=%q", from, to, gotDeltas, chunks, rec.Body.String())
				}
				if got := strings.Join(gotDeltas, ""); got != wantText {
					t.Fatalf("joined(%s->%s) = %q, want %q", from, to, got, wantText)
				}
				if to == canonicalProtocolOpenAIResponses && doneText != wantText {
					t.Fatalf("response.output_text.done = %q, want %q", doneText, wantText)
				}
			})
		}
	}
}

func TestProxyCanonicalStreamPreservesLeadingWhitespaceAndThinkingTokens(t *testing.T) {
	t.Parallel()

	leadingChunks := []string{"Gemini", " Flash", " ", "vs", " Pro", "\n\n", "###", " ", "标题", "\n\n", "---"}
	wantLeading := "Gemini Flash vs Pro\n\n### 标题\n\n---"
	for _, to := range []canonicalProtocol{
		canonicalProtocolOpenAIChat,
		canonicalProtocolOpenAIResponses,
		canonicalProtocolAnthropicMessages,
	} {
		t.Run("gemini_leading_space_to_"+string(to), func(t *testing.T) {
			t.Parallel()

			sourceSSE := buildWhitespaceSourceSSE(t, canonicalProtocolGoogleGemini, leadingChunks)
			rec, capture, started, err := proxyCanonicalStreamTest(t, sourceSSE, canonicalProtocolGoogleGemini, to, canonicalStreamOptions{})
			if err != nil {
				t.Fatalf("proxyCanonicalStream error: %v", err)
			}
			if !started || !capture.streamCompleted {
				t.Fatalf("expected completed stream, started=%v capture=%+v", started, capture)
			}
			gotDeltas, _ := extractDownstreamTextDeltas(t, to, rec.Body.String())
			if !reflect.DeepEqual(gotDeltas, leadingChunks) {
				t.Fatalf("deltas = %#v, want %#v", gotDeltas, leadingChunks)
			}
			if got := strings.Join(gotDeltas, ""); got != wantLeading {
				t.Fatalf("joined = %q, want %q", got, wantLeading)
			}
		})
	}

	thoughtChunks := []string{"###", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	decoder := &googleGeminiStreamDecoder{}
	var gotThoughts []string
	for _, chunk := range thoughtChunks {
		payload, _ := json.Marshal(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{
					"role":  "model",
					"parts": []any{map[string]any{"thought": true, "text": chunk}},
				},
			}},
		})
		events, err := decoder.DecodeLine([]byte("data: " + string(payload) + "\n"))
		if err != nil {
			t.Fatalf("DecodeLine error: %v", err)
		}
		for _, event := range events {
			if event.Type == canonicalStreamEventReasoningDelta {
				gotThoughts = append(gotThoughts, event.Delta)
			}
		}
	}
	if !reflect.DeepEqual(gotThoughts, thoughtChunks) {
		t.Fatalf("gemini thought deltas = %#v, want %#v", gotThoughts, thoughtChunks)
	}
}

func TestProxyCanonicalStreamFiltersKeepWhitespaceAfterTagAndWithStopSequences(t *testing.T) {
	t.Parallel()

	chunks := []string{"###", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	wantText := "### 标题\n\n* **重点**\n\n---"
	dsmlChunks := []string{"<｜DSML｜function_calls><｜DSML｜invoke name=\"lookup\"/></｜DSML｜function_calls>", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	wantDSMLChunks := []string{" ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}

	session := textxform.NewSession()
	session.Reversible = true
	session.Allocate("NAME", "Pro")
	ctx := textxform.WithSession(context.Background(), session)

	exactRec := httptest.NewRecorder()
	exactResp := gatewayStreamTestResponse(buildWhitespaceSourceSSE(t, canonicalProtocolGoogleGemini, chunks))
	exactCapture, exactStarted, err := proxyCanonicalStream(ctx, exactRec, exactResp, time.Now(), canonicalProtocolGoogleGemini, canonicalProtocolOpenAIChat, canonicalStreamOptions{})
	if err != nil || !exactStarted || !exactCapture.streamCompleted {
		t.Fatalf("proxyCanonicalStream exact failed: started=%v capture=%+v err=%v", exactStarted, exactCapture, err)
	}
	gotExactDeltas, _ := extractDownstreamTextDeltas(t, canonicalProtocolOpenAIChat, exactRec.Body.String())
	if !reflect.DeepEqual(gotExactDeltas, chunks) {
		t.Fatalf("filtered deltas without stop = %#v, want %#v", gotExactDeltas, chunks)
	}

	rec := httptest.NewRecorder()
	resp := gatewayStreamTestResponse(buildWhitespaceSourceSSE(t, canonicalProtocolGoogleGemini, chunks))
	capture, started, err := proxyCanonicalStream(ctx, rec, resp, time.Now(), canonicalProtocolGoogleGemini, canonicalProtocolOpenAIChat, canonicalStreamOptions{
		StopSequences: []string{"<END>"},
	})
	if err != nil || !started || !capture.streamCompleted {
		t.Fatalf("proxyCanonicalStream with filters failed: started=%v capture=%+v err=%v", started, capture, err)
	}
	gotDeltas, _ := extractDownstreamTextDeltas(t, canonicalProtocolOpenAIChat, rec.Body.String())
	if got := strings.Join(gotDeltas, ""); got != wantText {
		t.Fatalf("filtered joined = %q, want %q (deltas=%#v)", got, wantText, gotDeltas)
	}

	dsmlRec, dsmlCapture, dsmlStarted, err := proxyCanonicalStreamTest(t, buildWhitespaceSourceSSE(t, canonicalProtocolGoogleGemini, dsmlChunks), canonicalProtocolGoogleGemini, canonicalProtocolOpenAIChat, canonicalStreamOptions{})
	if err != nil || !dsmlStarted || !dsmlCapture.streamCompleted {
		t.Fatalf("dsml stream failed: started=%v capture=%+v err=%v", dsmlStarted, dsmlCapture, err)
	}
	gotDSMLDeltas, _ := extractDownstreamTextDeltas(t, canonicalProtocolOpenAIChat, dsmlRec.Body.String())
	if !reflect.DeepEqual(gotDSMLDeltas, wantDSMLChunks) {
		t.Fatalf("deltas after DSML strip = %#v, want %#v", gotDSMLDeltas, wantDSMLChunks)
	}

	restoreChunks := []string{"###", " ", "[[NAME_1]]", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	wantRestored := []string{"###", " ", "Pro", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	restoredRec := httptest.NewRecorder()
	restoredResp := gatewayStreamTestResponse(buildWhitespaceSourceSSE(t, canonicalProtocolOpenAIChat, restoreChunks))
	restoredCapture, restoredStarted, err := proxyCanonicalStream(ctx, restoredRec, restoredResp, time.Now(), canonicalProtocolOpenAIChat, canonicalProtocolAnthropicMessages, canonicalStreamOptions{})
	if err != nil || !restoredStarted || !restoredCapture.streamCompleted {
		t.Fatalf("restored stream failed: started=%v capture=%+v err=%v", restoredStarted, restoredCapture, err)
	}
	gotRestored, _ := extractDownstreamTextDeltas(t, canonicalProtocolAnthropicMessages, restoredRec.Body.String())
	if !reflect.DeepEqual(gotRestored, wantRestored) {
		t.Fatalf("restored deltas = %#v, want %#v", gotRestored, wantRestored)
	}
}

func TestProxyResponsesStreamPassthroughCommitsLeadingWhitespaceDelta(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name string
		line string
		want responsesPreOutputDisposition
	}{
		{name: "empty delta defers", line: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n", want: responsesPreOutputDefer},
		{name: "single space delta commits", line: "data: {\"type\":\"response.output_text.delta\",\"delta\":\" \"}\n", want: responsesPreOutputCommit},
		{name: "double newline delta commits", line: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\\n\\n\"}\n", want: responsesPreOutputCommit},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			got, _ := responsesStreamPreOutputDispositionForLine([]byte(testCase.line))
			if got != testCase.want {
				t.Fatalf("disposition = %d, want %d", got, testCase.want)
			}
		})
	}

	chunks := []string{" ", "###", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	body := buildWhitespaceSourceSSE(t, canonicalProtocolOpenAIResponses, chunks)
	rec, capture, started, err := proxyResponsesStreamPassthroughTest(t, body)
	if err != nil || !started || !capture.streamCompleted {
		t.Fatalf("passthrough failed: started=%v capture=%+v err=%v", started, capture, err)
	}
	gotDeltas, _ := extractDownstreamTextDeltas(t, canonicalProtocolOpenAIResponses, rec.Body.String())
	if !reflect.DeepEqual(gotDeltas, chunks) {
		t.Fatalf("passthrough deltas = %#v, want %#v", gotDeltas, chunks)
	}

	singleSpaceEOF := gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_space","created_at":1710000000,"model":"gpt-5.4"}}`) +
		gatewaySSEEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_space","output_index":0,"content_index":0,"delta":" "}`)
	eofRec, _, eofStarted, eofErr := proxyResponsesStreamPassthroughTest(t, singleSpaceEOF)
	if eofErr != nil || !eofStarted {
		t.Fatalf("single space EOF failed: started=%v err=%v", eofStarted, eofErr)
	}
	eofDeltas, _ := extractDownstreamTextDeltas(t, canonicalProtocolOpenAIResponses, eofRec.Body.String())
	if !reflect.DeepEqual(eofDeltas, []string{" "}) {
		t.Fatalf("single space EOF deltas = %#v, want [\" \"]", eofDeltas)
	}
}

func TestBufferedAndRequestCodecsPreserveWhitespaceParts(t *testing.T) {
	t.Parallel()

	chunks := []string{"###", " ", "标题", "\n\n", "*", " ", "**重点**", "\n\n", "---"}
	wantText := "### 标题\n\n* **重点**\n\n---"
	parts := make([]any, 0, len(chunks))
	for _, chunk := range chunks {
		parts = append(parts, map[string]any{"text": chunk})
	}
	geminiBody, err := json.Marshal(map[string]any{
		"modelVersion": "gemini-2.5-flash",
		"candidates": []any{map[string]any{
			"finishReason": "STOP",
			"content":      map[string]any{"role": "model", "parts": parts},
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 2, "candidatesTokenCount": 9, "totalTokenCount": 11},
	})
	if err != nil {
		t.Fatal(err)
	}
	decodedGemini, err := decodeCanonicalResponseFromGoogleGeminiBody(geminiBody)
	if err != nil {
		t.Fatal(err)
	}
	if decodedGemini.Output[0].Text != wantText {
		t.Fatalf("gemini buffered text = %q, want %q", decodedGemini.Output[0].Text, wantText)
	}

	chatBody, _, err := encodeCanonicalResponseAsChatCompletion(decodedGemini)
	if err != nil {
		t.Fatal(err)
	}
	var chatMap map[string]any
	if err := json.Unmarshal(chatBody, &chatMap); err != nil {
		t.Fatal(err)
	}
	if content := chatMap["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"]; content != wantText {
		t.Fatalf("encoded chat buffered content = %#v, want %q", content, wantText)
	}

	chatInput := []byte(`{"id":"chatcmpl_space","created":1,"model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":" Flash "},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	decodedChat, err := canonicalResponseFromOpenAIChatBody(chatInput)
	if err != nil {
		t.Fatal(err)
	}
	if decodedChat.Output[0].Text != " Flash " {
		t.Fatalf("decoded chat text = %q, want %q", decodedChat.Output[0].Text, " Flash ")
	}

	respObj := canonicalResponseFromResponsesResponse(responsesResponse{
		ID:    "resp_parts",
		Model: "gpt-5.4",
		Output: []responsesOutputItem{{
			ID:   "msg_1",
			Type: "message",
			Role: "assistant",
			Content: []responsesOutputContent{
				{Type: "output_text", Text: "###"},
				{Type: "output_text", Text: " "},
				{Type: "output_text", Text: "标题"},
			},
		}},
	})
	if respObj.Output[0].Text != "### 标题" {
		t.Fatalf("responses joined text = %q, want %q", respObj.Output[0].Text, "### 标题")
	}

	item := responsesOutputItem{Type: "message", Role: "assistant"}
	mergeTextIntoResponseOutputItem(&item, "\n\n")
	if len(item.Content) != 1 || item.Content[0].Text != "\n\n" {
		t.Fatalf("merged whitespace item content = %#v", item.Content)
	}

	anthropicMsgs := canonicalMessagesFromAnthropicContent("user", []any{
		map[string]any{"type": "text", "text": "###"},
		map[string]any{"type": "text", "text": " "},
		map[string]any{"type": "text", "text": "标题"},
	})
	if len(anthropicMsgs[0].Content) != 3 || anthropicMsgs[0].Content[1].Text != " " {
		t.Fatalf("anthropic content parts = %#v", anthropicMsgs[0].Content)
	}

	geminiMsgs, err := canonicalMessageFromGoogleGemini(map[string]any{
		"role":  "user",
		"parts": []any{map[string]any{"text": "###"}, map[string]any{"text": " "}, map[string]any{"text": "标题"}},
	})
	if err != nil || len(geminiMsgs[0].Content) != 3 || geminiMsgs[0].Content[1].Text != " " {
		t.Fatalf("gemini request parts = %#v err=%v", geminiMsgs, err)
	}

	chatReqParts := canonicalContentPartsFromChatContent([]any{
		map[string]any{"type": "text", "text": " "},
		map[string]any{"type": "text", "text": " Flash"},
	}, "user")
	if len(chatReqParts) != 2 || chatReqParts[0].Text != " " || chatReqParts[1].Text != " Flash" {
		t.Fatalf("chat request parts = %#v", chatReqParts)
	}

	respReqParts := canonicalContentPartsFromResponsesContent([]any{
		map[string]any{"type": "input_text", "text": "\n\n"},
		map[string]any{"type": "input_text", "text": " Pro"},
	})
	if len(respReqParts) != 2 || respReqParts[0].Text != "\n\n" || respReqParts[1].Text != " Pro" {
		t.Fatalf("responses request parts = %#v", respReqParts)
	}
}
