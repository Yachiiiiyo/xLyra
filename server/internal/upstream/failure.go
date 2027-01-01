package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type FailureClass string

const (
	FailureUnknown           FailureClass = "unknown"
	FailureLimited           FailureClass = "limited"
	FailureSubscriptionLimit FailureClass = "subscription_limit"
	FailureTransient         FailureClass = "transient"
	FailureCredentialInvalid FailureClass = "credential_invalid"
)

type Failure struct {
	Class             FailureClass
	StatusCode        int
	Code              string
	Type              string
	Message           string
	Scope             string
	Reason            string
	LimitWindow       string
	LimitReason       string
	RetryAfterSeconds int64
	HasRetryAfter     bool
	ResetAt           time.Time
	FromPlugin        bool
}

func (f Failure) Limited() bool {
	return f.Class == FailureLimited || f.Class == FailureSubscriptionLimit
}

// InsufficientBalance reports a limited failure caused by an exhausted
// prepaid balance. Unlike a rate limit it does not recover on its own, so it
// deserves a long cooldown even when the upstream wraps it in a 403 with only a
// billing_error type and no machine-readable code.
func (f Failure) InsufficientBalance() bool {
	if f.Class != FailureLimited {
		return false
	}
	if normalizeToken(f.Code) == "insufficient_balance" || normalizeToken(f.Type) == "billing_error" {
		return true
	}
	message := strings.ToLower(f.Message)
	return strings.Contains(message, "insufficient balance") ||
		strings.Contains(message, "insufficient account balance") ||
		strings.Contains(message, "余额不足")
}

func (f Failure) SubscriptionLimited() bool {
	return f.Class == FailureSubscriptionLimit
}

func (f Failure) Transient() bool {
	return f.Class == FailureTransient
}

func (f Failure) CredentialInvalid() bool {
	return f.Class == FailureCredentialInvalid
}

type HTTPError struct {
	Prefix  string
	Body    []byte
	Failure Failure
}

func NewHTTPError(prefix string, statusCode int, headers http.Header, body []byte) *HTTPError {
	copied := append([]byte(nil), body...)
	return &HTTPError{
		Prefix:  strings.TrimSpace(prefix),
		Body:    copied,
		Failure: ClassifyResponse(statusCode, headers, copied),
	}
}

func (e *HTTPError) Error() string {
	prefix := strings.TrimSpace(e.Prefix)
	if prefix == "" {
		prefix = "upstream returned"
	}
	return fmt.Sprintf("%s %d: %s", prefix, e.Failure.StatusCode, strings.TrimSpace(string(e.Body)))
}

func ClassifyResponse(statusCode int, headers http.Header, body []byte) Failure {
	return classifyResponseAt(statusCode, headers, body, time.Now())
}

func ClassifyResponseAt(statusCode int, headers http.Header, body []byte, now time.Time) Failure {
	if now.IsZero() {
		now = time.Now()
	}
	return classifyResponseAt(statusCode, headers, body, now)
}

func ClassifyError(err error) Failure {
	if err == nil {
		return Failure{Class: FailureUnknown}
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Failure
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return Failure{Class: FailureTransient, Message: err.Error()}
	}
	return ClassifyMessage(err.Error())
}

func ClassifyMessage(message string) Failure {
	statusCode := statusCodeFromMessage(message)
	body := jsonBodyFromMessage(message)
	if len(body) == 0 {
		body = []byte(message)
	}
	failure := classifyResponseAt(statusCode, nil, body, time.Now())
	if failure.Message == "" {
		failure.Message = strings.TrimSpace(message)
	}
	return failure
}

var statusCodePattern = regexp.MustCompile(`(?i)(?:returned|status(?:_code)?(?:\s+was)?|http|responded\s+with)\s*[=:]?\s*([1-5][0-9]{2})\b`)

