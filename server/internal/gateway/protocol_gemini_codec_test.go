package gateway

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGoogleGeminiMapsReasoningEffortToThinkingBudget(t *testing.T) {
	t.Parallel()

	canonical, err := canonicalRequestFromOpenAIResponsesPayload(map[string]any{
		"model":     "gemini-3.8-flash-tiered",
		"input":     "hello",
		"reasoning": map[string]any{"effort": "low", "summary": "auto"},
	}, "gemini-3.8-flash-tiered")
	if err != nil {
		t.Fatal(err)
	}
	inner := encodeCanonicalRequestToGoogleGeminiPayload(canonical, "gemini-3.8-flash-tiered")
	thinking, ok := inner["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if !ok {
		t.Fatalf("thinkingConfig missing: %#v", inner["generationConfig"])
	}
	if thinking["includeThoughts"] != true || thinking["thinkingLevel"] != "LOW" || thinking["thinkingBudget"] != 1024 {
		t.Fatalf("thinkingConfig = %#v, want low effort with thinkingBudget", thinking)
	}
	if _, ok := thinking["budgetTokens"]; ok {
		t.Fatalf("Google Gemini must not emit legacy budgetTokens: %#v", thinking)
	}

	canonical, err = canonicalRequestFromOpenAIChatPayload(map[string]any{
		"model": "gemini-3.8-flash-tiered",
		"messages": []any{
			map[string]any{"role": "user", "content": "hello"},
		},
		"thinking": map[string]any{"type": "enabled", "budget_tokens": 2048},
	}, "gemini-3.8-flash-tiered")
	if err != nil {
		t.Fatal(err)
	}
	inner = encodeCanonicalRequestToGoogleGeminiPayload(canonical, "gemini-3.8-flash-tiered")
	thinking = inner["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if thinking["includeThoughts"] != true || thinking["thinkingBudget"] != 2048 {
		t.Fatalf("anthropic-style thinking map = %#v, want thinkingBudget 2048", thinking)
	}
	if _, ok := thinking["budgetTokens"]; ok {
		t.Fatalf("budget_tokens path must not emit budgetTokens: %#v", thinking)
	}
}

