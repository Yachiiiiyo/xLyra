package gateway

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

type verdictScope string

const (
	verdictScopeNone            verdictScope = "none"
	verdictScopeRequest         verdictScope = "request"
	verdictScopeCredentialModel verdictScope = "credential_model"
	verdictScopeCredential      verdictScope = "credential"
	verdictScopeSiteModel       verdictScope = "site_model"
)

const (
	cooldownReasonCredentialForbidden   = "upstream_credential_forbidden"
	cooldownReasonCredentialRateLimited = "upstream_credential_rate_limited"
)

type failureVerdict struct {
	Scope        verdictScope
	NextKey      bool
	Transient    bool
	RetryInPlace bool
	Breaker      bool
	Cooldown     routeengine.CooldownInput
	HasCooldown  bool
	Exact        bool
}

func failureVerdictFor(candidate routeengine.Candidate, result gatewayAttemptResult) failureVerdict {
	verdict := failureVerdict{Scope: verdictScopeNone}
	if result.success || result.errorType == "downstream_client_cancelled" {
		return verdict
	}
	verdict.NextKey = nextCredentialWorthTrying(result)
	verdict.Breaker = siteSideFailure(result)
	switch result.errorType {
	case "site_concurrency_limited", "model_concurrency_limited", "credential_concurrency_limited", "upstream_concurrency_wait_timeout":
		return verdict
	}

	siteModelID := candidate.Model.SiteModelID
	credentialID := result.credentialID
	metadata := map[string]any{
		"status_code":        result.statusCode,
		"error_type":         result.errorType,
		"error_message":      result.errorMessage,
		"upstream_model":     candidate.Model.UpstreamName,
		"credential_masked":  emptyToNil(result.credentialMasked),
		"credential_attempt": result.credentialAttempt,
		"credential_total":   result.credentialTotal,
	}
	if result.upstreamStatusCode > 0 {
		metadata["upstream_status_code"] = result.upstreamStatusCode
	}
	if result.retryAfterSeconds > 0 {
		metadata["retry_after_seconds"] = result.retryAfterSeconds
	}
	for key, value := range result.cooldownMetadata {
		metadata[key] = value
	}
	if upstreamNoResponseFailure(result) {
		metadata["no_upstream_response"] = true
	}
	base := routeengine.CooldownInput{
		SiteID:   candidate.Site.ID,
		Source:   "gateway",
		Metadata: metadata,
		Reason:   result.cooldownReason,
	}
	if result.cooldownDuration > 0 {
		base.Duration = result.cooldownDuration
	}

	credentialWide := func(reason string, duration time.Duration) {
		verdict.Scope = verdictScopeCredential
		base.SiteCredentialID = &credentialID
		base.Scope = "credential"
		base.Reason = reason
		base.Duration = duration
	}
	siteModel := func(reason string, duration time.Duration) {
		verdict.Scope = verdictScopeSiteModel
		base.SiteModelID = &siteModelID
		base.Scope = "model"
		base.Reason = reason
		base.Duration = duration
	}
	credentialModel := func(reason string, duration time.Duration) {
		credentialWide(reason, duration)
		verdict.Scope = verdictScopeCredentialModel
		base.SiteModelID = &siteModelID
	}
	rateLimit := func(reason string, duration time.Duration) {
		if rateLimitTargetsCredential(candidate, result) {
			credentialWide(reason, duration)
			return
		}
		credentialModel(reason, duration)
	}

	switch {
	case result.errorType == "opencode_go_usage_limit" && credentialID != uuid.Nil:
		credentialWide(store.CooldownReasonOpenCodeGoUsageLimitReached, openCodeGoUsageLimitCooldownDuration(result))
	case result.errorType == "upstream_subscription_limit_exceeded" && credentialID != uuid.Nil:
		credentialWide(store.CooldownReasonUpstreamSubscriptionLimitExceeded, result.cooldownDuration)
	case googleGenericRateLimit(candidate, result):
		siteModel(store.CooldownReasonGoogleRateLimited, googleRateLimitedCooldownDuration(result.retryAfterSeconds))
	case result.errorType == "upstream_credential_limited" && credentialID != uuid.Nil:
		reason := nonEmptyString(base.Reason, store.CooldownReasonUpstreamCredentialLimited)
		duration := rateLimitedCooldownDuration(result.retryAfterSeconds)
		switch {
		case result.cooldownReason == store.CooldownReasonUpstreamInsufficientBalance:
			credentialWide(result.cooldownReason, result.cooldownDuration)
		case rateLimitedStatus(result):
			rateLimit(reason, duration)
		default:
			credentialWide(reason, duration)
		}
	case result.errorType == "upstream_credential_invalid" && credentialID != uuid.Nil:
		credentialWide(store.CooldownReasonUpstreamCredentialUnauthorized, credentialUnauthorizedCooldownDuration)
	case upstreamNoResponseFailure(result):
		siteModel("upstream_no_response", upstreamNoResponseCooldownDuration)
	case result.errorType == "upstream_response_transform_failed":
		if base.Duration <= 0 {
			base.Duration = 30 * time.Second
		}
		siteModel("upstream_response_transform_failed", base.Duration)
	case upstreamStreamFailure(result):
		siteModel(store.CooldownReasonUpstreamStreamUnstable, transientCooldownBaseDuration)
	case result.errorType == upstreamTransientErrorType:
		siteModel(upstreamTransientErrorType, transientModelCooldownDuration(result.retryAfterSeconds))
	case result.errorType == "upstream_credential_unavailable":
		siteModel(store.CooldownReasonUpstreamCredentialsExhausted, transientCooldownBaseDuration)
	case isCodexSite(candidate.Site.SiteType) && result.cooldownScope == "model":
		if base.Duration <= 0 {
			base.Duration = 2 * time.Minute
		}
		siteModel(nonEmptyString(base.Reason, stringValue(&result.errorType, "upstream_model_unavailable")), base.Duration)
	case isCodexSite(candidate.Site.SiteType) && result.cooldownScope == "credential" && credentialID != uuid.Nil:
		if base.Duration <= 0 {
			base.Duration = 5 * time.Minute
		}
		credentialWide(nonEmptyString(base.Reason, stringValue(&result.errorType, "upstream_credential_unavailable")), base.Duration)
	case result.statusCode == http.StatusUnauthorized && credentialID != uuid.Nil:
		credentialWide(store.CooldownReasonUpstreamCredentialUnauthorized, credentialUnauthorizedCooldownDuration)
	case result.statusCode == http.StatusForbidden && credentialID != uuid.Nil:
		credentialModel(cooldownReasonCredentialForbidden, 30*time.Minute)
	case result.statusCode == http.StatusTooManyRequests && credentialID != uuid.Nil:
		rateLimit(cooldownReasonCredentialRateLimited, rateLimitedCooldownDuration(result.retryAfterSeconds))
	case result.statusCode == http.StatusNotFound:
		siteModel(store.CooldownReasonUpstreamModelNotFound, 30*time.Minute)
	case result.errorType == "upstream_credential_decrypt_failed" && credentialID != uuid.Nil:
		credentialWide("upstream_credential_decrypt_failed", 30*time.Minute)
	case result.statusCode >= 500 || result.errorType == "upstream_timeout" || result.errorType == "upstream_transport_error":
		siteModel(stringValue(&result.errorType, "upstream_failed"), transientModelCooldownDuration(result.retryAfterSeconds))
	case result.statusCode == http.StatusBadRequest || result.statusCode == http.StatusRequestEntityTooLarge || result.statusCode == http.StatusUnprocessableEntity:
		verdict.Scope = verdictScopeRequest
		return verdict
	default:
		return verdict
	}

	if googleGenericRateLimit(candidate, result) {
		verdict.Transient = true
	} else if verdict.Scope == verdictScopeSiteModel {
		verdict.Transient, verdict.RetryInPlace = transientSiteFailure(result)
	}
	verdict.Cooldown, verdict.HasCooldown = base, true
	verdict.Exact = result.retryAfterSeconds > 0 && !result.cooldownDefaulted
	return verdict
}