func classifyResponseAt(statusCode int, headers http.Header, body []byte, now time.Time) Failure {
	failure := Failure{StatusCode: statusCode}
	root := decodePayload(body)
	errorPayload := nestedMap(root, "error")
	if errorPayload == nil {
		if responsePayload := nestedMap(root, "response"); responsePayload != nil {
			errorPayload = nestedMap(responsePayload, "error")
		}
	}
	if errorPayload == nil {
		errorPayload = root
	}
	failure.Code = firstString(errorPayload["code"], root["code"])
	failure.Type = firstString(errorPayload["type"], root["type"])
	failure.Message = firstString(errorPayload["message"], root["message"], root["detail"])
	failure.Scope = firstString(errorPayload["scope"], root["scope"])
	failure.Reason = firstString(errorPayload["reason"], root["reason"])
	failure.RetryAfterSeconds, failure.HasRetryAfter = retryAfterSeconds(headers, errorPayload, root, now)
	failure.ResetAt = resetAt(errorPayload, root)
	if failure.RetryAfterSeconds <= 0 && !failure.ResetAt.IsZero() && failure.ResetAt.After(now) {
		failure.RetryAfterSeconds = int64(failure.ResetAt.Sub(now).Seconds())
	}
	failure.LimitWindow, failure.LimitReason = subscriptionLimitDetails(failure, string(body))
	if failure.LimitWindow != "" {
		failure.Class = FailureSubscriptionLimit
	} else {
		failure.Class = classifyFailure(failure, string(body))
	}
	return failure
}

func classifyFailure(failure Failure, rawBody string) FailureClass {
	code := normalizeToken(failure.Code)
	typeName := normalizeToken(failure.Type)
	message := strings.ToLower(strings.TrimSpace(failure.Message))
	raw := strings.ToLower(strings.TrimSpace(rawBody))

	if limitedCode(code) || limitedCode(typeName) || limitExceededToken(failure.Reason) || containsLimitExceededToken(raw) || limitedMessage(message) || limitedMessage(raw) {
		return FailureLimited
	}
	if credentialInvalidCode(code) || credentialInvalidCode(typeName) || credentialInvalidMessage(message) || credentialInvalidMessage(raw) {
		return FailureCredentialInvalid
	}
	if failure.StatusCode == http.StatusTooManyRequests {
		return FailureLimited
	}
	if failure.StatusCode == http.StatusRequestTimeout || failure.StatusCode == http.StatusTooEarly || failure.StatusCode >= 500 || transientCode(code) || transientCode(typeName) || transientMessage(message) || transientMessage(raw) {
		return FailureTransient
	}
	return FailureUnknown
}

var upperSnakeTokenPattern = regexp.MustCompile(`(?i)[A-Z0-9]+(?:_[A-Z0-9]+)+`)

func subscriptionLimitDetails(failure Failure, rawBody string) (string, string) {
	structured := []string{failure.Reason, failure.Code, failure.Type}
	usageReason := ""
	for _, value := range structured {
		token := strings.ToUpper(strings.TrimSpace(value))
		if window := subscriptionLimitWindow(token); window != "" {
			return window, token
		}
		if token == "USAGE_LIMIT_EXCEEDED" {
			usageReason = token
			continue
		}
		if limitExceededToken(token) {
			return "", ""
		}
	}
	for _, token := range upperSnakeTokenPattern.FindAllString(rawBody, -1) {
		normalized := strings.ToUpper(strings.TrimSpace(token))
		if window := subscriptionLimitWindow(normalized); window != "" {
			return window, normalized
		}
	}
	if usageReason != "" {
		return "usage", usageReason
	}
	for _, token := range upperSnakeTokenPattern.FindAllString(rawBody, -1) {
		if normalized := strings.ToUpper(strings.TrimSpace(token)); normalized == "USAGE_LIMIT_EXCEEDED" {
			return "usage", normalized
		}
	}
	return "", ""
}

func subscriptionLimitWindow(token string) string {
	switch token {
	case "DAILY_LIMIT_EXCEEDED":
		return "daily"
	case "WEEKLY_LIMIT_EXCEEDED":
		return "weekly"
	case "MONTHLY_LIMIT_EXCEEDED":
		return "monthly"
	default:
		return ""
	}
}

func limitExceededToken(value string) bool {
	token := strings.ToUpper(strings.TrimSpace(value))
	return token == "LIMIT_EXCEEDED" || strings.HasSuffix(token, "_LIMIT_EXCEEDED")
}

func containsLimitExceededToken(value string) bool {
	for _, token := range upperSnakeTokenPattern.FindAllString(value, -1) {
		if limitExceededToken(token) {
			return true
		}
	}
	return false
}

