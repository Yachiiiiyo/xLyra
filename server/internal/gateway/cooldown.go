package gateway

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

const (
	upstreamNoResponseCooldownDuration     = 2 * time.Minute
	upstreamNoResponseCooldownThreshold    = 3
	upstreamNoResponseCooldownWindow       = 10 * time.Minute
	upstreamNoResponseCooldownAttemptLimit = 20

	transientCooldownBaseDuration     = 30 * time.Second
	googleRateLimitedCooldownBaseDuration = 15 * time.Second
	transientCooldownMaxDuration      = 5 * time.Minute
	transientCooldownEscalationWindow = 30 * time.Minute

	streamFailureCooldownThreshold = 3

	upstreamTransientErrorType = "upstream_transient_error"

	// A client that hangs up while the upstream is still silent is a latency
	// signal: a few abandoned attempts in a row mean the site is too slow for its
	// callers, so it is demoted behind the other candidates for a short while.
	clientAbandonCooldownReason    = "upstream_client_abandoned"
	clientAbandonCooldownDuration  = 2 * time.Minute
	clientAbandonCooldownThreshold = 3
	clientAbandonMinWait           = 10 * time.Second

	// An exhausted prepaid balance does not recover by itself; a quota probe or
	// credential refresh clears the cooldown early once the account is topped up.
	insufficientBalanceCooldownDuration = 30 * time.Minute

	credentialUnauthorizedCooldownDuration       = 5 * time.Minute
	credentialUnauthorizedRepeatCooldownDuration = 30 * time.Minute
)

func shouldTryNextCredential(result gatewayAttemptResult) bool {
	return failureVerdictFor(routeengine.Candidate{}, result).NextKey
}

type credentialFailoverDecision struct {
	NextCredentialAvailable bool
	ShouldTryNextCredential bool
	Action                  string
}

func credentialFailoverDecisionForResult(result gatewayAttemptResult, nextCredentialAvailable bool) credentialFailoverDecision {
	shouldRetry := !result.success && !result.responseStarted && nextCredentialAvailable && shouldTryNextCredential(result)
	return credentialFailoverDecisionForAction(nextCredentialAvailable, shouldRetry)
}

func credentialFailoverDecisionForAction(nextCredentialAvailable bool, shouldRetry bool) credentialFailoverDecision {
	shouldRetry = shouldRetry && nextCredentialAvailable
	action := "stop"
	if shouldRetry {
		action = "try_next_credential"
	}
	return credentialFailoverDecision{
		NextCredentialAvailable: nextCredentialAvailable,
		ShouldTryNextCredential: shouldRetry,
		Action:                  action,
	}
}

func credentialFailoverDecisionForAttempt(result gatewayAttemptResult) credentialFailoverDecision {
	if result.credentialDecisionSet {
		return result.credentialDecision
	}
	return credentialFailoverDecisionForResult(result, nextCredentialAvailableForResult(result))
}

func nextCredentialAvailableForResult(result gatewayAttemptResult) bool {
	return result.credentialAttempt > 0 && result.credentialTotal > result.credentialAttempt
}

func (h Handler) cooldownAfterFailure(ctx context.Context, candidate routeengine.Candidate, result gatewayAttemptResult) {
	if result.success || result.cooldownSettled {
		return
	}
	writeCtx, cancel := detachedRecordingContext(ctx)
	defer cancel()
	h.noteSiteFailure(writeCtx, candidate, result)
	verdict := failureVerdictFor(candidate, result)
	input := verdict.Cooldown
	if !verdict.HasCooldown {
		return
	}
	if upstreamNoResponseFailure(result) && !h.upstreamNoResponseCooldownThresholdReached(writeCtx, candidate) {
		return
	}
	if upstreamStreamFailure(result) && !h.streamFailureCooldownThresholdReached(writeCtx, candidate) {
		return
	}
	input = h.widenRateLimitCooldown(writeCtx, input)
	input.Duration = h.escalatedCooldownDuration(writeCtx, candidate, input, result)
	if !verdict.Exact {
		input.Duration = h.jitter.apply(input.Duration)
	}
	if _, err := h.router.ActivateCooldown(writeCtx, input); err != nil {
		h.logger.WarnContext(ctx, "failed to activate gateway cooldown", "scope", "gateway", "endpoint", result.downstreamPath, "error", err, "site_id", candidate.Site.ID, "site_model_id", candidate.Model.SiteModelID, "error_code", result.errorType)
		return
	}
	h.persistOpenCodeGoUsageLimit(writeCtx, candidate, result)
	h.InvalidateModelsCache()
}

