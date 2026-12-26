package gateway

import (
	"slices"
	"strings"
	"sync"
	"time"

	"xlyra/server/internal/ratelimit"
	routeengine "xlyra/server/internal/router"
)

func (h Handler) ruleFeatures(request gatewayRequest, now time.Time) func() routeengine.RuleFeatures {
	return sync.OnceValue(func() routeengine.RuleFeatures {
		tokens := estimatedInputTokens(request)
		return routeengine.RuleFeatures{
			Protocol:        ruleProtocol(request.DownstreamPath),
			InputTokens:     &tokens,
			HasImage:        requestHasImage(request),
			ReasoningEffort: requestedReasoningEffort(request.Payload),
			Now:             now,
			Location:        h.timeZone.Location,
		}
	})
}

func ruleProtocol(downstreamPath string) string {
	switch downstreamPath {
	case gatewayEndpointChatCompletions:
		return routeengine.RuleProtocolChat
	case gatewayEndpointResponses:
		return routeengine.RuleProtocolResponses
	case gatewayEndpointMessages:
		return routeengine.RuleProtocolMessages
	case gatewayEndpointGeminiGenerate:
		return routeengine.RuleProtocolGemini
	}
	return ""
}

func requestedReasoningEffort(payload map[string]any) string {
	if effort := reasoningEffortFromPayload(payload); effort != "" {
		return effort
	}
	outputConfig, _ := payload["output_config"].(map[string]any)
	generationConfig, _ := payload["generationConfig"].(map[string]any)
	thinkingConfig, _ := generationConfig["thinkingConfig"].(map[string]any)
	for _, value := range []any{outputConfig["effort"], thinkingConfig["thinkingLevel"]} {
		if effort := strings.ToLower(strings.TrimSpace(anyString(value))); isSupportedReasoningEffort(effort) {
			return effort
		}
	}
	return ""
}

func estimatedInputTokens(request gatewayRequest) int {
	tokens := ratelimit.EstimatePromptTokens(request.Payload) - int64(inlineDataLength(request.Payload)/4)
	return int(max(tokens, 1))
}

func inlineDataLength(value any) int {
	total := 0
	switch typed := value.(type) {
	case string:
		if strings.HasPrefix(typed, "data:") {
			return len(typed)
		}
	case []any:
		for _, item := range typed {
			total += inlineDataLength(item)
		}
	case map[string]any:
		_, hasMime := typed["mimeType"]
		_, hasSnakeMime := typed["mime_type"]
		base64Block := typed["type"] == "base64" || hasMime || hasSnakeMime
		for key, item := range typed {
			if text, ok := item.(string); ok && base64Block && key == "data" && !strings.HasPrefix(text, "data:") {
				total += len(text)
				continue
			}
			total += inlineDataLength(item)
		}
	}
	return total
}

func requestHasImage(request gatewayRequest) bool {
	canonical := request.Canonical
	if canonical == nil {
		return false
	}
	if canonical.Image != nil && len(canonical.Image.Images) > 0 {
		return true
	}
	return slices.ContainsFunc(canonical.Messages, func(message canonicalMessage) bool {
		return slices.ContainsFunc(message.Content, isImageContent) || containsImageBlock(message.Output)
	})
}

func isImageContent(part canonicalContentPart) bool {
	mime := strings.ToLower(strings.TrimSpace(part.MimeType))
	if strings.HasPrefix(mime, "image/") {
		return true
	}
	return part.Type == "input_image" && mime == ""
}

func containsImageBlock(value any) bool {
	switch typed := value.(type) {
	case []any:
		return slices.ContainsFunc(typed, containsImageBlock)
	case map[string]any:
		switch typed["type"] {
		case "image", "input_image", "image_url":
			return true
		}
		return containsImageBlock(typed["content"])
	}
	return false
}