func limitedCode(value string) bool {
	switch value {
	case "api_key_total_quota_exhausted",
		"api_key_daily_quota_exhausted",
		"api_key_weekly_quota_exhausted",
		"api_key_quota_exhausted",
		"usage_limit_reached",
		"usage_limit_exceeded",
		"rate_limit_exceeded",
		"insufficient_quota",
		"insufficient_balance",
		"user_platform_daily_quota_exhausted",
		"user_platform_weekly_quota_exhausted",
		"user_platform_monthly_quota_exhausted":
		return true
	default:
		return false
	}
}

func limitedMessage(value string) bool {
	if value == "" {
		return false
	}
	for _, token := range []string{
		"api_key_total_quota_exhausted",
		"api_key_daily_quota_exhausted",
		"api_key_weekly_quota_exhausted",
		"api_key_quota_exhausted",
		"usage_limit_reached",
		"insufficient_quota",
		"insufficient_balance",
		"user_platform_daily_quota_exhausted",
		"user_platform_weekly_quota_exhausted",
		"user_platform_monthly_quota_exhausted",
		"api key 额度已用完",
		"api key total quota has been exhausted",
		"api key daily quota has been exhausted",
		"api key weekly quota has been exhausted",
		"insufficient account balance",
		"insufficient balance",
		"usage quota exhausted for this platform",
		"daily usage quota exhausted",
		"weekly usage quota exhausted",
		"monthly usage quota exhausted",
	} {
		if strings.Contains(value, token) {
			return true
		}
	}
	return false
}

func credentialInvalidCode(value string) bool {
	switch value {
	case "invalid_api_key",
		"api_key_required",
		"api_key_disabled",
		"api_key_expired",
		"user_not_found",
		"user_inactive",
		"invalid_grant",
		"refresh_token_reused",
		"token_invalidated",
		"unauthorized":
		return true
	default:
		return false
	}
}

func credentialInvalidMessage(value string) bool {
	if value == "" {
		return false
	}
	for _, token := range []string{
		"invalid_api_key",
		"api_key_required",
		"api_key_disabled",
		"api_key_expired",
		"user_not_found",
		"user_inactive",
		"valid api key is required",
		"invalid api key",
		"api key is disabled",
		"api key is required",
		"api key 已过期",
		// Relays (sub2api style) wrap their own upstream credential failures in a
		// 502 with these messages; the pooled account behind the key is bad, not
		// the relay, so cool the key instead of retrying it as a transient error.
		"upstream authentication failed",
		"upstream access forbidden",
		"refresh_token_reused",
		"invalid_grant",
		"token_invalidated",
	} {
		if strings.Contains(value, token) {
			return true
		}
	}
	return false
}

func transientCode(value string) bool {
	switch value {
	case "server_is_overloaded",
		"server_overloaded",
		"overloaded",
		"overloaded_error",
		"model_overloaded",
		"engine_overloaded",
		"service_unavailable",
		"service_unavailable_error",
		"capacity_exceeded",
		"temporarily_unavailable":
		return true
	default:
		return false
	}
}

func transientMessage(value string) bool {
	if value == "" {
		return false
	}
	for _, token := range []string{
		"context deadline exceeded",
		"i/o timeout",
		"connection refused",
		"connection reset",
		"no such host",
		"unexpected eof",
		"tls handshake timeout",
		"server_is_overloaded",
		"server_overloaded",
		"overloaded_error",
		"service_unavailable",
		"model_overloaded",
		"engine_overloaded",
		"capacity_exceeded",
		"temporarily_unavailable",
		"server is overloaded",
		"currently overloaded",
		"temporarily unavailable",
	} {
		if strings.Contains(value, token) {
			return true
		}
	}
	return false
}

func decodePayload(body []byte) map[string]any {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var payload map[string]any
	if decoder.Decode(&payload) != nil {
		return map[string]any{}
	}
	return payload
}

func nestedMap(values map[string]any, key string) map[string]any {
	value, _ := values[key].(map[string]any)
	return value
}

func firstString(values ...any) string {
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				return text
			}
		case json.Number:
			return typed.String()
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		}
	}
	return ""
}

