package gateway

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
)

func encodeCanonicalRequestToGoogleGeminiPayload(request canonicalRequest, upstreamModel string) map[string]any {
	out := map[string]any{
		"contents": geminiCanonicalMessagesToContents(request.Messages, preserveCanonicalToolCalls(request.SourceProtocol)),
	}
	if system := geminiCanonicalSystemInstruction(request); len(system) > 0 {
		out["systemInstruction"] = map[string]any{
			"role":  "user",
			"parts": system,
		}
	}
	if generationConfig := geminiCanonicalGenerationConfig(request); len(generationConfig) > 0 {
		out["generationConfig"] = generationConfig
	}
	geminiTools := filterWebSearchTools(request.Tools, canonicalProtocolGoogleGemini, upstreamModel)
	geminiTools = dropWebSearchWhenGeminiCannotMix(geminiTools, upstreamModel)
	if tools := geminiCanonicalTools(geminiTools); len(tools) > 0 {
		out["tools"] = tools
		if geminiCanonicalToolsHaveFunctions(geminiTools) {
			out["toolConfig"] = geminiCanonicalToolConfig(request.ToolChoice)
		}
	}
	return out
}

func geminiCanonicalToolConfig(choice any) map[string]any {
	mode := "AUTO"
	calling := map[string]any{}
	switch value := choice.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "none":
			mode = "NONE"
		case "required":
			mode = "ANY"
		}
	case map[string]any:
		if name := canonicalToolChoiceFunctionName(value); name != "" {
			mode = "ANY"
			calling["allowedFunctionNames"] = []any{name}
		} else {
			switch strings.ToLower(strings.TrimSpace(anyString(value["mode"]))) {
			case "none":
				mode = "NONE"
			case "any", "required":
				mode = "ANY"
			case "auto":
				mode = "AUTO"
			}
		}
	}
	calling["mode"] = mode
	return map[string]any{"functionCallingConfig": calling}
}

func geminiCanonicalMessagesToContents(messages []canonicalMessage, preserveUnsignedToolCalls bool) []any {
	contents := make([]any, 0, len(messages))
	pendingToolCalls := map[string]canonicalToolCall{}
	for i := 0; i < len(messages); {
		message := messages[i]
		role := strings.TrimSpace(message.Role)
		if role == "system" || role == "developer" {
			i++
			continue
		}
		if message.Type == "function_call" {
			calls := make([]canonicalToolCall, 0, 1)
			for i < len(messages) && messages[i].Type == "function_call" {
				call := canonicalToolCall{
					ID:        strings.TrimSpace(nonEmptyString(messages[i].ToolCallID, messages[i].ID)),
					Type:      "function",
					Name:      messages[i].Name,
					Arguments: messages[i].Arguments,
					Metadata:  messages[i].Metadata,
				}
				calls = append(calls, call)
				i++
			}
			if len(calls) > 0 {
				structuredCalls, degradedParts := geminiSplitFunctionCallsBySignature(calls, preserveUnsignedToolCalls)
				parts := append([]any{}, degradedParts...)
				parts = append(parts, geminiFunctionCallParts(structuredCalls)...)
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
				pendingToolCalls = geminiPendingToolCalls(structuredCalls)
			}
			continue
		}
		if message.Type == "function_call_output" || role == "tool" {
			outputs := make([]canonicalMessage, 0, 1)
			for i < len(messages) {
				nextRole := strings.TrimSpace(messages[i].Role)
				if messages[i].Type != "function_call_output" && nextRole != "tool" {
					break
				}
				outputs = append(outputs, messages[i])
				i++
			}
			contents = append(contents, map[string]any{
				"role":  "user",
				"parts": geminiFunctionResponseParts(outputs, pendingToolCalls),
			})
			pendingToolCalls = map[string]canonicalToolCall{}
			continue
		}
		var parts []any
		for _, thinking := range message.Thinking {
			part := map[string]any{"text": thinking.Thinking, "thought": true}
			if signature := strings.TrimSpace(thinking.Signature); signature != "" {
				part["thoughtSignature"] = signature
			}
			parts = append(parts, part)
		}
		if len(message.ToolCalls) > 0 && len(message.Content) == 0 && len(message.Thinking) == 0 {
			parts = nil
		} else {
			parts = append(parts, geminiCanonicalContentParts(message.Content, message.RawContent)...)
		}
		if len(message.ToolCalls) > 0 {
			structuredCalls, degradedParts := geminiSplitFunctionCallsBySignature(message.ToolCalls, preserveUnsignedToolCalls)
			parts = append(parts, degradedParts...)
			parts = append(parts, geminiFunctionCallParts(structuredCalls)...)
		}
		if len(parts) == 0 {
			parts = []any{map[string]any{"text": ""}}
		}
		contents = append(contents, map[string]any{
			"role":  geminiMessageRole(role),
			"parts": parts,
		})
		if len(message.ToolCalls) > 0 {
			structuredCalls, _ := geminiSplitFunctionCallsBySignature(message.ToolCalls, preserveUnsignedToolCalls)
			pendingToolCalls = geminiPendingToolCalls(structuredCalls)
		} else {
			pendingToolCalls = map[string]canonicalToolCall{}
		}
		i++
	}
	if len(contents) == 0 {
		contents = append(contents, map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": ""}},
		})
	}
	return contents
}

