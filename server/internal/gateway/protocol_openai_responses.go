package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	routeengine "xlyra/server/internal/router"
)

const (
	gatewayEndpointResponses              = "/v1/responses"
	deepSeekSyntheticReasoningPlaceholder = "reasoning unavailable"
)

type openAIResponsesProtocolAdapter struct {
	includeUsage       bool
	downstreamProtocol canonicalProtocol
	officialBaseURL    string
	baseURL            string
	basePath           string
	path               string
}

type responsesUsage struct {
	PromptTokens         int                         `json:"prompt_tokens"`
	CompletionTokens     int                         `json:"completion_tokens"`
	TotalTokens          int                         `json:"total_tokens"`
	InputTokens          int                         `json:"input_tokens"`
	OutputTokens         int                         `json:"output_tokens"`
	InputTokensDetails   *responsesInputTokenDetail  `json:"input_tokens_details"`
	OutputTokensDetails  *responsesOutputTokenDetail `json:"output_tokens_details"`
	CompletionTokenStats responsesOutputTokenDetail  `json:"completion_tokens_details"`
}

type responsesInputTokenDetail struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	ImageTokens      int `json:"image_tokens"`
	AudioTokens      int `json:"audio_tokens"`
}

type responsesOutputTokenDetail struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

type responsesOutputContent struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Annotations []any  `json:"annotations,omitempty"`
}

type responsesOutputItem struct {
	Type              string                   `json:"type"`
	ID                string                   `json:"id"`
	Role              string                   `json:"role"`
	Status            string                   `json:"status"`
	Content           []responsesOutputContent `json:"content"`
	CallID            string                   `json:"call_id"`
	Name              string                   `json:"name"`
	Arguments         string                   `json:"arguments"`
	Output            any                      `json:"output,omitempty"`
	Result            string                   `json:"result"`
	RevisedPrompt     string                   `json:"revised_prompt"`
	Background        string                   `json:"background"`
	OutputFormat      string                   `json:"output_format"`
	Quality           string                   `json:"quality"`
	Size              string                   `json:"size"`
	ReasoningContent  string                   `json:"reasoning_content,omitempty"`
	Thinking          string                   `json:"thinking,omitempty"`
	ThinkingSignature string                   `json:"thinking_signature,omitempty"`
	Summary           []responsesOutputContent `json:"summary,omitempty"`
	EncryptedContent  string                   `json:"encrypted_content,omitempty"`
	Action            map[string]any           `json:"action,omitempty"`
}

type responsesResponse struct {
	ID        string                `json:"id"`
	CreatedAt int64                 `json:"created_at"`
	Model     string                `json:"model"`
	Output    []responsesOutputItem `json:"output"`
	Usage     *responsesUsage       `json:"usage"`
	Error     any                   `json:"error,omitempty"`
}

type responsesStreamEvent struct {
	Type             string                  `json:"type"`
	Delta            string                  `json:"delta,omitempty"`
	Text             string                  `json:"text,omitempty"`
	EncryptedContent string                  `json:"encrypted_content,omitempty"`
	Arguments        flexibleJSONString      `json:"arguments,omitempty"`
	Item             *responsesOutputItem    `json:"item,omitempty"`
	Part             *responsesOutputContent `json:"part,omitempty"`
	ItemID           string                  `json:"item_id,omitempty"`
	Response         *responsesResponse      `json:"response,omitempty"`
	Error            *responsesAPIError      `json:"error,omitempty"`
	Annotation       any                     `json:"annotation,omitempty"`
}

type flexibleJSONString string

func (s *flexibleJSONString) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*s = flexibleJSONString(text)
		return nil
	}
	*s = flexibleJSONString(string(data))
	return nil
}

func newOpenAIResponsesProtocolAdapter(request gatewayRequest) gatewayProtocolAdapter {
	return openAIResponsesProtocolAdapter{
		includeUsage:       chatStreamUsageEnabled(request.Payload),
		downstreamProtocol: downstreamCanonicalProtocol(request.DownstreamPath),
	}
}

