package gateway

import (
	"context"
	"math/rand"
	"net/http"
	"time"

	routeengine "xlyra/server/internal/router"
)

const (
	inPlaceRetryDelay        = time.Second
	inPlaceRetryJitter       = 250 * time.Millisecond
	inPlaceRetryMaxHint      = 2
	failoverMaxReplans       = 3
	failoverReplanBaseDelay  = 2 * time.Second
	failoverReplanJitter     = time.Second
	failoverMinAttemptBudget = 10 * time.Second
)

func (h Handler) pause(ctx context.Context, delay time.Duration) bool {
	if h.sleep != nil {
		return h.sleep(ctx, delay)
	}
	return sleepWithContext(ctx, delay)
}

func fitsFailoverBudget(wait time.Duration, deadline time.Time) bool {
	return !time.Now().Add(wait + failoverMinAttemptBudget).After(deadline)
}

func inPlaceRetryDelayFor(candidate routeengine.Candidate, result gatewayAttemptResult, imageRequest bool, deadline time.Time) (time.Duration, bool) {
	if imageRequest || rateLimitedStatus(result) || result.retryAfterSeconds > inPlaceRetryMaxHint || !failureVerdictFor(candidate, result).RetryInPlace {
		return 0, false
	}
	delay := inPlaceRetryDelay + time.Duration(rand.Int63n(int64(inPlaceRetryJitter)))
	return delay, fitsFailoverBudget(delay, deadline)
}

type roundFailures struct {
	count      int
	other      bool
	waitable   bool
	earliestAt time.Time
}

func (f *roundFailures) add(candidate routeengine.Candidate, result gatewayAttemptResult, imageRequest bool) {
	f.count++
	rateLimitWaitable := upstreamRateLimitWaitable(candidate, result)
	if !rateLimitWaitable {
		f.other = true
	}
	verdict := failureVerdictFor(candidate, result)
	hint := time.Duration(result.retryAfterSeconds) * time.Second
	if rateLimitedStatus(result) {
		if !rateLimitWaitable {
			return
		}
		if verdict.Scope != verdictScopeSiteModel {
			hint = max(verdict.Cooldown.Duration, upstreamRateLimitDefaultWait)
		}
	} else if !verdict.Transient {
		return
	}
	if replayUnsafe(result, imageRequest) {
		return
	}
	readyAt := time.Now().Add(hint)
	if !f.waitable || readyAt.Before(f.earliestAt) {
		f.earliestAt = readyAt
	}
	f.waitable = true
}

func (f roundFailures) onlyRateLimits() bool {
	return f.count > 0 && !f.other
}

func (f roundFailures) replanDelay(replans int) time.Duration {
	return max(failoverReplanBaseDelay<<replans, time.Until(f.earliestAt)) + time.Duration(rand.Int63n(int64(failoverReplanJitter)))
}

func replayUnsafe(result gatewayAttemptResult, imageRequest bool) bool {
	switch result.errorType {
	case "upstream_timeout", "upstream_response_read_failed":
		return true
	case "upstream_transport_error":
		return result.upstreamConnectionObserved
	case upstreamTransientErrorType:
		return false
	}
	if upstreamStreamFailure(result) {
		return true
	}
	return imageRequest && result.upstreamStatusCode >= http.StatusInternalServerError &&
		result.upstreamStatusCode != http.StatusServiceUnavailable && result.upstreamStatusCode != 529
}

func requestRejected(candidate routeengine.Candidate, result gatewayAttemptResult) bool {
	return failureVerdictFor(candidate, result).Scope == verdictScopeRequest ||
		result.cooldownSettled && forbiddenCredentialFailure(candidate, result)
}
