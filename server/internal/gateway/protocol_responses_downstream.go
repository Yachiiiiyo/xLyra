package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var synthesizedResponseCounter uint64

const (
	responsesPreOutputMaxBytes             = 16 << 20
	responsesPreOutputMaxLine              = 32 << 20
	responsesPreOutputCommitEventMaxLength = 128
)

var errResponsesPreOutputTooLarge = errors.New("responses pre-output stream exceeded the buffering limit")

type responsesPreOutputDisposition uint8

const (
	responsesPreOutputDefer responsesPreOutputDisposition = iota
	responsesPreOutputCommit
	responsesPreOutputFail
)

type chatChoice struct {
	Index        int         `json:"index"`
	Message      chatMessage `json:"message"`
	Delta        chatMessage `json:"delta"`
	FinishReason string      `json:"finish_reason"`
}

type chatMessage struct {
	Role              string         `json:"role"`
	Content           any            `json:"content"`
	ReasoningContent  string         `json:"reasoning_content,omitempty"`
	Reasoning         any            `json:"reasoning,omitempty"`
	Thinking          string         `json:"thinking,omitempty"`
	ThinkingSignature string         `json:"thinking_signature,omitempty"`
	ToolCalls         []chatToolCall `json:"tool_calls"`
	Annotations       []any          `json:"annotations,omitempty"`
}

