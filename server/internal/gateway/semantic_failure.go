package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
)

type upstreamSemanticFailure struct {
	Status  int
	Code    string
	Message string
	Body    []byte
	Cause   error
}

func (e *upstreamSemanticFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *upstreamSemanticFailure) Error() string {
	if e == nil {
		return "upstream response declared a failure"
	}
	detail := nonEmptyString(e.Message, e.Code, "unknown error")
	if e.Code != "" && e.Message != "" {
		detail = fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("upstream response failed: %s", detail)
}

func semanticFailureFromJSON(body []byte) (*upstreamSemanticFailure, bool) {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, false
	}
	return semanticFailureFromObject(root, body)
}

func semanticFailureFromObject(root map[string]any, body []byte) (*upstreamSemanticFailure, bool) {
	if root == nil {
		return nil, false
	}

	eventType := strings.ToLower(strings.TrimSpace(anyString(root["type"])))
	status := strings.ToLower(strings.TrimSpace(anyString(root["status"])))
	response, _ := root["response"].(map[string]any)
	responseStatus := strings.ToLower(strings.TrimSpace(anyString(response["status"])))
	topLevelError, hasTopLevelError := root["error"]
	failed := (hasTopLevelError && topLevelError != nil) || eventType == "response.failed" || eventType == "response.error" || eventType == "error" ||
		status == "failed" || status == "error" || responseStatus == "failed" || responseStatus == "error"
	if !failed {
		return nil, false
	}

	errorValue := root["error"]
	if errorValue == nil && response != nil {
		errorValue = response["error"]
	}
	code, message := semanticFailureDetails(errorValue)
	code = nonEmptyString(code, eventType, status, responseStatus, "upstream_response_failed")
	message = nonEmptyString(message, "upstream response declared a failure")
	return &upstreamSemanticFailure{Code: code, Message: message, Body: append([]byte(nil), body...)}, true
}

func semanticFailureDetails(value any) (string, string) {
	switch typed := value.(type) {
	case map[string]any:
		return strings.TrimSpace(anyString(typed["code"])), strings.TrimSpace(anyString(typed["message"]))
	case string:
		var nested map[string]any
		if json.Unmarshal([]byte(typed), &nested) == nil {
			return semanticFailureDetails(nested)
		}
		return "", strings.TrimSpace(typed)
	default:
		return "", ""
	}
}

func semanticFailureResponseBody(failure *upstreamSemanticFailure) []byte {
	if failure == nil {
		return nil
	}
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":    failure.Code,
			"message": failure.Message,
		},
	})
	return body
}

func semanticFailureClassificationBody(failure *upstreamSemanticFailure) []byte {
	if failure == nil {
		return nil
	}
	errorPayload := map[string]any{
		"code":    failure.Code,
		"message": failure.Message,
	}
	extracted, root := semanticFailureErrorPayload(failure.Body)
	if extracted != nil {
		for _, key := range []string{
			"type",
			"scope",
			"reason",
			"headers",
			"retry_after_seconds",
			"resets_in_seconds",
			"reset_at",
			"resets_at",
		} {
			if value, ok := extracted[key]; ok && value != nil {
				errorPayload[key] = value
			}
		}
	}
	if _, ok := errorPayload["headers"]; !ok && root != nil {
		if headers, ok := root["headers"]; ok && headers != nil {
			errorPayload["headers"] = headers
		}
	}
	body, _ := json.Marshal(map[string]any{
		"error": errorPayload,
	})
	return body
}

func semanticFailureErrorPayload(body []byte) (map[string]any, map[string]any) {
	if len(body) == 0 {
		return nil, nil
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil || root == nil {
		return nil, nil
	}
	errorValue := root["error"]
	if errorValue == nil {
		if response, ok := root["response"].(map[string]any); ok {
			errorValue = response["error"]
		}
	}
	return unwrapSemanticErrorMap(errorValue), root
}

func unwrapSemanticErrorMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case string:
		var nested map[string]any
		if json.Unmarshal([]byte(typed), &nested) == nil {
			return unwrapSemanticErrorMap(nested)
		}
		return nil
	default:
		return nil
	}
}