func nextCredentialWorthTrying(result gatewayAttemptResult) bool {
	switch result.errorType {
	case "upstream_credential_decrypt_failed", "credential_concurrency_limited",
		"upstream_credential_limited", "upstream_subscription_limit_exceeded",
		"upstream_credential_invalid":
		return true
	case upstreamTransientErrorType:
		return false
	}
	switch result.statusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

func siteSideFailure(result gatewayAttemptResult) bool {
	switch result.errorType {
	case "upstream_timeout", "upstream_transport_error", upstreamFirstOutputTimeoutErrorType, upstreamTransientErrorType:
		return true
	case "upstream_http_error":
		return result.upstreamStatusCode >= http.StatusInternalServerError
	}
	return upstreamStreamFailure(result) && result.errorType != "upstream_stream_preoutput_too_large"
}

func transientSiteFailure(result gatewayAttemptResult) (transient bool, retryInPlace bool) {
	switch {
	case replayUnsafe(result, false):
		return false, false
	case result.errorType == "upstream_transport_error":
		return true, false
	case result.errorType == upstreamTransientErrorType || result.upstreamStatusCode >= http.StatusInternalServerError:
		return true, true
	default:
		return false, false
	}
}

func forbiddenCredentialFailure(candidate routeengine.Candidate, result gatewayAttemptResult) bool {
	verdict := failureVerdictFor(candidate, result)
	return verdict.Scope == verdictScopeCredentialModel && verdict.Cooldown.Reason == cooldownReasonCredentialForbidden
}

func rateLimitedStatus(result gatewayAttemptResult) bool {
	return result.statusCode == http.StatusTooManyRequests || result.upstreamStatusCode == http.StatusTooManyRequests
}

func rateLimitCooldownReasons() []string {
	return []string{store.CooldownReasonUpstreamCredentialLimited, cooldownReasonCredentialRateLimited}
}

func rateLimitCooldownReason(reason string) bool {
	return reason == store.CooldownReasonUpstreamCredentialLimited || reason == cooldownReasonCredentialRateLimited
}

var (
	rateLimitModelPattern   = regexp.MustCompile(`\bmodels?\b|模型`)
	rateLimitAccountPattern = regexp.MustCompile(`api[ _-]?key|\baccount\b|\borganization\b|密钥|账号|账户`)
	rateLimitQuotaPattern   = regexp.MustCompile(`quota|limit|balance|额度|配额|余额|限流`)
)

func googleGenericRateLimit(candidate routeengine.Candidate, result gatewayAttemptResult) bool {
	if !isGoogleSite(candidate.Site.SiteType) || !rateLimitedStatus(result) {
		return false
	}
	if result.errorType == "upstream_subscription_limit_exceeded" || result.cooldownReason == store.CooldownReasonUpstreamInsufficientBalance {
		return false
	}
	return !rateLimitTargetsCredential(candidate, result)
}

func rateLimitTargetsCredential(candidate routeengine.Candidate, result gatewayAttemptResult) bool {
	failure := result.upstreamFailure
	if isCodexSite(candidate.Site.SiteType) || failure.FromPlugin {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(failure.Scope)) {
	case "key", "api_key", "credential", "account", "organization", "user", "project", "workspace":
		return true
	}
	message := strings.ToLower(nonEmptyString(failure.Message, result.errorMessage))
	upstreamName := strings.ToLower(strings.TrimSpace(candidate.Model.UpstreamName))
	if rateLimitModelPattern.MatchString(message) || upstreamName != "" && strings.Contains(message, upstreamName) {
		return false
	}
	for _, value := range []string{failure.Code, failure.Type} {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "api_key_total_quota_exhausted", "api_key_daily_quota_exhausted", "api_key_weekly_quota_exhausted", "api_key_quota_exhausted",
			"user_platform_daily_quota_exhausted", "user_platform_weekly_quota_exhausted", "user_platform_monthly_quota_exhausted",
			"usage_limit_reached", "usage_limit_exceeded", "insufficient_quota", "insufficient_balance":
			return true
		}
	}
	for _, phrase := range []string{"insufficient_quota", "insufficient quota", "insufficient balance", "exceeded your current quota", "usage quota exhausted", "余额不足"} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return rateLimitAccountPattern.MatchString(message) && rateLimitQuotaPattern.MatchString(message)
}