func newOpenAIResponsesProtocolAdapterForCandidate(request gatewayRequest, candidate routeengine.Candidate) gatewayProtocolAdapter {
	a := newOpenAIResponsesProtocolAdapter(request).(openAIResponsesProtocolAdapter)
	spec := effectiveProtocolSpec(canonicalProtocolOpenAIResponses, candidate)
	a.officialBaseURL = spec.OfficialBaseURL
	a.basePath = spec.BasePath
	a.path = spec.Path
	if alt, ok := alternateProtocolForCandidate(canonicalProtocolOpenAIResponses, candidate); ok && canonicalProtocol(normalizeSpecKey(alt.Protocol)) == canonicalProtocolOpenAIResponses {
		a.baseURL = strings.TrimSpace(alt.BaseURL)
		if strings.TrimSpace(alt.BasePath) != "" {
			a.basePath = alt.BasePath
		}
		if strings.TrimSpace(alt.Path) != "" {
			a.path = alt.Path
		}
	}
	return a
}

func (a openAIResponsesProtocolAdapter) ProtocolName() string {
	switch a.downstreamProtocol {
	case canonicalProtocolOpenAIResponses:
		return "openai_responses"
	case canonicalProtocolAnthropicMessages:
		return "openai_responses_to_messages"
	case canonicalProtocolGoogleGemini:
		return "openai_responses_to_gemini"
	}
	return "openai_responses"
}

func (openAIResponsesProtocolAdapter) CredentialEndpointTypes() []string {
	return textCredentialEndpointTypes()
}

func (a openAIResponsesProtocolAdapter) UpstreamPath(baseURL string) string {
	if a.baseURL != "" {
		baseURL = a.baseURL
	}
	return upstreamPathFromSpec(baseURL, resolvedProtocolSpec{
		OfficialBaseURL: a.officialBaseURL,
		BasePath:        a.basePath,
		Path:            a.path,
	}, gatewayEndpointResponses)
}

func (a openAIResponsesProtocolAdapter) BuildUpstreamPayload(request gatewayRequest, candidate routeengine.Candidate) (map[string]any, error) {
	var (
		payload map[string]any
		err     error
	)
	if a.downstreamProtocol == canonicalProtocolOpenAIResponses || request.DownstreamPath == gatewayEndpointResponses {
		payload = clonePayload(request.Payload)
		payload["model"] = candidate.Model.UpstreamName
		payload = applyRequestPolicyForCandidate(payload, canonicalProtocolOpenAIResponses, candidate)
	} else if request.Canonical != nil {
		if err := validateGoogleGeminiConversion(*request.Canonical, canonicalProtocolOpenAIResponses); err != nil {
			return nil, err
		}
		payload, err = encodeCanonicalRequestToOpenAIResponses(*request.Canonical, candidate)
		if err != nil {
			return nil, err
		}
		payload = applyRequestPolicyForCandidate(payload, canonicalProtocolOpenAIResponses, candidate)
	} else {
		payload, err = convertRequestBetweenProtocols(canonicalProtocolOpenAIChat, canonicalProtocolOpenAIResponses, request.Payload, stringFromPayloadModel(request.Payload), candidate)
		if err != nil {
			return nil, err
		}
	}
	if isDeepSeekResponsesModel(candidate, payload) {
		normalizeDeepSeekResponsesInput(payload, candidate)
	}
	return payload, nil
}

func isDeepSeekResponsesModel(candidate routeengine.Candidate, payload map[string]any) bool {
	if normalizeSpecKey(candidate.Site.SiteType) == "deepseek" {
		return true
	}
	model := strings.TrimSpace(candidate.Model.UpstreamName)
	if model == "" && payload != nil {
		model = stringFromPayloadModel(payload)
	}
	if matchedModelProvider(model) == "deepseek" {
		return true
	}
	lower := strings.ToLower(model)
	return strings.HasPrefix(lower, "deepseek-") || strings.Contains(lower, "/deepseek-")
}

