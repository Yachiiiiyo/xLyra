package gateway

import (
	"context"
	"maps"
	"regexp"
	"strings"
	"time"
)

const geminiSkipThoughtSignature = "skip_thought_signature_validator"

type thinkingHistoryContextKey struct{}

type thinkingHistory struct {
	strip bool
	found bool
}

func withThinkingHistory(ctx context.Context, history *thinkingHistory) context.Context {
	return context.WithValue(ctx, thinkingHistoryContextKey{}, history)
}

func applyThinkingHistory(ctx context.Context, payload map[string]any) map[string]any {
	history, _ := ctx.Value(thinkingHistoryContextKey{}).(*thinkingHistory)
	if history == nil {
		return payload
	}
	stripped, changed := stripThinkingHistory(payload)
	history.found = changed
	if history.strip {
		return stripped
	}
	return payload
}

var thinkingHistoryRejections = []*regexp.Regexp{
	regexp.MustCompile("signature.*thinking|thinking.*signature"),
	regexp.MustCompile("thinking.*cannot be modified"),
	regexp.MustCompile("thought[ _]?signature"),
	regexp.MustCompile("invalid_encrypted_content"),
	regexp.MustCompile("encrypted[ _]content.*(verif|invalid|decrypt|pars)|(invalid|decrypt|pars).*encrypted[ _]content"),
	regexp.MustCompile("item .*'rs_.*not found"),
	regexp.MustCompile("without its required .?reasoning.? item"),
}

