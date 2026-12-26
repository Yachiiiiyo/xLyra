package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

type preOutputHold struct {
	protocol  canonicalProtocol
	eventName string
	terminal  bool
	ended     bool
}

func holdsPreOutput(protocol canonicalProtocol) bool {
	switch protocol {
	case canonicalProtocolOpenAIChat, canonicalProtocolAnthropicMessages, canonicalProtocolGoogleGemini:
		return true
	default:
		return false
	}
}

func holdUpstreamPreOutput(
	ctx context.Context,
	reader *bufio.Reader,
	protocol canonicalProtocol,
	capture *streamCaptureState,
	startedAt time.Time,
	inspectDiscarded func([]byte, *streamCaptureState),
) (*bufio.Reader, error) {
	hold := preOutputHold{protocol: protocol}
	var held [][]byte
	heldBytes := 0
	replay := func(readErr error) *bufio.Reader {
		var rest io.Reader = reader
		if readErr != nil {
			rest = failedReader{err: readErr}
		}
		return bufio.NewReader(io.MultiReader(bytes.NewReader(bytes.Join(held, nil)), rest))
	}
	discard := func() {
		for _, line := range held {
			observeUpstreamStreamModel(line, capture)
			if inspectDiscarded != nil {
				inspectDiscarded(line, capture)
			}
		}
		capture.streamCompleted = false
		capture.sawDone = false
	}
	for {
		if err := ctx.Err(); err != nil {
			discard()
			capture.endReason = "downstream_client_cancelled"
			return nil, err
		}
		line, oversized, err := readPreOutputLine(reader)
		if len(line) > 0 {
			noteUpstreamActivity(ctx)
			if capture.firstByteLatency == 0 {
				capture.firstByteLatency = time.Since(startedAt).Milliseconds()
			}
			if oversized && !bytes.HasPrefix(line, []byte(":")) {
				// Inline media can exceed the hold limit in one event; it is output.
				held = append(held, line)
				capture.preOutputCommitEventType = "oversized_line"
				return replay(err), nil
			}
			disposition, commitEvent, failure := hold.inspect(line)
			switch disposition {
			case responsesPreOutputFail:
				held = append(held, line)
				discard()
				capture.endReason = "upstream_stream_error"
				capture.errorDetail = truncatedStreamErrorDetail(string(failure.Body))
				capture.preOutputFailureDeferred = true
				capture.semanticFailure = failure
				return nil, nil
			case responsesPreOutputCommit:
				held = append(held, line)
				capture.preOutputCommitEventType = truncatePreOutputCommitEventType(commitEvent)
				return replay(err), nil
			}
			if heldBytes+len(line) > responsesPreOutputMaxBytes {
				discard()
				capture.endReason = "upstream_stream_preoutput_too_large"
				return nil, errResponsesPreOutputTooLarge
			}
			held = append(held, line)
			heldBytes += len(line)
			if data, done, ok := sseDataFromLine(line); ok && !done && data != "" {
				capture.preOutputEventsBuffered++
			}
			if hold.ended {
				discard()
				capture.endReason = "upstream_stream_empty"
				return nil, nil
			}
		}
		if err != nil {
			if hold.terminal {
				return replay(err), nil
			}
			discard()
			if err == io.EOF {
				capture.endReason = "upstream_stream_empty"
				return nil, nil
			}
			capture.endReason = "upstream_stream_read_failed"
			return nil, err
		}
	}
}

func readPreOutputLine(reader *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		line = append(line, fragment...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, false, err
		}
		if len(line) > responsesPreOutputMaxLine {
			return line, true, nil
		}
	}
}

type failedReader struct {
	err error
}

func (r failedReader) Read([]byte) (int, error) {
	return 0, r.err
}

func (h *preOutputHold) inspect(line []byte) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	text := strings.TrimSpace(string(line))
	if text == "" {
		h.eventName = ""
		return responsesPreOutputDefer, "", nil
	}
	if name, ok := strings.CutPrefix(text, "event:"); ok {
		h.eventName = strings.ToLower(strings.TrimSpace(name))
		return responsesPreOutputDefer, "", nil
	}
	data, done, ok := sseDataFromLine(line)
	if !ok {
		if strings.HasPrefix(text, ":") || strings.HasPrefix(text, "data:") || strings.HasPrefix(text, "id:") || strings.HasPrefix(text, "retry:") {
			return responsesPreOutputDefer, "", nil
		}
		if failure, failed := semanticFailureFromJSON([]byte(text)); failed {
			return responsesPreOutputFail, "", failure
		}
		return responsesPreOutputCommit, "non_sse", nil
	}
	if done {
		return h.terminalDisposition("[DONE]")
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(data), &root); err != nil || root == nil {
		if h.eventName == "error" {
			return responsesPreOutputFail, "", &upstreamSemanticFailure{Code: "error", Message: data, Body: []byte(data)}
		}
		return responsesPreOutputCommit, "unknown_data", nil
	}
	switch value := root["error"].(type) {
	case string:
		if value == "" {
			delete(root, "error")
		}
	case bool:
		if !value {
			delete(root, "error")
		}
	case map[string]any:
		if len(value) == 0 {
			delete(root, "error")
		}
	}
	if h.protocol == canonicalProtocolOpenAIChat && chatChunkHasOutput(root) {
		return responsesPreOutputCommit, "chat.output", nil
	}
	if failure, failed := semanticFailureFromObject(root, []byte(data)); failed {
		return responsesPreOutputFail, "", failure
	}
	if h.eventName == "error" {
		return responsesPreOutputFail, "", &upstreamSemanticFailure{
			Code:    "error",
			Message: nonEmptyString(anyString(root["message"]), "upstream stream returned an error"),
			Body:    []byte(data),
		}
	}
	switch h.protocol {
	case canonicalProtocolAnthropicMessages:
		return h.inspectMessages(root)
	case canonicalProtocolGoogleGemini:
		return h.inspectGemini(root)
	default:
		return h.inspectChat(root)
	}
}