func preserveCanonicalToolCalls(protocol canonicalProtocol) bool {
	return protocol != "" && protocol != canonicalProtocolGoogleGemini
}

func geminiSplitFunctionCallsBySignature(calls []canonicalToolCall, preserveUnsigned bool) ([]canonicalToolCall, []any) {
	structured := make([]canonicalToolCall, 0, len(calls))
	degraded := make([]any, 0)
	for _, call := range calls {
		if preserveUnsigned || geminiToolCallThoughtSignature(call.Metadata) != "" {
			structured = append(structured, call)
			continue
		}
		degraded = append(degraded, map[string]any{"text": geminiToolCallText(call)})
	}
	return structured, degraded
}

func geminiFunctionCallParts(calls []canonicalToolCall) []any {
	parts := make([]any, 0, len(calls))
	for _, call := range calls {
		functionCall := map[string]any{
			"name": firstNonEmptyGatewayString(call.Name, "tool"),
			"args": unmarshalJSONObjectOrEmpty(call.Arguments),
		}
		if callID := strings.TrimSpace(call.ID); callID != "" {
			functionCall["id"] = callID
		}
		part := map[string]any{"functionCall": functionCall}
		addGeminiThoughtSignature(part, call.Metadata)
		parts = append(parts, part)
	}
	return parts
}

func geminiFunctionResponseParts(outputs []canonicalMessage, pending map[string]canonicalToolCall) []any {
	parts := make([]any, 0, len(outputs))
	for _, output := range outputs {
		callID := strings.TrimSpace(output.ToolCallID)
		call, paired := pending[callID]
		if callID != "" && paired {
			functionResponse := map[string]any{
				"id":       callID,
				"name":     firstNonEmptyGatewayString(output.Name, call.Name, callID, "tool"),
				"response": map[string]any{"content": geminiCanonicalOutputText(output.Output)},
			}
			parts = append(parts, map[string]any{"functionResponse": functionResponse})
			continue
		}
		parts = append(parts, map[string]any{"text": providerToolResultText(callID, output.Output)})
	}
	if len(parts) == 0 {
		return []any{map[string]any{"text": ""}}
	}
	return parts
}

func geminiPendingToolCalls(calls []canonicalToolCall) map[string]canonicalToolCall {
	out := make(map[string]canonicalToolCall, len(calls))
	for _, call := range calls {
		callID := strings.TrimSpace(call.ID)
		if callID != "" {
			out[callID] = call
		}
	}
	return out
}

func addGeminiThoughtSignature(part map[string]any, metadata map[string]any) {
	signature := geminiToolCallThoughtSignature(metadata)
	if signature != "" {
		part["thoughtSignature"] = signature
	}
}

func geminiToolCallThoughtSignature(metadata map[string]any) string {
	return firstNonEmptyGatewayString(
		rawStringFromAny(metadata["thoughtSignature"]),
		rawStringFromAny(metadata["thought_signature"]),
	)
}

func geminiToolCallText(call canonicalToolCall) string {
	callID := strings.TrimSpace(call.ID)
	prefix := "Tool call"
	if callID != "" {
		prefix += " " + callID
	}
	name := strings.TrimSpace(call.Name)
	if name != "" {
		prefix += " (" + name + ")"
	}
	args := strings.TrimSpace(call.Arguments)
	if args == "" {
		args = "{}"
	}
	return prefix + ":\n" + args
}