func TestGoogleProtocolTransformsGeminiResponseToChat(t *testing.T) {
	protocol := &googleProtocolAdapter{}
	body := []byte(`{
		"model": "gemini-3-pro",
		"candidates": [{
			"content": {"parts": [{"text": "Hello from Gemini"}]},
			"finishReason": "STOP"
		}],
		"usageMetadata": {
			"promptTokenCount": 5,
			"candidatesTokenCount": 7,
			"totalTokenCount": 12
		}
	}`)

	transformed, err := protocol.TransformBufferedResponse(http.StatusOK, http.Header{"Content-Type": []string{"application/json"}}, body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(transformed.Body, &out); err != nil {
		t.Fatal(err)
	}
	choices := out["choices"].([]any)
	message := choices[0].(map[string]any)["message"].(map[string]any)
	if message["content"] != "Hello from Gemini" {
		t.Fatalf("content = %#v", message["content"])
	}
	if transformed.Usage.TotalTokens != 12 {
		t.Fatalf("usage total = %d, want 12", transformed.Usage.TotalTokens)
	}
}

func TestGoogleProtocolTransformsGeminiResponseToResponses(t *testing.T) {
	protocol := &googleProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIResponses}
	body := []byte(`{"candidates":[{"content":{"parts":[{"text":"Hi"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`)

	transformed, err := protocol.TransformBufferedResponse(http.StatusOK, http.Header{}, body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(transformed.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out["object"] != "response" {
		t.Fatalf("object = %#v, want response", out["object"])
	}
	if transformed.Usage.TotalTokens != 5 {
		t.Fatalf("usage total = %d, want 5", transformed.Usage.TotalTokens)
	}
}

func TestGoogleProtocolTransformsGeminiResponseToMessages(t *testing.T) {
	protocol := &googleProtocolAdapter{downstreamProtocol: canonicalProtocolAnthropicMessages}
	body := []byte(`{"model":"gemini-3-pro","candidates":[{"content":{"parts":[{"text":"Hi from Gemini"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`)

	transformed, err := protocol.TransformBufferedResponse(http.StatusOK, http.Header{}, body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(transformed.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out["type"] != "message" || out["role"] != "assistant" {
		t.Fatalf("unexpected Anthropic message: %#v", out)
	}
	content := out["content"].([]any)
	if got := content[0].(map[string]any)["text"]; got != "Hi from Gemini" {
		t.Fatalf("content text = %#v, want Hi from Gemini", got)
	}
	if transformed.Usage.TotalTokens != 5 {
		t.Fatalf("usage total = %d, want 5", transformed.Usage.TotalTokens)
	}
}

func TestGoogleGeminiAnthropicToolResultPreservesToolUseID(t *testing.T) {
	canonical, err := canonicalRequestFromAnthropicMessagesPayload(map[string]any{
		"model":      "claude-opus-4-6",
		"max_tokens": 128,
		"messages": []any{
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "toolu_123", "name": "read_file", "input": map[string]any{"path": "README.md"}, "thought_signature": "sig_123"},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_123", "content": "file contents"},
			}},
		},
	}, "claude-opus-4-6")
	if err != nil {
		t.Fatal(err)
	}

	payload := encodeCanonicalRequestToGoogleGeminiPayload(canonical, "gemini-2.5-pro")
	contents := payload["contents"].([]any)
	if len(contents) != 2 {
		t.Fatalf("contents len = %d, want 2: %#v", len(contents), contents)
	}
	toolUse := contents[0].(map[string]any)
	toolUseParts := toolUse["parts"].([]any)
	functionCall := toolUseParts[0].(map[string]any)["functionCall"].(map[string]any)
	if toolUse["role"] != "model" || functionCall["id"] != "toolu_123" || functionCall["name"] != "read_file" {
		t.Fatalf("expected preceding model functionCall with id, got %#v", contents[0])
	}
	if toolUseParts[0].(map[string]any)["thoughtSignature"] != "sig_123" {
		t.Fatalf("functionCall part lost thoughtSignature: %#v", contents[0])
	}
	toolResult := contents[1].(map[string]any)
	parts := toolResult["parts"].([]any)
	functionResponse := parts[0].(map[string]any)["functionResponse"].(map[string]any)
	if functionResponse["id"] != "toolu_123" {
		t.Fatalf("functionResponse.id = %#v, want toolu_123; payload=%#v", functionResponse["id"], payload)
	}
	if functionResponse["name"] != "read_file" {
		t.Fatalf("functionResponse.name = %#v, want read_file", functionResponse["name"])
	}
}

func TestProxyCanonicalStreamGoogleGeminiFunctionCallPreservesThoughtSignatureToMessages(t *testing.T) {
	rec, capture, started, err := proxyCanonicalStreamTest(t,
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"id\":\"gem_call\",\"name\":\"Bash\",\"args\":{\"command\":\"pwd\"}},\"thoughtSignature\":\"sig_agent\"}]}}]}\n\n",
		canonicalProtocolGoogleGemini, canonicalProtocolAnthropicMessages, canonicalStreamOptions{})
	if err != nil {
		t.Fatalf("proxyCanonicalStream returned error: %v", err)
	}
	if !started || !capture.streamCompleted {
		t.Fatalf("expected completed stream, started=%v capture=%+v", started, capture)
	}
	body := rec.Body.String()
	for _, want := range []string{`"type":"tool_use"`, `"id":"gem_call"`, `"name":"Bash"`, `"thought_signature":"sig_agent"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in stream, got %q", want, body)
		}
	}
}

func TestGoogleGeminiUnpairedToolResultDegradesToText(t *testing.T) {
	payload := encodeCanonicalRequestToGoogleGeminiPayload(canonicalRequest{
		Messages: []canonicalMessage{
			{Type: "function_call_output", Role: "user", ToolCallID: "toolu_missing", Output: "late result"},
		},
	}, "gemini-2.5-pro")

	contents := payload["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("contents len = %d, want 1: %#v", len(contents), contents)
	}
	parts := contents[0].(map[string]any)["parts"].([]any)
	if _, hasFunctionResponse := parts[0].(map[string]any)["functionResponse"]; hasFunctionResponse {
		t.Fatalf("unpaired tool result must not be emitted as functionResponse: %#v", contents)
	}
	text := parts[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "toolu_missing") || !strings.Contains(text, "late result") {
		t.Fatalf("degraded tool result text lost details: %#v", contents)
	}
}

func TestGoogleGeminiMissingThoughtSignatureToolCallDegradesToText(t *testing.T) {
	payload := encodeCanonicalRequestToGoogleGeminiPayload(canonicalRequest{
		Messages: []canonicalMessage{
			{Type: "message", Role: "assistant", ToolCalls: []canonicalToolCall{
				{ID: "call_signed", Name: "Bash", Arguments: `{"command":"pwd"}`, Metadata: map[string]any{"thought_signature": "sig_ok"}},
				{ID: "call_missing", Name: "Edit", Arguments: `{"file":"README.md"}`},
			}},
			{Type: "function_call_output", ToolCallID: "call_signed", Output: "ok"},
			{Type: "function_call_output", ToolCallID: "call_missing", Output: "edited"},
		},
	}, "gemini-2.5-pro")

	contents := payload["contents"].([]any)
	modelParts := contents[0].(map[string]any)["parts"].([]any)
	if len(modelParts) != 2 {
		t.Fatalf("model parts len = %d, want degraded text plus signed functionCall: %#v", len(modelParts), modelParts)
	}
	if text := anyString(modelParts[0].(map[string]any)["text"]); !strings.Contains(text, "call_missing") || !strings.Contains(text, "Edit") {
		t.Fatalf("missing-signature tool call was not degraded with details: %#v", modelParts[0])
	}
	functionCallPart := modelParts[1].(map[string]any)
	functionCall := functionCallPart["functionCall"].(map[string]any)
	if functionCall["id"] != "call_signed" || functionCallPart["thoughtSignature"] != "sig_ok" {
		t.Fatalf("signed tool call was not preserved structurally: %#v", functionCallPart)
	}
	userParts := contents[1].(map[string]any)["parts"].([]any)
	if len(userParts) != 2 {
		t.Fatalf("user parts len = %d, want signed functionResponse plus degraded text: %#v", len(userParts), userParts)
	}
	if functionResponse := userParts[0].(map[string]any)["functionResponse"].(map[string]any); functionResponse["id"] != "call_signed" {
		t.Fatalf("signed functionResponse missing: %#v", userParts[0])
	}
	if _, hasFunctionResponse := userParts[1].(map[string]any)["functionResponse"]; hasFunctionResponse {
		t.Fatalf("missing-signature tool result must not be emitted as functionResponse: %#v", userParts[1])
	}
}

func TestGoogleGeminiSanitizesClaudeCodeToolSchemas(t *testing.T) {
	canonical, err := canonicalRequestFromAnthropicMessagesPayload(map[string]any{
		"model":      "gemini-alias",
		"max_tokens": 128,
		"messages": []any{
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hi"}}},
		},
		"tools": []any{
			map[string]any{
				"name":        "read_file",
				"description": "Read a file",
				"input_schema": map[string]any{
					"$schema": "https://json-schema.org/draft/2020-12/schema",
					"type":    "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":          "string",
							"propertyNames": map[string]any{"pattern": ".*"},
						},
						"limit": map[string]any{
							"type":             "integer",
							"exclusiveMinimum": 0,
							"minimum":          1,
						},
					},
					"required": []any{"path"},
				},
			},
		},
	}, "gemini-alias")
	if err != nil {
		t.Fatal(err)
	}

	payload := encodeCanonicalRequestToGoogleGeminiPayload(canonical, "gemini-3-pro")
	tools := payload["tools"].([]any)
	declarations := tools[0].(map[string]any)["functionDeclarations"].([]any)
	params := declarations[0].(map[string]any)["parameters"].(map[string]any)
	encoded, _ := json.Marshal(params)
	for _, banned := range []string{"$schema", "propertyNames", "exclusiveMinimum"} {
		if strings.Contains(string(encoded), banned) {
			t.Fatalf("schema still contains %q: %s", banned, string(encoded))
		}
	}
	properties := params["properties"].(map[string]any)
	limit := properties["limit"].(map[string]any)
	if limit["minimum"] != float64(1) && limit["minimum"] != 1 {
		t.Fatalf("minimum should be preserved, got %#v", limit["minimum"])
	}
}

func TestGoogleGeminiTransformsImageResponseToOpenAIURL(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {"parts": [{"inlineData": {"mimeType": "image/png", "data": "ZmFrZQ=="}}]}
		}],
		"usageMetadata": {
			"promptTokenCount": 11,
			"candidatesTokenCount": 22,
			"totalTokenCount": 33
		}
	}`)

	converted, usage, err := convertResponseBetweenProtocols(
		canonicalProtocolGoogleGemini,
		canonicalProtocolOpenAIImages,
		body,
		responseConversionOptions{ImageResponseFormat: "url"},
	)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(converted, &out); err != nil {
		t.Fatal(err)
	}
	items := out["data"].([]any)
	first := items[0].(map[string]any)
	if first["url"] != "data:image/png;base64,ZmFrZQ==" {
		t.Fatalf("url = %#v", first["url"])
	}
	if usage.ImageCount != 1 {
		t.Fatalf("image count = %d, want 1", usage.ImageCount)
	}
	if usage.TotalTokens != 33 {
		t.Fatalf("usage total = %d, want 33", usage.TotalTokens)
	}
}

func TestEncodeCanonicalRequestToGoogleGeminiIncludesFile(t *testing.T) {
	payload := encodeCanonicalRequestToGoogleGeminiPayload(canonicalRequest{
		Messages: []canonicalMessage{{
			Role: "user",
			Content: []canonicalContentPart{
				{Type: "input_text", Text: "Summarize this document"},
				{Type: "input_file", FileName: "report.pdf", FileData: "data:application/pdf;base64,ZmFrZQ=="},
			},
		}},
	}, "gemini-3-pro")
	contents := payload["contents"].([]any)
	parts := contents[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("parts length = %d, want 2", len(parts))
	}
	inlineData := parts[1].(map[string]any)["inlineData"].(map[string]any)
	if inlineData["mimeType"] != "application/pdf" {
		t.Fatalf("mimeType = %#v, want application/pdf", inlineData["mimeType"])
	}
	if inlineData["data"] != "ZmFrZQ==" {
		t.Fatalf("data = %#v, want ZmFrZQ==", inlineData["data"])
	}
}

func TestGoogleGeminiFinishReasonAndScalarHelpers(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		raw  string
		want string
	}{
		{raw: "MAX_TOKENS", want: "length"},
		{raw: "SAFETY", want: "content_filter"},
		{raw: "TOOL_CODE", want: "tool_calls"},
		{raw: "OTHER", want: "stop"},
	} {
		body := map[string]any{"candidates": []any{map[string]any{"finishReason": tt.raw}}}
		if got := googleGeminiFinishReason(body); got != tt.want {
			t.Fatalf("finish reason %q = %q, want %q", tt.raw, got, tt.want)
		}
	}

	body := []byte(`{"error":{"message":"upstream failed"}}`)
	transformed, err := (&googleProtocolAdapter{}).TransformBufferedResponse(http.StatusBadGateway, http.Header{"Content-Type": []string{"application/json; charset=utf-8"}}, body)
	if err != nil {
		t.Fatalf("TransformBufferedResponse error pass-through returned error: %v", err)
	}
	if transformed.StatusCode != http.StatusBadGateway || transformed.ContentType != "application/json; charset=utf-8" || string(transformed.Body) != string(body) {
		t.Fatalf("unexpected pass-through response: %#v", transformed)
	}

	if got := firstNonEmptyGatewayString(" ", "\tvalue\t", "later"); got != "value" {
		t.Fatalf("firstNonEmptyGatewayString = %q, want value", got)
	}
	if got := intFromAnyGateway(int64(9)); got != 9 {
		t.Fatalf("intFromAnyGateway(int64) = %d, want 9", got)
	}
	if got := intFromAnyGateway("9"); got != 0 {
		t.Fatalf("intFromAnyGateway(string) = %d, want 0", got)
	}
}