type chatToolCall struct {
	Index                 int                       `json:"index"`
	ID                    string                    `json:"id"`
	Type                  string                    `json:"type"`
	ThoughtSignature      string                    `json:"thought_signature,omitempty"`
	ThoughtSignatureCamel string                    `json:"thoughtSignature,omitempty"`
	ExtraContent          *chatToolCallExtraContent `json:"extra_content,omitempty"`
	Function              struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatToolCallExtraContent struct {
	Google *chatToolCallGoogleExtraContent `json:"google,omitempty"`
}

type chatToolCallGoogleExtraContent struct {
	ThoughtSignature      string `json:"thought_signature,omitempty"`
	ThoughtSignatureCamel string `json:"thoughtSignature,omitempty"`
}

func proxyChatCompletionsStreamAsResponses(ctx context.Context, w http.ResponseWriter, resp *http.Response, startedAt time.Time) (streamCaptureState, bool, error) {
	return proxyCanonicalStream(ctx, w, resp, startedAt, canonicalProtocolOpenAIChat, canonicalProtocolOpenAIResponses, canonicalStreamOptions{IncludeUsage: true, RequireUsage: true})
}

func proxyResponsesStreamPassthrough(ctx context.Context, w http.ResponseWriter, resp *http.Response, startedAt time.Time) (streamCaptureState, bool, error) {
	capture := streamCaptureState{}
	if resp == nil || resp.Body == nil {
		capture.endReason = "upstream_stream_missing_body"
		return capture, false, fmt.Errorf("upstream stream body is not available")
	}
	flusher, _ := w.(http.Flusher)
	reader := bufio.NewReader(resp.Body)
	headersWritten := false
	var preOutput bytes.Buffer
	writeHeaders := func() {
		if headersWritten {
			return
		}
		copyStreamingHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		headersWritten = true
	}
	client := newResponsesSSEExit(ctx, w, flusher, &capture)
	thinkingInspector := newResponsesThinkingStreamInspector()
	defer thinkingInspector.flush()
	commitPreOutput := func() error {
		if headersWritten {
			return nil
		}
		capture.firstByteLatency = firstNonZero(capture.firstByteLatency, time.Since(startedAt).Milliseconds())
		writeHeaders()
		if preOutput.Len() == 0 {
			return nil
		}
		if writeErr := client.Write(preOutput.Bytes()); writeErr != nil {
			return writeErr
		}
		preOutput.Reset()
		return nil
	}
	writeLine := func(line []byte) error {
		if !headersWritten {
			_, err := preOutput.Write(line)
			if responsesStreamPreOutputBufferedEvent(line) {
				capture.preOutputEventsBuffered++
			}
			return err
		}
		return client.Write(line)
	}
	finishClient := func() error {
		if !headersWritten {
			return nil
		}
		return client.finishTerminal()
	}
	for {
		if err := ctx.Err(); err != nil {
			if capture.endReason == "" {
				capture.endReason = "downstream_client_cancelled"
			}
			return capture, headersWritten, err
		}
		var line []byte
		var err error
		if headersWritten {
			line, err = reader.ReadBytes('\n')
		} else {
			line, err = readResponsesPreOutputLine(reader)
			if errors.Is(err, errResponsesPreOutputTooLarge) {
				capture.endReason = "upstream_stream_preoutput_too_large"
				return capture, false, err
			}
		}
		if len(line) > 0 {
			observeUpstreamStreamModel(line, &capture)
			if normalizedLine, changed := normalizeResponsesStreamDataLine(line); changed {
				line = normalizedLine
			}
			if !headersWritten {
				disposition, commitEvent, failure := responsesStreamPreOutputInspectLine(line)
				switch disposition {
				case responsesPreOutputFail:
					inspectResponsesStreamLine(line, &capture)
					if capture.endReason == "" {
						capture.endReason = "upstream_stream_error"
						capture.errorDetail = truncatedStreamErrorDetail(string(failure.Body))
					}
					capture.preOutputFailureDeferred = true
					capture.semanticFailure = failure
					return capture, false, nil
				case responsesPreOutputCommit:
					if capture.preOutputCommitEventType == "" {
						capture.preOutputCommitEventType = commitEvent
					}
					if commitErr := commitPreOutput(); commitErr != nil {
						capture.endReason = "downstream_stream_write_failed"
						return capture, headersWritten, commitErr
					}
				case responsesPreOutputDefer:
					if preOutput.Len()+len(line) > responsesPreOutputMaxBytes {
						capture.endReason = "upstream_stream_preoutput_too_large"
						return capture, false, errResponsesPreOutputTooLarge
					}
				}
			}
			if writeErr := writeLine(line); writeErr != nil {
				if capture.endReason == "" {
					capture.endReason = "downstream_stream_write_failed"
				}
				return capture, headersWritten, writeErr
			}
			inspectResponsesStreamLine(line, &capture)
			thinkingInspector.inspect(line)
		}
		if err == nil {
			continue
		}
		if err == io.EOF {
			if finishErr := finishClient(); finishErr != nil {
				if capture.endReason == "" {
					capture.endReason = "downstream_stream_write_failed"
				}
				return capture, headersWritten, finishErr
			}
			if capture.streamCompleted {
				capture.endReason = "done"
			} else if capture.endReason != "" {
				// Preserve semantic terminal states such as response_incomplete or upstream_stream_error.
			} else if capture.sawDone {
				capture.streamCompleted = true
				capture.endReason = "done"
			} else if headersWritten {
				capture.endReason = "upstream_stream_eof"
			} else {
				capture.endReason = "upstream_stream_empty"
			}
			return capture, headersWritten, nil
		}
		if finishErr := finishClient(); finishErr != nil {
			if capture.endReason == "" {
				capture.endReason = "downstream_stream_write_failed"
			}
			return capture, headersWritten, finishErr
		}
		if capture.endReason == "" && (capture.streamCompleted || capture.sawDone) {
			capture.streamCompleted = true
			capture.endReason = "done"
			return capture, headersWritten, nil
		}
		if capture.endReason == "" {
			capture.endReason = "upstream_stream_read_failed"
		}
		return capture, headersWritten, err
	}
}

func readResponsesPreOutputLine(reader *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, reader.Size())
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > responsesPreOutputMaxLine {
			return nil, errResponsesPreOutputTooLarge
		}
		line = append(line, fragment...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func responsesStreamPreOutputDispositionForLine(line []byte) (responsesPreOutputDisposition, *upstreamSemanticFailure) {
	disposition, _, failure := responsesStreamPreOutputInspectLine(line)
	return disposition, failure
}

func responsesStreamPreOutputCommitEventType(line []byte) string {
	_, eventType, _ := responsesStreamPreOutputInspectLine(line)
	return eventType
}

func responsesStreamPreOutputInspectLine(line []byte) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	data, done, ok := sseDataFromLine(line)
	if !ok {
		return responsesPreOutputDefer, "", nil
	}
	if done {
		return responsesPreOutputCommit, "[DONE]", nil
	}
	if strings.TrimSpace(data) == "" {
		return responsesPreOutputDefer, "", nil
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		if json.Valid([]byte(data)) {
			return responsesPreOutputCommit, "unknown_json", nil
		}
		return responsesPreOutputCommit, "malformed_data", nil
	}
	eventType := strings.ToLower(strings.TrimSpace(anyString(event["type"])))
	commitType := truncatePreOutputCommitEventType(eventType)
	if commitType == "" {
		commitType = "unknown_json"
	}
	if failure, failed := semanticFailureFromObject(event, []byte(data)); failed {
		return responsesPreOutputFail, commitType, failure
	}
	switch eventType {
	case "response.created", "response.in_progress", "response.queued", "response.metadata", "keepalive", "ping":
		return responsesPreOutputDefer, commitType, nil
	case "response.completed", "response.incomplete":
		return responsesPreOutputCommit, commitType, nil
	case "response.output_item.added", "response.output_item.done":
		if responsesOutputItemStartsBusiness(event["item"]) {
			return responsesPreOutputCommit, commitType, nil
		}
		return responsesPreOutputDefer, commitType, nil
	case "response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		if responsesContentPartStartsBusiness(event["part"]) || responsesContentPartStartsBusiness(event["content_part"]) {
			return responsesPreOutputCommit, commitType, nil
		}
		return responsesPreOutputDefer, commitType, nil
	case "response.image_generation_call.in_progress", "response.image_generation_call.generating",
		"response.web_search_call.in_progress",
		"response.file_search_call.in_progress",
		"response.code_interpreter_call.in_progress",
		"response.mcp_call.in_progress", "response.mcp_list_tools.in_progress",
		"response.tool_call.started":
		return responsesPreOutputDefer, commitType, nil
	case "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.reasoning_text.delta", "response.reasoning_text.done",
		"response.reasoning_delta", "response.reasoning.done",
		"response.reasoning_summary.delta", "response.reasoning_summary.done",
		"response.reasoning.encrypted_content.delta", "response.reasoning.encrypted_content.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done",
		"response.code_interpreter_call_code.delta", "response.code_interpreter_call_code.done",
		"response.mcp_call_arguments.delta", "response.mcp_call_arguments.done",
		"response.audio.delta", "response.audio.done",
		"response.audio.transcript.delta", "response.audio.transcript.done",
		"response.output_text.annotation.added":
		if responsesEventHasBusinessOutput(event) {
			return responsesPreOutputCommit, commitType, nil
		}
		return responsesPreOutputDefer, commitType, nil
	default:
		if isResponsesPreOutputTelemetryEvent(eventType) && !responsesEventHasBusinessOutput(event) {
			return responsesPreOutputDefer, commitType, nil
		}
		return responsesPreOutputCommit, commitType, nil
	}
}