func geminiCanonicalSystemInstruction(request canonicalRequest) []any {
	parts := []any{}
	if strings.TrimSpace(request.Instructions) != "" {
		parts = append(parts, map[string]any{"text": strings.TrimSpace(request.Instructions)})
	}
	for _, message := range request.Messages {
		role := strings.TrimSpace(message.Role)
		if role != "system" && role != "developer" {
			continue
		}
		text := geminiCanonicalContentText(message.Content, message.RawContent)
		if strings.TrimSpace(text) != "" {
			parts = append(parts, map[string]any{"text": text})
		}
	}
	return parts
}

func geminiCanonicalContentParts(parts []canonicalContentPart, raw any) []any {
	if len(parts) == 0 {
		if text := geminiCanonicalOutputText(raw); text != "" {
			return []any{map[string]any{"text": text}}
		}
		return nil
	}
	out := []any{}
	for _, part := range parts {
		switch part.Type {
		case "input_image":
			if imagePart := geminiImagePartFromCanonical(part); imagePart != nil {
				out = append(out, imagePart)
			}
		case "input_file":
			if filePart := geminiMediaPart(part.FileData, part.MimeType, "fileData"); filePart != nil {
				out = append(out, filePart)
			}
		default:
			if strings.TrimSpace(part.Text) != "" {
				out = append(out, map[string]any{"text": part.Text})
			}
		}
	}
	return out
}

func geminiImagePartFromCanonical(part canonicalContentPart) map[string]any {
	imageURL := strings.TrimSpace(part.ImageURL)
	if imageURL == "" && part.Raw != nil {
		imageURL = normalizeImageURLString(part.Raw)
	}
	return geminiMediaPart(imageURL, part.MimeType, "fileData")
}

func geminiMediaPart(value string, mimeType string, uriKey string) map[string]any {
	if inline := geminiInlineDataPart(value, mimeType); inline != nil {
		return inline
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "data:") {
		return nil
	}
	media := map[string]any{uriKey: value}
	if mimeType = strings.TrimSpace(mimeType); mimeType != "" {
		media["mimeType"] = mimeType
	}
	return map[string]any{"fileData": media}
}

func geminiInlineDataPart(dataURL string, fallbackMimeType string) map[string]any {
	if !strings.HasPrefix(dataURL, "data:") {
		return nil
	}
	comma := strings.Index(dataURL, ",")
	semi := strings.Index(dataURL, ";")
	if comma <= 0 || semi < 5 || semi > comma {
		return nil
	}
	mimeType := strings.TrimSpace(dataURL[5:semi])
	if mimeType == "" {
		mimeType = nonEmptyString(strings.TrimSpace(fallbackMimeType), "application/octet-stream")
	}
	return map[string]any{
		"inlineData": map[string]any{
			"mimeType": mimeType,
			"data":     dataURL[comma+1:],
		},
	}
}

func geminiCanonicalContentText(parts []canonicalContentPart, raw any) string {
	if len(parts) == 0 {
		return geminiCanonicalOutputText(raw)
	}
	var builder strings.Builder
	for _, part := range parts {
		if strings.TrimSpace(part.Text) == "" {
			continue
		}
		if builder.Len() > 0 {
			builder.WriteString("\n")
		}
		builder.WriteString(part.Text)
	}
	return builder.String()
}

func geminiCanonicalOutputText(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case nil:
		return ""
	default:
		data, _ := json.Marshal(value)
		return string(data)
	}
}

func geminiMessageRole(role string) string {
	switch role {
	case "assistant":
		return "model"
	default:
		return "user"
	}
}