func normalizeToken(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func statusCodeFromMessage(message string) int {
	match := statusCodePattern.FindStringSubmatch(message)
	if len(match) != 2 {
		return 0
	}
	value, _ := strconv.Atoi(match[1])
	return value
}

func jsonBodyFromMessage(message string) []byte {
	start := strings.IndexByte(message, '{')
	end := strings.LastIndexByte(message, '}')
	if start < 0 || end < start {
		return nil
	}
	return []byte(message[start : end+1])
}

func retryAfterSeconds(headers http.Header, errorPayload map[string]any, root map[string]any, now time.Time) (int64, bool) {
	if headers != nil {
		if seconds, ok := parseRetryAfterHeaderValue(headers.Get("Retry-After"), now); ok {
			return seconds, true
		}
		if seconds, ok := parseRetryAfterMillisecondsValue(headers.Get("Retry-After-Ms")); ok {
			return seconds, true
		}
	}
	for _, value := range []any{errorPayload["retry_after_seconds"], errorPayload["resets_in_seconds"], root["retry_after_seconds"], root["resets_in_seconds"]} {
		if seconds, ok := int64Value(value); ok && seconds > 0 {
			return seconds, true
		}
	}
	for _, headerMap := range []map[string]any{nestedMap(errorPayload, "headers"), nestedMap(root, "headers")} {
		if seconds, ok := retryAfterSecondsFromHeaderMap(headerMap, now); ok {
			return seconds, true
		}
	}
	for _, details := range []any{errorPayload["details"], root["details"]} {
		if seconds, ok := retryAfterSecondsFromGoogleDetails(details); ok {
			return seconds, true
		}
	}
	return 0, false
}

func retryAfterSecondsFromGoogleDetails(details any) (int64, bool) {
	items, ok := details.([]any)
	if !ok {
		return 0, false
	}
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		raw, ok := entry["retryDelay"].(string)
		if !ok {
			continue
		}
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || d <= 0 {
			continue
		}
		return int64((d + time.Second - 1) / time.Second), true
	}
	return 0, false
}

func retryAfterSecondsFromHeaderMap(headers map[string]any, now time.Time) (int64, bool) {
	if len(headers) == 0 {
		return 0, false
	}
	var retryAfterValue any
	var retryAfterMSValue any
	for key, value := range headers {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "retry-after":
			retryAfterValue = value
		case "retry-after-ms":
			retryAfterMSValue = value
		}
	}
	if seconds, ok := parseRetryAfterHeaderValue(retryAfterValue, now); ok {
		return seconds, true
	}
	if seconds, ok := parseRetryAfterMillisecondsValue(retryAfterMSValue); ok {
		return seconds, true
	}
	return 0, false
}

func parseRetryAfterHeaderValue(value any, now time.Time) (int64, bool) {
	value = unwrapFirstSliceValue(value)
	if seconds, ok := int64Value(value); ok && seconds > 0 {
		return seconds, true
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if retryAt, err := http.ParseTime(text); err == nil && retryAt.After(now) {
			if seconds := int64(retryAt.Sub(now).Seconds()); seconds > 0 {
				return seconds, true
			}
		}
	}
	return 0, false
}

func parseRetryAfterMillisecondsValue(value any) (int64, bool) {
	value = unwrapFirstSliceValue(value)
	if ms, ok := int64Value(value); ok && ms > 0 {
		return (ms + 999) / 1000, true
	}
	return 0, false
}

func unwrapFirstSliceValue(value any) any {
	switch typed := value.(type) {
	case []any:
		if len(typed) > 0 {
			return typed[0]
		}
	case []string:
		if len(typed) > 0 {
			return typed[0]
		}
	}
	return value
}

func resetAt(errorPayload map[string]any, root map[string]any) time.Time {
	for _, value := range []any{errorPayload["reset_at"], errorPayload["resets_at"], root["reset_at"], root["resets_at"]} {
		switch typed := value.(type) {
		case string:
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(typed)); err == nil {
				return parsed
			}
		case json.Number:
			if parsed, err := typed.Int64(); err == nil && parsed > 0 {
				return time.Unix(parsed, 0)
			}
		case float64:
			if typed > 0 {
				return time.Unix(int64(typed), 0)
			}
		}
	}
	return time.Time{}
}

func int64Value(value any) (int64, bool) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	case float64:
		return int64(typed), true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}