func thinkingHistoryRejected(result gatewayAttemptResult) bool {
	if result.success || result.responseStarted || result.errorType == "downstream_client_cancelled" {
		return false
	}
	text := strings.ToLower(strings.Join([]string{result.upstreamErrorCode, result.upstreamFailure.Code, result.upstreamFailure.Message, result.errorMessage}, " "))
	text = strings.Join(strings.Fields(text), " ")
	for _, pattern := range thinkingHistoryRejections {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

func canRetryWithoutThinking(ctx context.Context, history *thinkingHistory, result gatewayAttemptResult, deadline time.Time) bool {
	return history.found && ctx.Err() == nil && (deadline.IsZero() || fitsFailoverBudget(0, deadline)) && thinkingHistoryRejected(result)
}

func stripThinkingHistory(payload map[string]any) (map[string]any, bool) {
	out := maps.Clone(payload)
	changed := false
	if messages, ok := payload["messages"].([]any); ok {
		if next, ok := stripMessagesThinking(messages); ok {
			out["messages"], changed = next, true
			if thinking, _ := payload["thinking"].(map[string]any); anyString(thinking["type"]) == "enabled" && endsInToolLoop(next) {
				out["thinking"] = map[string]any{"type": "disabled"}
			}
		}
	}
	if input, ok := payload["input"].([]any); ok {
		if next, ok := stripResponsesReasoning(input); ok {
			out["input"], changed = next, true
		}
	}
	if contents, ok := payload["contents"].([]any); ok {
		if next, ok := stripGeminiThoughts(contents); ok {
			out["contents"], changed = next, true
		}
	}
	return out, changed
}

func stripMessagesThinking(messages []any) ([]any, bool) {
	out := make([]any, 0, len(messages))
	changed := false
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		if anyString(message["role"]) != "assistant" {
			out = append(out, raw)
			continue
		}
		next := maps.Clone(message)
		touched := false
		for _, key := range []string{"reasoning_details", "thinking_signature"} {
			if _, ok := next[key]; ok {
				delete(next, key)
				touched = true
			}
		}
		if calls, ok := message["tool_calls"].([]any); ok {
			if replaced, ok := skipChatThoughtSignatures(calls); ok {
				next["tool_calls"] = replaced
				touched = true
			}
		}
		if content, ok := message["content"].([]any); ok {
			kept := make([]any, 0, len(content))
			for _, block := range content {
				item, _ := block.(map[string]any)
				switch anyString(item["type"]) {
				case "thinking", "redacted_thinking":
				default:
					kept = append(kept, block)
				}
			}
			if len(kept) != len(content) {
				touched = true
				next["content"] = kept
				if len(kept) == 0 && next["tool_calls"] == nil {
					changed = true
					continue
				}
			}
		}
		if !touched {
			out = append(out, raw)
			continue
		}
		changed = true
		out = append(out, next)
	}
	return out, changed
}

func skipChatThoughtSignatures(calls []any) ([]any, bool) {
	out := make([]any, 0, len(calls))
	changed := false
	for _, raw := range calls {
		call, _ := raw.(map[string]any)
		extra, _ := call["extra_content"].(map[string]any)
		google, _ := extra["google"].(map[string]any)
		direct := thoughtSignatureFromMetadata(call) != ""
		nested := thoughtSignatureFromMetadata(google) != ""
		if !direct && !nested {
			out = append(out, raw)
			continue
		}
		changed = true
		next := maps.Clone(call)
		if direct {
			replaceThoughtSignature(next)
		}
		if nested {
			google = maps.Clone(google)
			replaceThoughtSignature(google)
			extra = maps.Clone(extra)
			extra["google"] = google
			next["extra_content"] = extra
		}
		out = append(out, next)
	}
	return out, changed
}

func replaceThoughtSignature(values map[string]any) {
	for _, key := range []string{"thought_signature", "thoughtSignature"} {
		if _, ok := values[key]; ok {
			values[key] = geminiSkipThoughtSignature
		}
	}
}

func endsInToolLoop(messages []any) bool {
	if len(messages) == 0 {
		return false
	}
	last, _ := messages[len(messages)-1].(map[string]any)
	content, _ := last["content"].([]any)
	for _, raw := range content {
		block, _ := raw.(map[string]any)
		if anyString(block["type"]) == "tool_result" {
			return true
		}
	}
	return false
}

func stripResponsesReasoning(input []any) ([]any, bool) {
	out := make([]any, 0, len(input))
	changed := false
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		switch anyString(item["type"]) {
		case "reasoning":
			changed = true
			continue
		case "item_reference":
			if strings.HasPrefix(anyString(item["id"]), "rs_") {
				changed = true
				continue
			}
		case "message", "function_call", "custom_tool_call":
			if _, ok := item["id"]; ok {
				item = maps.Clone(item)
				delete(item, "id")
				out = append(out, item)
				continue
			}
		}
		out = append(out, raw)
	}
	return out, changed
}

func stripGeminiThoughts(contents []any) ([]any, bool) {
	out := make([]any, 0, len(contents))
	changed := false
	for _, raw := range contents {
		content, _ := raw.(map[string]any)
		parts, _ := content["parts"].([]any)
		if anyString(content["role"]) != "model" || len(parts) == 0 {
			out = append(out, raw)
			continue
		}
		kept := make([]any, 0, len(parts))
		touched := false
		firstCall := true
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			if thought, _ := part["thought"].(bool); thought {
				touched = true
				continue
			}
			call := part["functionCall"] != nil || part["function_call"] != nil
			signature := thoughtSignatureFromMetadata(part)
			needsSkip := call && (firstCall || signature != "") && signature != geminiSkipThoughtSignature
			firstCall = firstCall && !call
			if !needsSkip && (signature == "" || signature == geminiSkipThoughtSignature) {
				kept = append(kept, rawPart)
				continue
			}
			touched = true
			next := maps.Clone(part)
			delete(next, "thoughtSignature")
			delete(next, "thought_signature")
			if call {
				next["thoughtSignature"] = geminiSkipThoughtSignature
			}
			kept = append(kept, next)
		}
		if !touched {
			out = append(out, raw)
			continue
		}
		changed = true
		if len(kept) == 0 {
			continue
		}
		next := maps.Clone(content)
		next["parts"] = kept
		out = append(out, next)
	}
	return out, changed
}