func geminiCanonicalGenerationConfig(request canonicalRequest) map[string]any {
	config := map[string]any{}
	if raw, ok := request.Params["gemini_generation_config"].(map[string]any); ok {
		for key, value := range raw {
			config[key] = value
		}
	}
	if value, ok := request.Params["temperature"]; ok {
		config["temperature"] = value
	}
	if value, ok := request.Params["top_p"]; ok {
		config["topP"] = value
	}
	if value, ok := request.Params["top_k"]; ok {
		config["topK"] = value
	}
	if value, ok := request.Params["max_tokens"]; ok {
		config["maxOutputTokens"] = value
	}
	if value, ok := request.Params["max_completion_tokens"]; ok {
		config["maxOutputTokens"] = value
	}
	if value, ok := request.Params["max_output_tokens"]; ok {
		config["maxOutputTokens"] = value
	}
	if stop, ok := request.Params["stop"]; ok {
		config["stopSequences"] = stop
	}
	if stop, ok := request.Params["stop_sequences"]; ok {
		config["stopSequences"] = stop
	}
	if value, ok := request.Params["seed"]; ok {
		config["seed"] = value
	}
	if value, ok := request.Params["presence_penalty"]; ok {
		config["presencePenalty"] = value
	}
	if value, ok := request.Params["frequency_penalty"]; ok {
		config["frequencyPenalty"] = value
	}
	if value, ok := request.Params["n"]; ok {
		config["candidateCount"] = value
	}
	if value, ok := request.Params["modalities"]; ok {
		config["responseModalities"] = value
	}
	if thinking, ok := request.Params["thinking"].(map[string]any); ok {
		thinkingConfig := map[string]any{}
		switch strings.ToLower(strings.TrimSpace(anyString(thinking["type"]))) {
		case "enabled":
			thinkingConfig["includeThoughts"] = true
		case "disabled":
			thinkingConfig["includeThoughts"] = false
		}
		if budget, ok := thinking["budget_tokens"]; ok {
			thinkingConfig["thinkingBudget"] = budget
		} else if budget, ok := thinking["thinking_budget"]; ok {
			thinkingConfig["thinkingBudget"] = budget
		}
		if normalized := normalizeGeminiThinkingConfig(thinkingConfig); len(normalized) > 0 {
			config["thinkingConfig"] = normalized
		}
	}
	if _, hasThinking := config["thinkingConfig"]; !hasThinking {
		if thinkingConfig := geminiThinkingConfigFromCrossProtocolParams(request.Params); len(thinkingConfig) > 0 {
			config["thinkingConfig"] = thinkingConfig
		}
	}
	if responseFormat, ok := request.Params["response_format"].(map[string]any); ok {
		switch stringFromMapAny(responseFormat, "type") {
		case "json_object":
			config["responseMimeType"] = "application/json"
		case "json_schema":
			config["responseMimeType"] = "application/json"
			if schema, ok := responseFormat["json_schema"].(map[string]any); ok && schema["schema"] != nil {
				config["responseSchema"] = schema["schema"]
			}
		}
	}
	if text, ok := request.TextFormat.(map[string]any); ok {
		if textType := strings.TrimSpace(anyString(text["type"])); textType == "json_object" {
			config["responseMimeType"] = "application/json"
		} else if textType == "json_schema" {
			config["responseMimeType"] = "application/json"
			if schema, ok := text["schema"]; ok {
				config["responseSchema"] = schema
			} else if schema, ok := text["json_schema"].(map[string]any); ok && schema["schema"] != nil {
				config["responseSchema"] = schema["schema"]
			}
		}
	}
	if value, ok := request.Params["candidate_count"]; ok {
		config["candidateCount"] = value
	}
	if value, ok := request.Params["response_modalities"]; ok {
		config["responseModalities"] = value
	}
	if value, ok := request.Params["thinking_config"]; ok {
		if normalized := normalizeGeminiThinkingConfig(value); len(normalized) > 0 {
			config["thinkingConfig"] = normalized
		} else {
			config["thinkingConfig"] = value
		}
	}
	if value, ok := request.Params["image_config"]; ok {
		config["imageConfig"] = value
	}
	if value, ok := request.Params["response_mime_type"]; ok {
		config["responseMimeType"] = value
	}
	if value, ok := request.Params["response_schema"]; ok {
		config["responseSchema"] = value
	}
	return config
}