func TestGoogleGeminiToolCallRoundTripWithChatCompletions(t *testing.T) {
	t.Parallel()

	protocol := &googleProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIChat}
	body := []byte(`{
		"model": "gemini-3-pro",
		"candidates": [{
			"content": {"parts": [
				{"text": "Checking progress."},
				{"functionCall": {"id": "gem_call_1", "name": "update_task_progress", "args": {"step": 1}}, "thoughtSignature": "sig_gem_1"}
			]},
			"finishReason": "STOP"
		}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 7, "totalTokenCount": 12}
	}`)

	transformed, err := protocol.TransformBufferedResponse(http.StatusOK, http.Header{"Content-Type": []string{"application/json"}}, body)
	if err != nil {
		t.Fatal(err)
	}
	var chatOut map[string]any
	if err := json.Unmarshal(transformed.Body, &chatOut); err != nil {
		t.Fatal(err)
	}
	choice := chatOut["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason = %#v, want tool_calls", choice["finish_reason"])
	}
	message := choice["message"].(map[string]any)
	if message["content"] != "Checking progress." {
		t.Fatalf("content = %#v, want Checking progress.", message["content"])
	}
	toolCalls := message["tool_calls"].([]any)
	toolCall := toolCalls[0].(map[string]any)
	if toolCall["thought_signature"] != "sig_gem_1" {
		t.Fatalf("thought_signature = %#v, want sig_gem_1", toolCall["thought_signature"])
	}
	extraGoogle := toolCall["extra_content"].(map[string]any)["google"].(map[string]any)
	if extraGoogle["thought_signature"] != "sig_gem_1" {
		t.Fatalf("extra_content.google.thought_signature = %#v, want sig_gem_1", extraGoogle["thought_signature"])
	}

	nextReq, err := canonicalRequestFromOpenAIChatPayload(map[string]any{
		"model": "gemini-3-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "start"},
			map[string]any{
				"role":    "assistant",
				"content": "Checking progress.",
				"tool_calls": []any{
					map[string]any{
						"id":   "gem_call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "update_task_progress",
							"arguments": `{"step":1}`,
						},
						"extra_content": map[string]any{
							"google": map[string]any{
								"thought_signature": "sig_gem_1",
							},
						},
					},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "gem_call_1", "content": "ok"},
		},
	}, "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateGoogleGeminiConversion(nextReq, canonicalProtocolGoogleGemini); err != nil {
		t.Fatalf("validateGoogleGeminiConversion rejected extra_content: %v", err)
	}
	encoded := encodeCanonicalRequestToGoogleGeminiPayload(nextReq, "gemini-3-pro")
	contents := encoded["contents"].([]any)
	modelParts := contents[1].(map[string]any)["parts"].([]any)
	if len(modelParts) != 2 {
		t.Fatalf("modelParts len = %d, want 2: %#v", len(modelParts), modelParts)
	}
	if modelParts[1].(map[string]any)["thoughtSignature"] != "sig_gem_1" {
		t.Fatalf("restored thoughtSignature = %#v, want sig_gem_1", modelParts[1])
	}
}