func isResponsesPreOutputTelemetryEvent(eventType string) bool {
	switch eventType {
	case "timing", "heartbeat", "metadata":
		return true
	}
	return strings.HasSuffix(eventType, ".timing") ||
		strings.HasSuffix(eventType, ".heartbeat") ||
		strings.HasSuffix(eventType, ".keepalive") ||
		strings.HasSuffix(eventType, ".ping") ||
		strings.HasSuffix(eventType, ".metadata")
}

func truncatePreOutputCommitEventType(value string) string {
	if len(value) <= responsesPreOutputCommitEventMaxLength {
		return value
	}
	end := responsesPreOutputCommitEventMaxLength
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}

func responsesOutputItemStartsBusiness(value any) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(anyString(object["type"]))) {
	case "", "message":
		content, _ := object["content"].([]any)
		for _, item := range content {
			if responsesContentPartStartsBusiness(item) {
				return true
			}
		}
		return responsesEventHasBusinessOutput(object)
	case "reasoning":
		summary, _ := object["summary"].([]any)
		for _, item := range summary {
			if responsesContentPartStartsBusiness(item) {
				return true
			}
		}
		content, _ := object["content"].([]any)
		for _, item := range content {
			if responsesContentPartStartsBusiness(item) {
				return true
			}
		}
		return responsesEventHasBusinessOutput(object)
	case "function_call", "custom_tool_call":
		for _, key := range []string{"arguments", "input"} {
			if responsesBusinessValuePresent(object[key]) {
				return true
			}
		}
		return false
	default:
		return responsesObjectHasNonStructuralPayload(object)
	}
}