func geminiCanonicalTools(tools []canonicalTool) []any {
	functions := []any{}
	for _, tool := range tools {
		if tool.Type != "function" {
			continue
		}
		decl := map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
		}
		if tool.Parameters != nil {
			decl["parameters"] = geminiSanitizeSchema(tool.Parameters)
		}
		functions = append(functions, decl)
	}
	out := []any{}
	if len(functions) > 0 {
		out = append(out, map[string]any{"functionDeclarations": functions})
	}
	if canonicalToolsHaveWebSearch(tools) {
		out = append(out, map[string]any{"googleSearch": map[string]any{}})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func geminiCanonicalToolsHaveFunctions(tools []canonicalTool) bool {
	for _, tool := range tools {
		if tool.Type == "function" {
			return true
		}
	}
	return false
}

// dropWebSearchWhenGeminiCannotMix keeps function calling when a model cannot
// combine googleSearch with functionDeclarations (everything before Gemini 3).
func dropWebSearchWhenGeminiCannotMix(tools []canonicalTool, upstreamModel string) []canonicalTool {
	if !canonicalToolsHaveWebSearch(tools) || !geminiCanonicalToolsHaveFunctions(tools) {
		return tools
	}
	if strings.Contains(strings.ToLower(upstreamModel), "gemini-3") {
		return tools
	}
	slog.Info("native web_search dropped: Gemini model cannot combine googleSearch with function declarations", "upstream_model", upstreamModel)
	out := make([]canonicalTool, 0, len(tools))
	for _, tool := range tools {
		if !canonicalToolIsWebSearch(tool) {
			out = append(out, tool)
		}
	}
	return out
}

func geminiSanitizeSchema(raw any) any {
	return geminiSanitizeSchemaValue(raw, "")
}

func geminiSanitizeSchemaValue(raw any, parentKey string) any {
	switch value := raw.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range value {
			if !geminiSchemaKeyAllowed(key) {
				continue
			}
			switch key {
			case "properties":
				props, _ := item.(map[string]any)
				cleanProps := map[string]any{}
				for propName, propSchema := range props {
					cleanProps[propName] = geminiSanitizeSchemaValue(propSchema, propName)
				}
				out[key] = cleanProps
			case "items":
				out[key] = geminiSanitizeSchemaValue(item, key)
			case "type":
				if schemaType := geminiSchemaType(item); schemaType != "" {
					out[key] = schemaType
				}
			default:
				out[key] = geminiSanitizeSchemaValue(item, key)
			}
		}
		return out
	case []any:
		items := make([]any, 0, len(value))
		for _, item := range value {
			items = append(items, geminiSanitizeSchemaValue(item, parentKey))
		}
		return items
	default:
		return raw
	}
}

func geminiSchemaKeyAllowed(key string) bool {
	switch key {
	case "type",
		"format",
		"title",
		"description",
		"nullable",
		"enum",
		"properties",
		"required",
		"items",
		"minimum",
		"maximum",
		"minLength",
		"maxLength",
		"minItems",
		"maxItems",
		"propertyOrdering":
		return true
	default:
		return false
	}
}

func geminiSchemaType(raw any) string {
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	case []any:
		for _, item := range value {
			text := strings.TrimSpace(anyString(item))
			if text != "" && text != "null" {
				return text
			}
		}
	}
	return ""
}

func parseGoogleGeminiResponseBody(body []byte) (map[string]any, error) {
	root := map[string]any{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	return root, nil
}

func canonicalResponseFromGoogleGemini(gemini map[string]any) canonicalResponse {
	text, toolCalls := googleGeminiOutput(gemini)
	response := canonicalResponse{
		ID:           "resp_" + uuid.NewString(),
		Model:        firstNonEmptyGatewayString(stringFromMapAny(gemini, "modelVersion"), stringFromMapAny(gemini, "model")),
		CreatedAt:    time.Now().Unix(),
		FinishReason: googleGeminiFinishReason(gemini),
		Usage:        googleGeminiUsage(gemini),
	}
	searchItem, citations := webSearchItemsFromGemini(gemini, text)
	if searchItem != nil {
		response.Output = append(response.Output, *searchItem)
	}
	if text != "" || len(toolCalls) == 0 {
		response.Output = append(response.Output, canonicalOutputItem{
			ID:        "msg_" + uuid.NewString(),
			Type:      "message",
			Status:    "completed",
			Role:      "assistant",
			Text:      text,
			Thinking:  googleGeminiThinking(gemini),
			Content:   []canonicalContentPart{{Type: "output_text", Text: text}},
			Citations: citations,
		})
	}
	for _, toolCall := range toolCalls {
		fn, _ := toolCall["function"].(map[string]any)
		response.Output = append(response.Output, canonicalOutputItem{
			ID:        stringFromMapAny(toolCall, "id"),
			Type:      "function_call",
			Status:    "completed",
			CallID:    stringFromMapAny(toolCall, "id"),
			Name:      stringFromMapAny(fn, "name"),
			Arguments: anyString(fn["arguments"]),
			Metadata:  toolCallMetadataFromGatewayMap(toolCall),
		})
	}
	response.Output = append(response.Output, canonicalImageOutputFromGoogleGemini(gemini)...)
	return response
}

func googleGeminiImages(gemini map[string]any) []map[string]any {
	candidates, _ := gemini["candidates"].([]any)
	images := make([]map[string]any, 0)
	for _, rawCandidate := range candidates {
		candidate, _ := rawCandidate.(map[string]any)
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			inlineData, _ := part["inlineData"].(map[string]any)
			if len(inlineData) == 0 {
				inlineData, _ = part["inline_data"].(map[string]any)
			}
			if len(inlineData) > 0 {
				images = append(images, inlineData)
			}
		}
	}
	return images
}

