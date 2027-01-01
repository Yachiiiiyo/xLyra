package gateway

import (
	"context"
	"net/http"
	"time"

	routeengine "xlyra/server/internal/router"
)

const (
	upstreamRateLimitDefaultWait = 5 * time.Second
	upstreamRateLimitMaxStep     = 30 * time.Second
)

func upstreamRateLimitWaitable(candidate routeengine.Candidate, result gatewayAttemptResult) bool {
	if result.success || result.responseStarted {
		return false
	}
	if result.upstreamStatusCode != http.StatusTooManyRequests {
		return false
	}
	if result.errorType == "upstream_subscription_limit_exceeded" {
		return false
	}
	if isCodexSite(candidate.Site.SiteType) {
		return false
	}
	if googleGenericRateLimit(candidate, result) {
		return result.retryAfterSeconds <= int64(upstreamRateLimitMaxStep/time.Second)
	}
	// The rate-limited key is cooled for the advertised window (30s when the
	// upstream gives no hint). Waiting less than that retries into the cooldown
	// and only turns the 429 into a credential-unavailable error, so wait only
	// when the upstream names a window the wait can actually cover.
	return result.retryAfterSeconds > 0 && time.Duration(result.retryAfterSeconds)*time.Second <= upstreamRateLimitMaxStep
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