func normalizeDeepSeekResponsesInput(payload map[string]any, candidate routeengine.Candidate) {
	input, ok := payload["input"].([]any)
	if !ok {
		return
	}

	normalized := make([]any, len(input))
	for index, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok {
			normalized[index] = rawItem
			continue
		}
		cloned := clonePayload(item)
		itemType := strings.TrimSpace(anyString(cloned["type"]))
		if strings.EqualFold(itemType, "message") || (itemType == "" && strings.TrimSpace(anyString(cloned["role"])) != "") {
			id := strings.TrimSpace(anyString(cloned["id"]))
			if id != "" && !strings.HasPrefix(id, "msg_") {
				delete(cloned, "id")
			}
		}
		normalized[index] = cloned
	}

	if !deepSeekResponsesThinkingEnabled(payload, candidate) {
		payload["input"] = normalized
		return
	}

	repaired := make([]any, 0, len(normalized))
	turnStart := 0
	for index := 0; index <= len(normalized); index++ {
		if index < len(normalized) && !isDeepSeekResponsesTurnBoundary(normalized[index]) {
			continue
		}
		if turnStart < index {
			repaired = append(repaired, repairDeepSeekResponsesAssistantTurn(normalized[turnStart:index])...)
		}
		if index < len(normalized) {
			repaired = append(repaired, normalized[index])
		}
		turnStart = index + 1
	}
	payload["input"] = repaired
}

func deepSeekResponsesThinkingEnabled(payload map[string]any, candidate routeengine.Candidate) bool {
	if payload != nil {
		if reasoning, ok := payload["reasoning"].(map[string]any); ok {
			effort := strings.TrimSpace(anyString(reasoning["effort"]))
			if strings.EqualFold(effort, "none") {
				return false
			}
			if effort != "" {
				return true
			}
		}
		if effort := strings.TrimSpace(anyString(payload["reasoning_effort"])); effort != "" {
			return !strings.EqualFold(effort, "none")
		}
		if rawThinking, ok := payload["thinking"]; ok && rawThinking != nil {
			switch thinking := rawThinking.(type) {
			case bool:
				return thinking
			case map[string]any:
				kind := strings.TrimSpace(anyString(thinking["type"]))
				return !strings.EqualFold(kind, "disabled")
			}
		}
	}
	model := strings.TrimSpace(candidate.Model.UpstreamName)
	if model == "" && payload != nil {
		model = stringFromPayloadModel(payload)
	}
	lower := strings.ToLower(model)
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		lower = lower[idx+1:]
	}
	return lower != "deepseek-chat"
}

func isDeepSeekResponsesTurnBoundary(rawItem any) bool {
	item, ok := rawItem.(map[string]any)
	if !ok {
		return true
	}
	itemType := strings.ToLower(strings.TrimSpace(anyString(item["type"])))
	switch itemType {
	case "function_call_output", "custom_tool_call_output", "computer_call_output",
		"local_shell_call_output", "shell_call_output", "apply_patch_call_output",
		"tool_search_output", "mcp_approval_response", "compaction", "compaction_trigger", "item_reference":
		return true
	case "message", "":
		role := strings.ToLower(strings.TrimSpace(anyString(item["role"])))
		return role != "assistant"
	default:
		return false
	}
}