func googleGeminiOutput(gemini map[string]any) (string, []map[string]any) {
	candidates, _ := gemini["candidates"].([]any)
	if len(candidates) == 0 {
		return "", nil
	}
	candidate, _ := candidates[0].(map[string]any)
	content, _ := candidate["content"].(map[string]any)
	parts, _ := content["parts"].([]any)
	var text strings.Builder
	toolCalls := []map[string]any{}
	for _, item := range parts {
		part, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if boolFromMap(part, "thought") {
			continue
		}
		if value := stringFromMapAny(part, "text"); value != "" {
			text.WriteString(value)
		}
		if call, ok := part["functionCall"].(map[string]any); ok {
			name := stringFromMapAny(call, "name")
			args := call["args"]
			if args == nil {
				args = map[string]any{}
			}
			argsJSON, _ := json.Marshal(args)
			toolCall := map[string]any{
				"id":   firstNonEmptyGatewayString(stringFromMapAny(call, "id"), "call_"+uuid.NewString()),
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": string(argsJSON),
				},
			}
			if metadata := toolCallMetadataFromGatewayMap(part); len(metadata) > 0 {
				toolCall["thought_signature"] = metadata["thought_signature"]
				toolCall["thoughtSignature"] = metadata["thoughtSignature"]
			}
			toolCalls = append(toolCalls, toolCall)
		}
	}
	return text.String(), toolCalls
}

func googleGeminiThinking(gemini map[string]any) []canonicalThinkingBlock {
	candidates, _ := gemini["candidates"].([]any)
	if len(candidates) == 0 {
		return nil
	}
	candidate, _ := candidates[0].(map[string]any)
	content, _ := candidate["content"].(map[string]any)
	parts, _ := content["parts"].([]any)
	thinking := make([]canonicalThinkingBlock, 0)
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if !boolFromMap(part, "thought") {
			continue
		}
		text := anyString(part["text"])
		if text == "" {
			continue
		}
		thinking = append(thinking, canonicalThinkingBlock{
			Type:      "thinking",
			Thinking:  text,
			Signature: firstNonEmptyGatewayString(anyString(part["thoughtSignature"]), anyString(part["thought_signature"])),
			Raw:       clonePayload(part),
		})
	}
	return thinking
}

func googleGeminiUsage(gemini map[string]any) gatewayUsage {
	usage, _ := gemini["usageMetadata"].(map[string]any)
	return gatewayUsage{
		PromptTokens:       intFromAnyGateway(usage["promptTokenCount"]),
		CompletionTokens:   intFromAnyGateway(usage["candidatesTokenCount"]),
		TotalTokens:        intFromAnyGateway(usage["totalTokenCount"]),
		CachedPromptTokens: intFromAnyGateway(usage["cachedContentTokenCount"]),
		ReasoningTokens:    intFromAnyGateway(usage["thoughtsTokenCount"]),
	}.normalized()
}

func googleGeminiFinishReason(gemini map[string]any) string {
	raw := googleGeminiRawFinishReason(gemini)
	if raw == "" {
		return "stop"
	}
	switch strings.ToUpper(raw) {
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "BLOCKLIST", "PROHIBITED_CONTENT":
		return "content_filter"
	case "TOOL_CODE", "MALFORMED_FUNCTION_CALL":
		return "tool_calls"
	default:
		return "stop"
	}
}

func googleGeminiRawFinishReason(gemini map[string]any) string {
	candidates, _ := gemini["candidates"].([]any)
	if len(candidates) == 0 {
		return ""
	}
	candidate, _ := candidates[0].(map[string]any)
	return stringFromMapAny(candidate, "finishReason")
}

func firstNonEmptyGatewayString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func intFromAnyGateway(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}