// clientAbandonedWhileWaiting reports a downstream cancellation that happened
// before the upstream answered anything and after a meaningful wait.
func clientAbandonedWhileWaiting(result gatewayAttemptResult) bool {
	return result.errorType == "downstream_client_cancelled" &&
		!result.success &&
		!result.responseStarted &&
		result.upstreamStatusCode == 0 &&
		result.latencyMS >= clientAbandonMinWait.Milliseconds()
}

func requestLogClientAbandoned(item store.RequestLog) bool {
	if item.Success || !item.ErrorType.Valid || item.ErrorType.String != "downstream_client_cancelled" {
		return false
	}
	if item.LatencyMS.Valid && item.LatencyMS.Int64 < clientAbandonMinWait.Milliseconds() {
		return false
	}
	metadata := map[string]any{}
	if len(item.Metadata) > 0 {
		_ = json.Unmarshal(item.Metadata, &metadata)
	}
	return numericMetadataValue(metadata["upstream_status_code"]) == 0 && !boolMetadataValue(metadata["stream_started"])
}

// cooldownAfterClientAbandon soft-cools a site model after repeated client
// hang-ups on a silent upstream. The request context is already cancelled, so
// the writes use a detached one.
func (h Handler) cooldownAfterClientAbandon(ctx context.Context, candidate routeengine.Candidate, result gatewayAttemptResult) {
	if h.router == nil || h.db == nil || candidate.Model.SiteModelID == uuid.Nil || !clientAbandonedWhileWaiting(result) {
		return
	}
	writeCtx, cancel := detachedRecordingContext(ctx)
	defer cancel()
	if !h.failureCooldownThresholdReached(writeCtx, candidate, "client-abandon", clientAbandonCooldownThreshold, requestLogClientAbandoned) {
		return
	}
	siteModelID := candidate.Model.SiteModelID
	_, err := h.router.ActivateCooldown(writeCtx, routeengine.CooldownInput{
		SiteID:      candidate.Site.ID,
		SiteModelID: &siteModelID,
		Scope:       "model",
		Source:      "gateway",
		Reason:      clientAbandonCooldownReason,
		Duration:    h.jitter.apply(clientAbandonCooldownDuration),
		Metadata: map[string]any{
			"upstream_model": candidate.Model.UpstreamName,
			"waited_ms":      result.latencyMS,
		},
	})
	if err != nil {
		h.logger.WarnContext(ctx, "failed to activate client abandon cooldown", "scope", "gateway", "site_id", candidate.Site.ID, "site_model_id", siteModelID, "error", err)
		return
	}
	h.InvalidateModelsCache()
}

func (h Handler) clearCooldownAfterRecovery(ctx context.Context, candidate routeengine.Candidate) {
	h.noteSiteSuccess(candidate)
	if !candidate.Cooling {
		return
	}
	writeCtx, cancel := detachedRecordingContext(ctx)
	defer cancel()
	if candidate.CoolingReason == store.CooldownReasonUpstreamSiteBreaker {
		// A request that went through a demoted site proves the site answers again.
		if err := h.router.ClearCooldown(writeCtx, candidate.Site.ID, nil, nil, "gateway"); err != nil {
			h.logger.WarnContext(ctx, "failed to clear site breaker after recovery", "scope", "gateway", "site_id", candidate.Site.ID, "error", err)
			return
		}
		h.InvalidateModelsCache()
		return
	}
	siteModelID := candidate.Model.SiteModelID
	if err := h.router.ClearCooldown(writeCtx, candidate.Site.ID, &siteModelID, nil, "gateway"); err != nil {
		h.logger.WarnContext(ctx, "failed to clear gateway cooldown after recovery", "scope", "gateway", "site_id", candidate.Site.ID, "site_model_id", siteModelID, "error", err)
		return
	}
	h.InvalidateModelsCache()
}

func cooldownInputForFailure(candidate routeengine.Candidate, result gatewayAttemptResult) (routeengine.CooldownInput, bool) {
	verdict := failureVerdictFor(candidate, result)
	return verdict.Cooldown, verdict.HasCooldown
}

