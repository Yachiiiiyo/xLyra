package upstream

import (
	"net/http"
	"testing"
	"time"
)

func TestClassifyResponseRecognizesRecoverableLimits(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		status int
		body   string
		code   string
		scope  string
	}{
		{name: "xlyra daily", status: http.StatusUnauthorized, body: `{"error":{"type":"authentication_error","code":"api_key_daily_quota_exhausted","message":"API key daily quota has been exhausted.","scope":"daily","reset_at":"2030-01-02T03:04:05Z"}}`, code: "api_key_daily_quota_exhausted", scope: "daily"},
		{name: "sub2api key", status: http.StatusTooManyRequests, body: `{"code":"API_KEY_QUOTA_EXHAUSTED","message":"API key 额度已用完"}`, code: "API_KEY_QUOTA_EXHAUSTED"},
		{name: "sub2api subscription", status: http.StatusTooManyRequests, body: `{"code":"USAGE_LIMIT_EXCEEDED","message":"daily limit exceeded"}`, code: "USAGE_LIMIT_EXCEEDED"},
		{name: "sub2api balance", status: http.StatusForbidden, body: `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`, code: "INSUFFICIENT_BALANCE"},
		{name: "openai quota", status: http.StatusTooManyRequests, body: `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"quota exhausted"}}`, code: "insufficient_quota"},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := ClassifyResponse(test.status, nil, []byte(test.body))
			if !got.Limited() || got.Code != test.code || got.Scope != test.scope {
				t.Fatalf("ClassifyResponse() = %#v, want limited code=%q scope=%q", got, test.code, test.scope)
			}
		})
	}
}

func TestClassifyResponseSeparatesCredentialAndTransientFailures(t *testing.T) {
	t.Parallel()

	invalid := ClassifyResponse(http.StatusUnauthorized, nil, []byte(`{"code":"INVALID_API_KEY","message":"Invalid API key"}`))
	if !invalid.CredentialInvalid() {
		t.Fatalf("invalid key = %#v, want credential invalid", invalid)
	}
	unknown := ClassifyResponse(http.StatusUnauthorized, nil, []byte(`{"message":"authentication failed"}`))
	if unknown.Class != FailureUnknown {
		t.Fatalf("ambiguous 401 = %#v, want unknown", unknown)
	}
	transient := ClassifyResponse(http.StatusBadGateway, nil, []byte(`{"message":"upstream unavailable"}`))
	if !transient.Transient() {
		t.Fatalf("502 = %#v, want transient", transient)
	}
}

func TestHTTPErrorAndMessageClassificationPreserveQuotaDetails(t *testing.T) {
	t.Parallel()

	headers := http.Header{"Retry-After": []string{"17"}}
	err := NewHTTPError("upstream returned", http.StatusUnauthorized, headers, []byte(`{"error":{"code":"api_key_weekly_quota_exhausted","message":"API key weekly quota has been exhausted.","scope":"weekly"}}`))
	got := ClassifyError(err)
	if !got.Limited() || got.Scope != "weekly" || got.RetryAfterSeconds != 17 {
		t.Fatalf("ClassifyError() = %#v, want weekly limited retry=17", got)
	}
	fromMessage := ClassifyMessage(err.Error())
	if !fromMessage.Limited() || fromMessage.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ClassifyMessage() = %#v, want recoverable 401 quota", fromMessage)
	}
	if plain := ClassifyMessage("sync failed: API_KEY_DAILY_QUOTA_EXHAUSTED"); !plain.Limited() {
		t.Fatalf("plain quota code = %#v, want limited", plain)
	}
	if plain := ClassifyMessage("sync failed: INVALID_API_KEY"); !plain.CredentialInvalid() {
		t.Fatalf("plain invalid key code = %#v, want credential invalid", plain)
	}
}

func TestClassifyResponseReadsResetAt(t *testing.T) {
	t.Parallel()

	got := ClassifyResponse(http.StatusUnauthorized, nil, []byte(`{"error":{"code":"api_key_daily_quota_exhausted","reset_at":"2030-01-02T03:04:05Z"}}`))
	want, _ := time.Parse(time.RFC3339, "2030-01-02T03:04:05Z")
	if !got.ResetAt.Equal(want) {
		t.Fatalf("ResetAt = %s, want %s", got.ResetAt, want)
	}
}