func repairDeepSeekResponsesAssistantTurn(segment []any) []any {
	var (
		reasoningItems []map[string]any
		otherItems     []any
		callIDs        []string
	)
	for _, rawItem := range segment {
		item, ok := rawItem.(map[string]any)
		if !ok {
			otherItems = append(otherItems, rawItem)
			continue
		}
		itemType := strings.ToLower(strings.TrimSpace(anyString(item["type"])))
		if itemType == "reasoning" {
			reasoningItems = append(reasoningItems, item)
			continue
		}
		if itemType == "function_call" || itemType == "custom_tool_call" {
			if callID := firstNonEmptyGatewayString(anyString(item["call_id"]), anyString(item["id"])); callID != "" {
				callIDs = append(callIDs, callID)
			}
		}
		otherItems = append(otherItems, item)
	}

	out := make([]any, 0, len(segment)+1)
	if len(reasoningItems) > 0 {
		for _, item := range reasoningItems {
			ensureDeepSeekReasoningItemText(item, callIDs)
			out = append(out, item)
		}
	} else if len(otherItems) > 0 {
		text := resolveDeepSeekMissingReasoningText(callIDs, otherItems)
		out = append(out, map[string]any{
			"type":    "reasoning",
			"summary": []any{},
			"content": []any{map[string]any{"type": "reasoning_text", "text": text}},
		})
	}
	out = append(out, otherItems...)
	return out
}

func ensureDeepSeekReasoningItemText(item map[string]any, callIDs []string) {
	if responsesItemHasNonEmptyReasoningText(item) {
		return
	}
	text := firstNonEmptyGatewayString(
		responsesReasoningPartsText(item["content"]),
		responsesReasoningPartsText(item["summary"]),
		anyString(item["reasoning_content"]),
		anyString(item["thinking"]),
		anyString(item["reasoning"]),
	)
	if text == "" {
		if cached, ok := lookupProviderThinkingText(callIDs); ok {
			text = cached
		}
	}
	if strings.TrimSpace(text) == "" {
		text = deepSeekSyntheticReasoningPlaceholder
	}
	item["content"] = []any{map[string]any{"type": "reasoning_text", "text": text}}
}

func resolveDeepSeekMissingReasoningText(callIDs []string, otherItems []any) string {
	if cached, ok := lookupProviderThinkingText(callIDs); ok && strings.TrimSpace(cached) != "" {
		return cached
	}
	for _, rawItem := range otherItems {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		if text := firstNonEmptyGatewayString(
			anyString(item["reasoning_content"]),
			anyString(item["thinking"]),
			anyString(item["reasoning"]),
		); text != "" {
			return text
		}
	}
	return deepSeekSyntheticReasoningPlaceholder
}

func responsesItemHasNonEmptyReasoningText(item map[string]any) bool {
	if item == nil {
		return false
	}
	switch parts := item["content"].(type) {
	case []any:
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			if strings.TrimSpace(anyString(part["type"])) == "reasoning_text" && strings.TrimSpace(rawStringFromAny(part["text"])) != "" {
				return true
			}
		}
	case []map[string]any:
		for _, part := range parts {
			if strings.TrimSpace(anyString(part["type"])) == "reasoning_text" && strings.TrimSpace(rawStringFromAny(part["text"])) != "" {
				return true
			}
		}
	}
	return false
}

func responsesReasoningPartsText(raw any) string {
	if text := responsesReasoningText(raw); text != "" {
		return text
	}
	parts, ok := raw.([]map[string]any)
	if !ok {
		return ""
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		switch strings.TrimSpace(anyString(part["type"])) {
		case "reasoning_text", "summary_text", "text":
			if text := strings.TrimSpace(anyString(part["text"])); text != "" {
				out = append(out, text)
			}
		}
	}
	return strings.Join(out, "\n")
}