func (h Handler) widenRateLimitCooldown(ctx context.Context, input routeengine.CooldownInput) routeengine.CooldownInput {
	if h.db == nil || input.SiteModelID == nil || input.SiteCredentialID == nil || !rateLimitCooldownReason(input.Reason) {
		return input
	}
	now := time.Now()
	items, err := store.NewRouteCooldownRepository(h.db.DB()).ListActiveByCredential(ctx, input.SiteID, *input.SiteCredentialID, rateLimitCooldownReasons(), now)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to inspect credential rate limit cooldowns", "scope", "gateway", "site_id", input.SiteID, "site_credential_id", *input.SiteCredentialID, "error", err)
		return input
	}
	for _, item := range items {
		if item.Source == "gateway" && rateLimitCooldownReason(item.Reason) && !item.ClearedAt.Valid && item.ActiveUntil.After(now) &&
			item.SiteCredentialID.UUID == *input.SiteCredentialID && item.SiteModelID.Valid && item.SiteModelID.UUID != *input.SiteModelID {
			input.SiteModelID = nil
			break
		}
	}
	return input
}

func openCodeGoUsageLimitCooldownDuration(result gatewayAttemptResult) time.Duration {
	if result.cooldownDuration > 0 {
		return result.cooldownDuration
	}
	if result.retryAfterSeconds > 0 {
		return time.Duration(result.retryAfterSeconds) * time.Second
	}
	return transientCooldownBaseDuration
}

func googleRateLimitedCooldownDuration(retryAfterSeconds int64) time.Duration {
	if retryAfterSeconds <= 0 {
		return googleRateLimitedCooldownBaseDuration
	}
	return rateLimitedCooldownDuration(retryAfterSeconds)
}

func rateLimitedCooldownDuration(retryAfterSeconds int64) time.Duration {
	if retryAfterSeconds <= 0 {
		return transientCooldownBaseDuration
	}
	duration := time.Duration(retryAfterSeconds) * time.Second
	if duration < 5*time.Second {
		return 5 * time.Second
	}
	if duration > 2*time.Minute {
		return 2 * time.Minute
	}
	return duration
}

func transientModelCooldownDuration(retryAfterSeconds int64) time.Duration {
	if retryAfterSeconds <= 0 {
		return transientCooldownBaseDuration
	}
	duration := time.Duration(retryAfterSeconds) * time.Second
	if duration < 5*time.Second {
		return 5 * time.Second
	}
	if duration > transientCooldownMaxDuration {
		return transientCooldownMaxDuration
	}
	return duration
}

func (h Handler) upstreamNoResponseCooldownThresholdReached(ctx context.Context, candidate routeengine.Candidate) bool {
	return h.failureCooldownThresholdReached(ctx, candidate, "no-response", upstreamNoResponseCooldownThreshold, requestLogNoUpstreamResponseFailure)
}

func (h Handler) streamFailureCooldownThresholdReached(ctx context.Context, candidate routeengine.Candidate) bool {
	return h.failureCooldownThresholdReached(ctx, candidate, "stream", streamFailureCooldownThreshold, requestLogStreamFailure)
}

func (h Handler) failureCooldownThresholdReached(ctx context.Context, candidate routeengine.Candidate, kind string, threshold int, match func(store.RequestLog) bool) bool {
	if h.db == nil {
		return true
	}
	attempts, err := store.NewRequestLogRepository(h.db.DB()).ListRecentSiteModelAttempts(
		ctx,
		candidate.Site.ID,
		candidate.Model.SiteModelID,
		time.Now().Add(-upstreamNoResponseCooldownWindow),
		upstreamNoResponseCooldownAttemptLimit,
	)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to inspect upstream failure streak", "scope", "gateway", "streak", kind, "site_id", candidate.Site.ID, "site_model_id", candidate.Model.SiteModelID, "error", err)
		return true
	}
	return failureStreakReached(attempts, threshold, match)
}

func upstreamNoResponseFailureStreakReached(attempts []store.RequestLog, threshold int) bool {
	return failureStreakReached(attempts, threshold, requestLogNoUpstreamResponseFailure)
}

func streamFailureStreakReached(attempts []store.RequestLog, threshold int) bool {
	return failureStreakReached(attempts, threshold, requestLogStreamFailure)
}

func failureStreakReached(attempts []store.RequestLog, threshold int, match func(store.RequestLog) bool) bool {
	if threshold <= 0 {
		return true
	}
	count := 0
	for _, item := range attempts {
		if !requestLogGatewayAttempt(item) {
			continue
		}
		if !match(item) {
			return false
		}
		count++
		if count >= threshold {
			return true
		}
	}
	return false
}