func TestProxyCanonicalStreamGoogleGeminiFunctionCallPreservesThoughtSignatureToChat(t *testing.T) {
	t.Parallel()

	rec, capture, started, err := proxyCanonicalStreamTest(t,
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Working.\"},{\"functionCall\":{\"id\":\"gem_call\",\"name\":\"update_task_progress\",\"args\":{\"ok\":true}},\"thoughtSignature\":\"sig_stream\"}]}}]}\n\n",
		canonicalProtocolGoogleGemini, canonicalProtocolOpenAIChat, canonicalStreamOptions{})
	if err != nil {
		t.Fatalf("proxyCanonicalStream returned error: %v", err)
	}
	if !started || !capture.streamCompleted {
		t.Fatalf("expected completed stream, started=%v capture=%+v", started, capture)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"id":"gem_call"`,
		`"name":"update_task_progress"`,
		`"thought_signature":"sig_stream"`,
		`"extra_content":{"google":{"thought_signature":"sig_stream"}}`,
		`"finish_reason":"tool_calls"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in stream, got %q", want, body)
		}
	}
}

func TestProxyCanonicalStreamChatExtraContentThoughtSignatureToGemini(t *testing.T) {
	t.Parallel()

	rec, capture, started, err := proxyCanonicalStreamTest(t,
		`data: {"id":"chatcmpl_extra","model":"gemini-3-pro","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"},"extra_content":{"google":{"thought_signature":"sig_chat_extra"}}}]}}]}`+"\n\n"+
			`data: {"id":"chatcmpl_extra","model":"gemini-3-pro","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`+"\n\n"+
			"data: [DONE]\n\n",
		canonicalProtocolOpenAIChat, canonicalProtocolGoogleGemini, canonicalStreamOptions{})
	if err != nil {
		t.Fatalf("proxyCanonicalStream returned error: %v", err)
	}
	if !started || !capture.streamCompleted {
		t.Fatalf("expected completed stream, started=%v capture=%+v", started, capture)
	}
	body := rec.Body.String()
	for _, want := range []string{`"name":"lookup"`, `"thoughtSignature":"sig_chat_extra"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in stream, got %q", want, body)
		}
	}
}