func TestClassifyResponseRecognizesSub2APISubscriptionLimit(t *testing.T) {
	t.Parallel()

	body := []byte(`{"code":"USAGE_LIMIT_EXCEEDED","message":"error: code=429 reason=\"DAILY_LIMIT_EXCEEDED\" message=\"daily usage limit exceeded\" metadata=map[]"}`)
	got := ClassifyResponse(http.StatusTooManyRequests, nil, body)
	if !got.SubscriptionLimited() || got.LimitWindow != "daily" || got.LimitReason != "DAILY_LIMIT_EXCEEDED" {
		t.Fatalf("ClassifyResponse() = %#v, want daily subscription limit", got)
	}
	if got.Code != "USAGE_LIMIT_EXCEEDED" {
		t.Fatalf("Code = %q, want USAGE_LIMIT_EXCEEDED", got.Code)
	}
}

func TestClassifyResponseSubscriptionLimitPriorityAndFallback(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		body         string
		window       string
		reason       string
		subscription bool
		limited      bool
	}{
		{name: "structured daily", body: `{"reason":"DAILY_LIMIT_EXCEEDED","code":"USAGE_LIMIT_EXCEEDED"}`, window: "daily", reason: "DAILY_LIMIT_EXCEEDED", subscription: true, limited: true},
		{name: "message weekly beats usage", body: `{"code":"USAGE_LIMIT_EXCEEDED","message":"reason=\"WEEKLY_LIMIT_EXCEEDED\""}`, window: "weekly", reason: "WEEKLY_LIMIT_EXCEEDED", subscription: true, limited: true},
		{name: "message monthly beats usage", body: `{"code":"USAGE_LIMIT_EXCEEDED","message":"MONTHLY_LIMIT_EXCEEDED"}`, window: "monthly", reason: "MONTHLY_LIMIT_EXCEEDED", subscription: true, limited: true},
		{name: "usage fallback", body: `{"code":"USAGE_LIMIT_EXCEEDED"}`, window: "usage", reason: "USAGE_LIMIT_EXCEEDED", subscription: true, limited: true},
		{name: "generic exact fallback", body: `{"code":"LIMIT_EXCEEDED"}`, limited: true},
		{name: "generic suffix fallback", body: `{"code":"PROJECT_LIMIT_EXCEEDED"}`, limited: true},
		{name: "structured rate exclusion", body: `{"code":"RATE_LIMIT_EXCEEDED","message":"DAILY_LIMIT_EXCEEDED"}`, limited: true},
		{name: "concurrency exclusion", body: `{"reason":"CONCURRENCY_LIMIT_EXCEEDED"}`, limited: true},
		{name: "partial token exclusion", body: `{"code":"USAGE_LIMIT_EXCEEDED_EXTRA"}`},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyResponse(http.StatusBadRequest, nil, []byte(test.body))
			if got.SubscriptionLimited() != test.subscription || got.Limited() != test.limited || got.LimitWindow != test.window || got.LimitReason != test.reason {
				t.Fatalf("ClassifyResponse() = %#v, want subscription=%v limited=%v window=%q reason=%q", got, test.subscription, test.limited, test.window, test.reason)
			}
		})
	}
}

func TestFailureInsufficientBalance(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{name: "sub2api code", status: http.StatusForbidden, body: `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`, want: true},
		{name: "billing error type", status: http.StatusForbidden, body: `{"error":{"type":"billing_error","message":"insufficient balance"}}`, want: true},
		{name: "anthropic style billing error", status: http.StatusForbidden, body: `{"type":"error","error":{"type":"billing_error","message":"insufficient balance"}}`, want: true},
		{name: "chinese message", status: http.StatusForbidden, body: `{"error":{"message":"账户余额不足 insufficient balance"}}`, want: true},
		{name: "plain rate limit", status: http.StatusTooManyRequests, body: `{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`, want: false},
		{name: "daily key quota recovers on its own", status: http.StatusTooManyRequests, body: `{"code":"API_KEY_QUOTA_EXHAUSTED","message":"API key 额度已用完"}`, want: false},
		{name: "invalid key", status: http.StatusUnauthorized, body: `{"code":"INVALID_API_KEY","message":"Invalid API key"}`, want: false},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := ClassifyResponse(test.status, nil, []byte(test.body))
			if got.InsufficientBalance() != test.want {
				t.Fatalf("InsufficientBalance() = %v, want %v (failure=%#v)", got.InsufficientBalance(), test.want, got)
			}
		})
	}
}