func (a openAIResponsesProtocolAdapter) TransformBufferedResponse(statusCode int, headers http.Header, body []byte) (gatewayBufferedResponse, error) {
	contentType := strings.TrimSpace(headers.Get("Content-Type"))
	if statusCode < 200 || statusCode >= 300 {
		return gatewayBufferedResponse{
			StatusCode:  statusCode,
			ContentType: contentType,
			Body:        body,
		}, nil
	}
	normalizedBody, _, err := parseBufferedResponsesBody(body)
	if err != nil {
		return gatewayBufferedResponse{}, err
	}
	if len(normalizedBody) > 0 {
		body = normalizedBody
		contentType = "application/json"
	}
	body = normalizeResponsesBufferedUsage(body)
	rememberProviderThinkingFromResponsesBody(body)
	if a.downstreamProtocol == canonicalProtocolOpenAIResponses {
		return gatewayBufferedResponse{
			StatusCode:  statusCode,
			ContentType: stringValue(&contentType, "application/json"),
			Body:        body,
			Usage:       parseResponsesUsage(body),
		}, nil
	}

	target := a.downstreamProtocol
	if target == "" {
		target = canonicalProtocolOpenAIChat
	}
	convertedBody, usage, err := convertResponseBetweenProtocols(canonicalProtocolOpenAIResponses, target, body, responseConversionOptions{RequireUsage: true})
	if err != nil {
		return gatewayBufferedResponse{}, err
	}
	return gatewayBufferedResponse{
		StatusCode:  statusCode,
		ContentType: "application/json",
		Body:        convertedBody,
		Usage:       completionUsageFromGatewayUsage(usage),
	}, nil
}

func (a openAIResponsesProtocolAdapter) ProxyStream(ctx context.Context, w http.ResponseWriter, resp *http.Response, startedAt time.Time, candidate routeengine.Candidate) (streamCaptureState, bool, error) {
	if a.downstreamProtocol == canonicalProtocolOpenAIResponses {
		return proxyResponsesStreamPassthrough(withSSESanitizeMeta(ctx, candidate), w, resp, startedAt)
	}
	target := a.downstreamProtocol
	if target == "" {
		target = canonicalProtocolOpenAIChat
	}
	return proxyCanonicalStream(ctx, w, resp, startedAt, canonicalProtocolOpenAIResponses, target, canonicalStreamOptions{IncludeUsage: true, RequireUsage: true, Candidate: candidate})
}

func chatStreamUsageEnabled(payload map[string]any) bool {
	streamOptions, ok := payload["stream_options"].(map[string]any)
	if !ok {
		return false
	}
	includeUsage, _ := streamOptions["include_usage"].(bool)
	return includeUsage
}

func completionUsageFromResponsesUsage(usage *responsesUsage) completionUsage {
	if usage == nil {
		return completionUsage{}
	}
	result := completionUsage{
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
		ReasoningTokens:  usage.CompletionTokenStats.ReasoningTokens,
	}
	if result.PromptTokens == 0 {
		result.PromptTokens = usage.InputTokens
	}
	if result.CompletionTokens == 0 {
		result.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		result.CachedPromptTokens = usage.InputTokensDetails.CachedTokens
		result.CacheWriteTokens = usage.InputTokensDetails.CacheWriteTokens
		result.InputImageTokens = usage.InputTokensDetails.ImageTokens
	}
	if usage.OutputTokensDetails != nil {
		result.ReasoningTokens = usage.OutputTokensDetails.ReasoningTokens
	}
	if result.TotalTokens == 0 {
		result.TotalTokens = result.PromptTokens + result.CompletionTokens
	}
	return result.normalized()
}

func responseIDOrFallback(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "chatcmpl-xlyra"
	}
	return id
}

func extractMessageText(content any) string {
	switch value := content.(type) {
	case string:
		return strings.TrimSpace(value)
	case []any:
		parts := make([]string, 0, len(value))
		for _, partValue := range value {
			part, ok := partValue.(map[string]any)
			if !ok {
				continue
			}
			if strings.TrimSpace(anyString(part["type"])) == "text" {
				if text := strings.TrimSpace(anyString(part["text"])); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func normalizeToolOutput(content any) any {
	switch value := content.(type) {
	case nil:
		return ""
	case string:
		return value
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Sprintf("%v", value)
		}
		return string(encoded)
	}
}

func normalizeImageURL(value any) any {
	switch typed := value.(type) {
	case string:
		return typed
	case map[string]any:
		if url := anyString(typed["url"]); url != "" {
			return url
		}
	}
	return value
}

func anyString(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

func intFromAny(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	default:
		return 0, false
	}
}