func (h Handler) escalatedCooldownDuration(ctx context.Context, candidate routeengine.Candidate, input routeengine.CooldownInput, result gatewayAttemptResult) time.Duration {
	if h.db == nil {
		return input.Duration
	}
	repo := store.NewRouteCooldownRepository(h.db.DB())
	since := time.Now().Add(-transientCooldownEscalationWindow)
	if input.Reason == store.CooldownReasonUpstreamCredentialUnauthorized && input.SiteCredentialID != nil {
		count, err := repo.CountRecentActivations(ctx, store.CountRouteCooldownActivationsParams{
			SiteID:           candidate.Site.ID,
			SiteCredentialID: uuid.NullUUID{UUID: *input.SiteCredentialID, Valid: true},
			Source:           "gateway",
			Reasons:          []string{store.CooldownReasonUpstreamCredentialUnauthorized},
			Since:            latestTime(since, h.successes.credential(*input.SiteCredentialID)),
		})
		if err == nil && count > 0 {
			return credentialUnauthorizedRepeatCooldownDuration
		}
		return input.Duration
	}
	if !escalatableModelCooldown(input, result) {
		return input.Duration
	}
	count, err := repo.CountRecentActivations(ctx, store.CountRouteCooldownActivationsParams{
		SiteID:      candidate.Site.ID,
		SiteModelID: uuid.NullUUID{UUID: candidate.Model.SiteModelID, Valid: true},
		Source:      "gateway",
		Since:       latestTime(since, h.successes.siteModel(candidate.Model.SiteModelID)),
	})
	if err != nil {
		return input.Duration
	}
	return escalateCooldownDuration(input.Duration, count)
}

func latestTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func escalatableModelCooldown(input routeengine.CooldownInput, result gatewayAttemptResult) bool {
	if input.Scope != "model" || input.SiteCredentialID != nil {
		return false
	}
	if result.retryAfterSeconds > 0 {
		return false
	}
	switch input.Reason {
	case store.CooldownReasonUpstreamModelNotFound, "upstream_no_response", "codex_model_capacity", store.CooldownReasonGoogleRateLimited:
		return false
	}
	return true
}

func escalateCooldownDuration(base time.Duration, recentActivations int64) time.Duration {
	if base <= 0 {
		base = transientCooldownBaseDuration
	}
	duration := base
	for i := int64(0); i < recentActivations && duration < transientCooldownMaxDuration; i++ {
		duration *= 2
	}
	if duration > transientCooldownMaxDuration {
		return transientCooldownMaxDuration
	}
	return duration
}

func upstreamStreamFailure(result gatewayAttemptResult) bool {
	if result.success {
		return false
	}
	switch result.errorType {
	case "upstream_stream_failed", "upstream_stream_incomplete", "upstream_stream_eof", "upstream_stream_error", "upstream_stream_read_failed", "upstream_stream_empty", "upstream_stream_preoutput_too_large", upstreamFirstOutputTimeoutErrorType:
		return true
	default:
		return false
	}
}

func requestLogStreamFailure(item store.RequestLog) bool {
	if item.Success || !item.ErrorType.Valid {
		return false
	}
	switch item.ErrorType.String {
	case "upstream_stream_failed", "upstream_stream_incomplete", "upstream_stream_eof", "upstream_stream_error", "upstream_stream_read_failed", "upstream_stream_empty", "upstream_stream_preoutput_too_large", upstreamFirstOutputTimeoutErrorType:
		return true
	default:
		return false
	}
}

func requestLogNoUpstreamResponseFailure(item store.RequestLog) bool {
	if item.Success || item.StatusCode < 500 {
		return false
	}
	if !item.ErrorType.Valid {
		return false
	}
	switch item.ErrorType.String {
	case "upstream_timeout", "upstream_transport_error":
	default:
		return false
	}

	metadata := map[string]any{}
	if len(item.Metadata) > 0 {
		_ = json.Unmarshal(item.Metadata, &metadata)
	}
	if value, ok := metadata["no_upstream_response"].(bool); ok {
		return value
	}
	if numericMetadataValue(metadata["upstream_status_code"]) > 0 {
		return false
	}
	if boolMetadataValue(metadata["stream_started"]) {
		return false
	}
	return true
}

func requestLogGatewayAttempt(item store.RequestLog) bool {
	metadata := map[string]any{}
	if len(item.Metadata) > 0 {
		_ = json.Unmarshal(item.Metadata, &metadata)
	}
	scope, ok := metadata["scope"].(string)
	return !ok || scope == "" || scope == "gateway"
}

func numericMetadataValue(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		n, _ := v.Float64()
		return n
	default:
		return 0
	}
}

func boolMetadataValue(value any) bool {
	v, _ := value.(bool)
	return v
}

func upstreamNoResponseFailure(result gatewayAttemptResult) bool {
	if result.success || result.upstreamStatusCode > 0 || result.responseStarted {
		return false
	}
	switch result.errorType {
	case "upstream_timeout", "upstream_transport_error":
		return result.statusCode >= 500
	default:
		return false
	}
}