func TestClassifyResponseTreatsWrappedUpstreamAuthFailureAsCredentialInvalid(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		body string
	}{
		{name: "openai style", body: `{"error":{"type":"upstream_error","message":"Upstream authentication failed, please contact administrator"}}`},
		{name: "anthropic style", body: `{"type":"error","error":{"type":"upstream_error","message":"Upstream access forbidden, please contact administrator"}}`},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := ClassifyResponse(http.StatusBadGateway, nil, []byte(test.body))
			if !got.CredentialInvalid() {
				t.Fatalf("ClassifyResponse() = %#v, want credential_invalid", got)
			}
		})
	}

	for _, body := range []string{
		`{"error":{"type":"upstream_error","message":"Upstream service temporarily unavailable"}}`,
		`{"error":{"type":"upstream_error","message":"Upstream request failed"}}`,
	} {
		if got := ClassifyResponse(http.StatusBadGateway, nil, []byte(body)); got.CredentialInvalid() || !got.Transient() {
			t.Fatalf("ClassifyResponse(%s) = %#v, want transient", body, got)
		}
	}
}

func TestClassifyResponseTreatsUpstreamOverloadAsTransientNotLimited(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		status   int
		body     string
		wantCode string
		wantType string
	}{
		{
			name:     "http 200 responses api response.failed server_is_overloaded",
			status:   http.StatusOK,
			body:     `{"type":"response.failed","response":{"id":"resp_123","status":"failed","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"The server is currently overloaded. Please try again later."}}}`,
			wantCode: "server_is_overloaded",
			wantType: "service_unavailable_error",
		},
		{
			name:     "http 200 direct error server_is_overloaded",
			status:   http.StatusOK,
			body:     `{"type":"response.failed","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"try again later"}}`,
			wantCode: "server_is_overloaded",
			wantType: "service_unavailable_error",
		},
		{
			name:     "http 200 anthropic overloaded_error",
			status:   http.StatusOK,
			body:     `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			wantType: "overloaded_error",
		},
		{
			name:     "http 200 model_overloaded code",
			status:   http.StatusOK,
			body:     `{"error":{"code":"model_overloaded","message":"Model is busy"}}`,
			wantCode: "model_overloaded",
		},
		{
			name:     "http 200 capacity_exceeded code",
			status:   http.StatusOK,
			body:     `{"error":{"code":"capacity_exceeded","message":"Upstream capacity reached"}}`,
			wantCode: "capacity_exceeded",
		},
		{
			name:     "http 200 service_unavailable code",
			status:   http.StatusOK,
			body:     `{"error":{"code":"service_unavailable","message":"Upstream temporarily unavailable"}}`,
			wantCode: "service_unavailable",
		},
		{
			name:   "truncated sse payload with server_is_overloaded",
			status: http.StatusOK,
			body:   `{"type":"response.failed","response":{"error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"The server is`,
		},
		{
			name:   "truncated payload with server_overloaded",
			status: http.StatusOK,
			body:   `{"error":{"code":"server_overloaded","message":"busy`,
		},
		{
			name:   "truncated payload with engine_overloaded",
			status: http.StatusOK,
			body:   `{"error":{"code":"engine_overloaded","message":"busy`,
		},
		{
			name:   "truncated payload with temporarily_unavailable",
			status: http.StatusOK,
			body:   `{"error":{"code":"temporarily_unavailable","message":"retry`,
		},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := ClassifyResponse(test.status, nil, []byte(test.body))
			if got.Class != FailureTransient || !got.Transient() {
				t.Fatalf("ClassifyResponse() = %#v, want transient", got)
			}
			if got.Limited() || got.SubscriptionLimited() || got.CredentialInvalid() {
				t.Fatalf("ClassifyResponse() = %#v, must not be limited or credential_invalid", got)
			}
			if test.wantCode != "" && got.Code != test.wantCode {
				t.Fatalf("Code = %q, want %q", got.Code, test.wantCode)
			}
			if test.wantType != "" && got.Type != test.wantType {
				t.Fatalf("Type = %q, want %q", got.Type, test.wantType)
			}
		})
	}

	if got := ClassifyMessage("stream failed: server_is_overloaded"); got.Class != FailureTransient || got.Limited() {
		t.Fatalf("ClassifyMessage(server_is_overloaded) = %#v, want transient", got)
	}
	if got := ClassifyMessage("stream failed: engine_overloaded"); got.Class != FailureTransient || got.Limited() {
		t.Fatalf("ClassifyMessage(engine_overloaded) = %#v, want transient", got)
	}
	if got := ClassifyResponse(http.StatusTooManyRequests, nil, []byte(`{"error":{"code":"server_is_overloaded","message":"overloaded"}}`)); got.Class != FailureLimited || !got.Limited() {
		t.Fatalf("ClassifyResponse(429, server_is_overloaded) = %#v, want limited", got)
	}
}

func TestClassifyResponseParsesRetryAfterFromErrorHeaders(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	httpDate := now.Add(45 * time.Second).Format(http.TimeFormat)

	tests := []struct {
		name           string
		status         int
		headers        http.Header
		body           string
		wantClass      FailureClass
		wantRetryAfter int64
		wantHasRetry   bool
	}{
		{
			name:           "responses failed error headers retry-after",
			status:         http.StatusOK,
			body:           `{"type":"response.failed","response":{"error":{"type":"service_unavailable_error","code":"server_is_overloaded","headers":{"retry-after":"341","retry-after-ms":"341000"},"message":"The server is currently overloaded."}}}`,
			wantClass:      FailureTransient,
			wantRetryAfter: 341,
			wantHasRetry:   true,
		},
		{
			name:           "error headers retry-after-ms rounds up",
			status:         http.StatusOK,
			body:           `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","headers":{"retry-after-ms":"1500"},"message":"overloaded"}}}`,
			wantClass:      FailureTransient,
			wantRetryAfter: 2,
			wantHasRetry:   true,
		},
		{
			name:           "error headers sub-second retry-after-ms rounds to 1s",
			status:         http.StatusServiceUnavailable,
			body:           `{"error":{"code":"server_is_overloaded","headers":{"Retry-After-Ms":"500"}}}`,
			wantClass:      FailureTransient,
			wantRetryAfter: 1,
			wantHasRetry:   true,
		},
		{
			name:           "error headers http-date retry-after",
			status:         http.StatusServiceUnavailable,
			body:           `{"error":{"code":"server_is_overloaded","headers":{"Retry-After":"` + httpDate + `"}}}`,
			wantClass:      FailureTransient,
			wantRetryAfter: 45,
			wantHasRetry:   true,
		},
		{
			name:           "root headers slice retry-after",
			status:         http.StatusServiceUnavailable,
			body:           `{"headers":{"Retry-After":["60"]},"error":{"code":"server_is_overloaded"}}`,
			wantClass:      FailureTransient,
			wantRetryAfter: 60,
			wantHasRetry:   true,
		},
		{
			name:           "http header retry-after-ms",
			status:         http.StatusTooManyRequests,
			headers:        http.Header{"Retry-After-Ms": []string{"2500"}},
			body:           `{"error":{"code":"rate_limit_exceeded"}}`,
			wantClass:      FailureLimited,
			wantRetryAfter: 3,
			wantHasRetry:   true,
		},
		{
			name:           "google details retryDelay whole seconds",
			status:         http.StatusTooManyRequests,
			body:           `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"8s"}]}}`,
			wantClass:      FailureLimited,
			wantRetryAfter: 8,
			wantHasRetry:   true,
		},
		{
			name:           "google details retryDelay fractional rounds up",
			status:         http.StatusTooManyRequests,
			body:           `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"retryDelay":"1.5s"}]}}`,
			wantClass:      FailureLimited,
			wantRetryAfter: 2,
			wantHasRetry:   true,
		},
		{
			name:           "google details retryDelay invalid ignored",
			status:         http.StatusTooManyRequests,
			body:           `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"retryDelay":"later"}]}}`,
			wantClass:      FailureLimited,
			wantRetryAfter: 0,
			wantHasRetry:   false,
		},
		{
			name:           "retry-after header beats google details retryDelay",
			status:         http.StatusTooManyRequests,
			headers:        http.Header{"Retry-After": []string{"12"}},
			body:           `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"retryDelay":"8s"}]}}`,
			wantClass:      FailureLimited,
			wantRetryAfter: 12,
			wantHasRetry:   true,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := ClassifyResponseAt(test.status, test.headers, []byte(test.body), now)
			if got.Class != test.wantClass || got.RetryAfterSeconds != test.wantRetryAfter || got.HasRetryAfter != test.wantHasRetry {
				t.Fatalf("ClassifyResponseAt() = %#v, want class=%s retryAfter=%d hasRetry=%v", got, test.wantClass, test.wantRetryAfter, test.wantHasRetry)
			}
		})
	}
}