func responsesContentPartStartsBusiness(value any) bool {
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(anyString(object["type"]))) {
	case "", "output_text", "refusal", "text", "summary_text", "reasoning_text", "input_text":
		return responsesEventHasBusinessOutput(object)
	default:
		return responsesObjectHasNonStructuralPayload(object)
	}
}

func responsesObjectHasNonStructuralPayload(object map[string]any) bool {
	for key, value := range object {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "type", "id", "status", "role", "call_id", "name", "index", "output_index", "content_index", "item_id", "sequence_number",
			"summary_index", "part_index", "response_id", "container_id", "server_label", "effort", "phase", "created_at", "obfuscation":
			continue
		}
		if responsesBusinessValuePresent(value) {
			return true
		}
	}
	return false
}

func responsesEventHasBusinessOutput(object map[string]any) bool {
	for _, key := range []string{
		"text", "refusal", "delta", "arguments", "result", "partial_image_b64", "partial_image",
		"stdout", "input", "output", "annotation", "patch", "command", "query",
		"encrypted_content", "code", "transcript", "reasoning_content", "thinking", "thinking_signature",
	} {
		if responsesBusinessValuePresent(object[key]) {
			return true
		}
	}
	return false
}

func responsesBusinessValuePresent(value any) bool {
	switch typed := value.(type) {
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return value != nil
	}
}

func responsesOutputItemHasContent(item *responsesOutputItem) bool {
	if item == nil {
		return false
	}
	if item.Arguments != "" || item.Result != "" || item.Output != nil || item.ReasoningContent != "" || item.Thinking != "" || item.ThinkingSignature != "" || strings.TrimSpace(item.EncryptedContent) != "" {
		return true
	}
	for _, content := range item.Summary {
		if responsesOutputContentHasText(&content) {
			return true
		}
	}
	if strings.EqualFold(strings.TrimSpace(item.Type), "function_call") || strings.EqualFold(strings.TrimSpace(item.Type), "custom_tool_call") {
		return item.Name != "" || item.CallID != ""
	}
	for _, content := range item.Content {
		if responsesOutputContentHasText(&content) {
			return true
		}
	}
	return false
}

func responsesOutputContentHasText(content *responsesOutputContent) bool {
	return content != nil && content.Text != ""
}

func responsesStreamPreOutputBufferedEvent(line []byte) bool {
	data, done, ok := sseDataFromLine(line)
	if !ok || done || strings.TrimSpace(data) == "" {
		return false
	}
	var event responsesStreamEvent
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return false
	}
	return strings.TrimSpace(event.Type) != ""
}

func inspectResponsesStreamLine(line []byte, capture *streamCaptureState) {
	if capture == nil {
		return
	}
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "data:") {
		return
	}
	data := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
	if data == "" {
		return
	}
	if data == "[DONE]" {
		capture.sawDone = true
		return
	}
	var event responsesStreamEvent
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return
	}
	switch event.Type {
	case "response.completed":
		capture.streamCompleted = true
		capture.sawDone = true
	case "response.incomplete":
		capture.endReason = "response_incomplete"
	case "response.error", "response.failed":
		capture.endReason = "upstream_stream_error"
		capture.errorDetail = truncatedStreamErrorDetail(data)
	case "response.output_text.annotation.added":
		appendStreamAnnotation(capture, event.Annotation)
	case "response.output_item.done":
		if event.Item != nil && event.Item.Type == "web_search_call" {
			capture.webSearchRequests++
		}
	}
	if event.Response != nil && event.Response.Usage != nil {
		capture.usage = completionUsageFromResponsesUsage(event.Response.Usage)
	}
}

