package gateway

import (
	"net/http"
	"testing"
	"time"
)

func TestApplyGoogleGatewayHeadersUsesAPIKeyAndRemovesBearerAuth(t *testing.T) {
	t.Parallel()

	req, err := http.NewRequest(http.MethodPost, "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer old")

	applyGoogleGatewayHeaders(req, " gemini-key ")

	if got := req.Header.Get("x-goog-api-key"); got != "gemini-key" {
		t.Fatalf("x-goog-api-key = %q, want gemini-key", got)
	}
	if got := req.Header.Get("User-Agent"); got != googleGatewayUserAgent {
		t.Fatalf("User-Agent = %q, want %q", got, googleGatewayUserAgent)
	}
	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Fatalf("Accept = %q, want application/json", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization should be removed, got %q", got)
	}
}

func TestClassifyGoogleUpstreamErrorHandlesRateLimitAndServerErrors(t *testing.T) {
	t.Parallel()

	if _, ok := classifyGoogleUpstreamError(http.StatusBadRequest, []byte(`{"error":{"message":"bad request"}}`), time.Now()); ok {
		t.Fatal("400 should not be classified as retryable Google upstream error")
	}

	rateLimited, ok := classifyGoogleUpstreamError(http.StatusTooManyRequests, []byte(`{
		"error": {
			"message": "quota exhausted",
			"details": [{"retryDelay": "45s"}]
		}
	}`), time.Now())
	if !ok {
		t.Fatal("expected Google 429 to be classified")
	}
	if rateLimited.ErrorType != "google_rate_limited" || rateLimited.CooldownReason != "google_rate_limited" || rateLimited.CooldownScope != "model" {
		t.Fatalf("unexpected rate limit classification: %#v", rateLimited)
	}
	if rateLimited.ErrorMessage != "quota exhausted" {
		t.Fatalf("ErrorMessage = %q, want quota exhausted", rateLimited.ErrorMessage)
	}
	if rateLimited.CooldownDuration != 45*time.Second || rateLimited.RetryAfterSeconds != 45 {
		t.Fatalf("unexpected retry-after: duration=%s seconds=%d", rateLimited.CooldownDuration, rateLimited.RetryAfterSeconds)
	}

	defaultRetry, ok := classifyGoogleUpstreamError(http.StatusTooManyRequests, []byte(`{}`), time.Now())
	if !ok {
		t.Fatal("expected Google 429 without retryDelay to be classified")
	}
	if defaultRetry.CooldownDuration != time.Minute || defaultRetry.RetryAfterSeconds != 60 {
		t.Fatalf("default retry-after = %s/%d, want 60s", defaultRetry.CooldownDuration, defaultRetry.RetryAfterSeconds)
	}

	serverError, ok := classifyGoogleUpstreamError(http.StatusServiceUnavailable, []byte(`{"error":{"status":"UNAVAILABLE"}}`), time.Now())
	if !ok {
		t.Fatal("expected Google 503 to be classified")
	}
	if serverError.ErrorType != "google_upstream_error" || serverError.ErrorMessage != "UNAVAILABLE" {
		t.Fatalf("unexpected server error classification: %#v", serverError)
	}
	if serverError.CooldownDuration != 0 || serverError.RetryAfterSeconds != 0 {
		t.Fatalf("server errors should not set retry-after cooldown: %#v", serverError)
	}
}