func (h *preOutputHold) terminalDisposition(event string) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	if h.terminal {
		return responsesPreOutputCommit, event, nil
	}
	h.ended = true
	return responsesPreOutputDefer, "", nil
}

func (h *preOutputHold) unknownDisposition(root map[string]any) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	eventType := strings.ToLower(strings.TrimSpace(anyString(root["type"])))
	if eventType == "ping" || eventType == "keepalive" || isResponsesPreOutputTelemetryEvent(eventType) {
		return responsesPreOutputDefer, "", nil
	}
	return responsesPreOutputCommit, "unknown_data", nil
}

func chatChunkHasOutput(root map[string]any) bool {
	choices, _ := root["choices"].([]any)
	for _, item := range choices {
		choice, _ := item.(map[string]any)
		if responsesBusinessValuePresent(choice["text"]) {
			return true
		}
		for _, key := range []string{"delta", "message"} {
			delta, _ := choice[key].(map[string]any)
			for field, value := range delta {
				if field != "role" && responsesBusinessValuePresent(value) {
					return true
				}
			}
		}
	}
	return false
}

func (h *preOutputHold) inspectChat(root map[string]any) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	rawChoices, hasChoices := root["choices"]
	choices, isList := rawChoices.([]any)
	usage, _ := root["usage"].(map[string]any)
	if hasChoices && rawChoices != nil && !isList {
		return responsesPreOutputCommit, "unknown_data", nil
	}
	for _, item := range choices {
		choice, _ := item.(map[string]any)
		if reason := strings.TrimSpace(anyString(choice["finish_reason"])); reason != "" && reason != "error" {
			return responsesPreOutputCommit, "chat.finish_reason", nil
		}
	}
	if payloadInt64(usage["completion_tokens"]) > 0 || (len(choices) == 0 && payloadInt64(usage["total_tokens"])+payloadInt64(usage["prompt_tokens"]) > 0) {
		h.terminal = true
	}
	if !hasChoices && usage == nil {
		return h.unknownDisposition(root)
	}
	return responsesPreOutputDefer, "", nil
}

func (h *preOutputHold) inspectMessages(root map[string]any) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	eventType := strings.TrimSpace(anyString(root["type"]))
	delta, _ := root["delta"].(map[string]any)
	switch eventType {
	case "ping", "content_block_stop":
	case "message_start":
		message, _ := root["message"].(map[string]any)
		if content, _ := message["content"].([]any); len(content) > 0 {
			return responsesPreOutputCommit, eventType, nil
		}
	case "content_block_start":
		block, _ := root["content_block"].(map[string]any)
		switch anyString(block["type"]) {
		case "text", "thinking":
			for _, key := range []string{"text", "thinking", "signature", "citations"} {
				if responsesBusinessValuePresent(block[key]) {
					return responsesPreOutputCommit, eventType, nil
				}
			}
		default:
			return responsesPreOutputCommit, eventType, nil
		}
	case "content_block_delta":
		for key, value := range delta {
			if key != "type" && responsesBusinessValuePresent(value) {
				return responsesPreOutputCommit, eventType, nil
			}
		}
	case "message_delta":
		if strings.TrimSpace(anyString(delta["stop_reason"])) != "" {
			return responsesPreOutputCommit, eventType, nil
		}
		usage, _ := root["usage"].(map[string]any)
		if payloadInt64(usage["output_tokens"]) > 0 {
			h.terminal = true
		}
	case "message_stop":
		return h.terminalDisposition(eventType)
	default:
		return h.unknownDisposition(root)
	}
	return responsesPreOutputDefer, "", nil
}

func (h *preOutputHold) inspectGemini(root map[string]any) (responsesPreOutputDisposition, string, *upstreamSemanticFailure) {
	if response, ok := root["response"].(map[string]any); ok && root["candidates"] == nil {
		root = response
	}
	candidates, _ := root["candidates"].([]any)
	usage, _ := root["usageMetadata"].(map[string]any)
	feedback, _ := root["promptFeedback"].(map[string]any)
	if root["candidates"] == nil && usage == nil && feedback == nil {
		return h.unknownDisposition(root)
	}
	for _, item := range candidates {
		candidate, _ := item.(map[string]any)
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				return responsesPreOutputCommit, "unknown_data", nil
			}
			for key, value := range part {
				if key != "thought" && responsesBusinessValuePresent(value) {
					return responsesPreOutputCommit, "gemini.part", nil
				}
			}
		}
		if reason := strings.TrimSpace(anyString(candidate["finishReason"])); reason != "" && reason != "FINISH_REASON_UNSPECIFIED" {
			return responsesPreOutputCommit, "gemini.finishReason", nil
		}
	}
	if responsesBusinessValuePresent(feedback["blockReason"]) {
		return responsesPreOutputCommit, "gemini.blockReason", nil
	}
	if payloadInt64(usage["candidatesTokenCount"]) > 0 || payloadInt64(usage["thoughtsTokenCount"]) > 0 {
		h.terminal = true
	}
	return responsesPreOutputDefer, "", nil
}