func parseResponsesUsage(body []byte) completionUsage {
	var response responsesResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return completionUsage{}
	}
	usage := completionUsageFromResponsesUsage(response.Usage)
	for _, item := range response.Output {
		if item.Type == "web_search_call" {
			usage.WebSearchRequests++
		}
	}
	return usage
}

func responsesUsagePayload(usage completionUsage) map[string]any {
	return map[string]any{
		"input_tokens":  usage.PromptTokens,
		"output_tokens": usage.CompletionTokens,
		"total_tokens":  usage.TotalTokens,
		"input_tokens_details": map[string]any{
			"cached_tokens":      usage.CachedPromptTokens,
			"cache_write_tokens": usage.CacheWriteTokens,
			"image_tokens":       usage.InputImageTokens,
		},
		"output_tokens_details": map[string]any{
			"reasoning_tokens": usage.ReasoningTokens,
		},
	}
}

func normalizeResponsesStreamDataLine(line []byte) ([]byte, bool) {
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "data:") {
		return line, false
	}
	data := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
	if data == "" || data == "[DONE]" {
		return line, false
	}
	normalized, changed, err := normalizeResponsesJSONUsage([]byte(data))
	if err != nil || !changed {
		return line, false
	}
	suffix := []byte{}
	if bytes.HasSuffix(line, []byte("\r\n")) {
		suffix = []byte("\r\n")
	} else if bytes.HasSuffix(line, []byte("\n")) {
		suffix = []byte("\n")
	}
	rewritten := make([]byte, 0, len("data: ")+len(normalized)+len(suffix))
	rewritten = append(rewritten, "data: "...)
	rewritten = append(rewritten, normalized...)
	rewritten = append(rewritten, suffix...)
	return rewritten, true
}

func normalizeResponsesBufferedUsage(body []byte) []byte {
	normalized, changed, err := normalizeResponsesJSONUsage(body)
	if err != nil || !changed {
		return body
	}
	return normalized
}

func normalizeResponsesJSONUsage(data []byte) ([]byte, bool, error) {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, false, err
	}
	if !normalizeResponsesEnvelopeUsage(root) {
		return data, false, nil
	}
	normalized, err := json.Marshal(root)
	if err != nil {
		return nil, false, err
	}
	return normalized, true, nil
}

func normalizeResponsesEnvelopeUsage(root map[string]any) bool {
	changed := false
	if usage, ok := root["usage"].(map[string]any); ok {
		changed = normalizeResponsesUsageMap(usage) || changed
	}
	if response, ok := root["response"].(map[string]any); ok {
		if usage, ok := response["usage"].(map[string]any); ok {
			changed = normalizeResponsesUsageMap(usage) || changed
		}
	}
	return changed
}

func normalizeResponsesUsageMap(usage map[string]any) bool {
	changed := false
	reasoningTokens := int64(0)
	if completionDetails, ok := usage["completion_tokens_details"].(map[string]any); ok {
		reasoningTokens = payloadInt64(completionDetails["reasoning_tokens"])
	}
	inputDetails, ok := usage["input_tokens_details"].(map[string]any)
	if !ok {
		inputDetails = map[string]any{}
		usage["input_tokens_details"] = inputDetails
		changed = true
	}
	if _, ok := inputDetails["cached_tokens"]; !ok {
		inputDetails["cached_tokens"] = int64(0)
		changed = true
	}
	outputDetails, ok := usage["output_tokens_details"].(map[string]any)
	if !ok {
		outputDetails = map[string]any{}
		usage["output_tokens_details"] = outputDetails
		changed = true
	}
	if _, ok := outputDetails["reasoning_tokens"]; !ok {
		outputDetails["reasoning_tokens"] = reasoningTokens
		changed = true
	}
	return changed
}

func synthesizedResponseID() string {
	return fmt.Sprintf("resp_%d_%d", time.Now().UnixNano(), atomic.AddUint64(&synthesizedResponseCounter, 1))
}

func firstNonZero(value int64, fallback int64) int64 {
	if value != 0 {
		return value
	}
	return fallback
}
