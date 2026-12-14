package gateway

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func TestUpstreamNoResponseFailureStreakRequiresThreshold(t *testing.T) {
	t.Parallel()

	attempts := []store.RequestLog{
		noResponseRequestLog(),
		noResponseRequestLog(),
	}
	if upstreamNoResponseFailureStreakReached(attempts, 3) {
		t.Fatal("expected two no-response failures to stay below cooldown threshold")
	}

	attempts = append(attempts, noResponseRequestLog())
	if !upstreamNoResponseFailureStreakReached(attempts, 3) {
		t.Fatal("expected three no-response failures to reach cooldown threshold")
	}
}

func TestUpstreamNoResponseFailureStreakStopsOnSuccess(t *testing.T) {
	t.Parallel()

	attempts := []store.RequestLog{
		noResponseRequestLog(),
		successRequestLog(),
		noResponseRequestLog(),
	}
	if upstreamNoResponseFailureStreakReached(attempts, 3) {
		t.Fatal("expected successful attempt to break no-response failure streak")
	}
}

func TestUpstreamNoResponseFailureStreakSkipsDiagnosticAttempts(t *testing.T) {
	t.Parallel()

	diagnostic := noResponseRequestLog()
	diagnostic.Metadata = store.JSON([]byte(`{"scope":"site_model_test","no_upstream_response":true}`))

	attempts := []store.RequestLog{
		noResponseRequestLog(),
		diagnostic,
		noResponseRequestLog(),
		noResponseRequestLog(),
	}
	if !upstreamNoResponseFailureStreakReached(attempts, 3) {
		t.Fatal("expected diagnostic attempts to be skipped in gateway no-response failure streak")
	}
}

func TestRequestLogNoUpstreamResponseFailureRejectsExplicitUpstreamResponse(t *testing.T) {
	t.Parallel()

	item := noResponseRequestLog()
	item.Metadata = store.JSON([]byte(`{"upstream_status_code":500,"stream_started":false}`))
	if requestLogNoUpstreamResponseFailure(item) {
		t.Fatal("expected upstream status metadata to disqualify no-response failure")
	}
}

func TestRequestLogNoUpstreamResponseFailureRejectsStartedStream(t *testing.T) {
	t.Parallel()

	item := noResponseRequestLog()
	item.Metadata = store.JSON([]byte(`{"upstream_status_code":0,"stream_started":true}`))
	if requestLogNoUpstreamResponseFailure(item) {
		t.Fatal("expected started stream metadata to disqualify no-response failure")
	}
}

func TestShouldTryNextCredentialRetriesOnlyCredentialScopedFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		item gatewayAttemptResult
		want bool
	}{
		{name: "success", item: gatewayAttemptResult{success: true, statusCode: http.StatusUnauthorized}, want: false},
		{name: "unauthorized", item: gatewayAttemptResult{statusCode: http.StatusUnauthorized}, want: true},
		{name: "forbidden", item: gatewayAttemptResult{statusCode: http.StatusForbidden}, want: true},
		{name: "not_found", item: gatewayAttemptResult{statusCode: http.StatusNotFound}, want: true},
		{name: "rate_limited", item: gatewayAttemptResult{statusCode: http.StatusTooManyRequests}, want: true},
		{name: "decrypt_failed", item: gatewayAttemptResult{errorType: "upstream_credential_decrypt_failed"}, want: true},
		{name: "credential_concurrency", item: gatewayAttemptResult{errorType: "credential_concurrency_limited"}, want: true},
		{name: "semantic_rate_limited", item: gatewayAttemptResult{statusCode: http.StatusBadGateway, upstreamStatusCode: http.StatusOK, errorType: "upstream_credential_limited"}, want: true},
		{name: "semantic_credential_invalid", item: gatewayAttemptResult{statusCode: http.StatusBadGateway, upstreamStatusCode: http.StatusOK, errorType: "upstream_credential_invalid"}, want: true},
		{name: "generic_stream_error", item: gatewayAttemptResult{statusCode: http.StatusBadGateway, upstreamStatusCode: http.StatusOK, errorType: "upstream_stream_error"}, want: false},
		{name: "server_error", item: gatewayAttemptResult{statusCode: http.StatusBadGateway}, want: false},
		{name: "bad_request", item: gatewayAttemptResult{statusCode: http.StatusBadRequest}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := shouldTryNextCredential(tc.item); got != tc.want {
				t.Fatalf("shouldTryNextCredential(%#v) = %v, want %v", tc.item, got, tc.want)
			}
		})
	}
}

func TestCooldownInputForFailureClassifiesStreamAndCredentialExhaustion(t *testing.T) {
	t.Parallel()

	candidate := resolverCooldownCandidate("openai")

	streamInput, ok := cooldownInputForFailure(candidate, gatewayAttemptResult{
		statusCode:      499,
		errorType:       "upstream_stream_incomplete",
		responseStarted: true,
	})
	if !ok || streamInput.Scope != "model" || streamInput.Reason != store.CooldownReasonUpstreamStreamUnstable || streamInput.Duration != transientCooldownBaseDuration {
		t.Fatalf("stream failure input = %#v ok=%v, want transient model cooldown", streamInput, ok)
	}
	preOutputInput, ok := cooldownInputForFailure(candidate, gatewayAttemptResult{
		statusCode: http.StatusBadGateway,
		errorType:  "upstream_stream_preoutput_too_large",
	})
	if !ok || preOutputInput.Scope != "model" || preOutputInput.Reason != store.CooldownReasonUpstreamStreamUnstable {
		t.Fatalf("pre-output stream failure input = %#v ok=%v, want transient model cooldown", preOutputInput, ok)
	}

	exhaustedInput, ok := cooldownInputForFailure(candidate, gatewayAttemptResult{
		statusCode: http.StatusBadGateway,
		errorType:  "upstream_credential_unavailable",
	})
	if !ok || exhaustedInput.Scope != "model" || exhaustedInput.Reason != store.CooldownReasonUpstreamCredentialsExhausted || exhaustedInput.Duration != transientCooldownBaseDuration {
		t.Fatalf("credential exhaustion input = %#v ok=%v, want transient model cooldown", exhaustedInput, ok)
	}

	if _, ok := cooldownInputForFailure(candidate, gatewayAttemptResult{
		statusCode: http.StatusServiceUnavailable,
		errorType:  "upstream_concurrency_wait_timeout",
	}); ok {
		t.Fatal("concurrency wait timeout must not trigger a cooldown")
	}
}

func TestCooldownInputForSubscriptionLimit(t *testing.T) {
	t.Parallel()

	credentialID := uuid.New()
	duration := 9*time.Hour + 30*time.Minute
	input, ok := cooldownInputForFailure(resolverCooldownCandidate("openai"), gatewayAttemptResult{
		statusCode:       http.StatusTooManyRequests,
		errorType:        "upstream_subscription_limit_exceeded",
		credentialID:     credentialID,
		cooldownDuration: duration,
		cooldownMetadata: map[string]any{"limit_window": "daily"},
	})
	if !ok || input.Scope != "credential" || input.Reason != store.CooldownReasonUpstreamSubscriptionLimitExceeded || input.Duration != duration {
		t.Fatalf("cooldown input = %#v, %v, want dedicated credential cooldown", input, ok)
	}
	if input.SiteCredentialID == nil || *input.SiteCredentialID != credentialID || input.Metadata["limit_window"] != "daily" {
		t.Fatalf("cooldown identity/metadata = %#v, want credential and daily window", input)
	}
}

func TestEscalateCooldownDurationDoublesPerRecentActivationWithCap(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		base  time.Duration
		count int64
		want  time.Duration
	}{
		{base: transientCooldownBaseDuration, count: 0, want: 30 * time.Second},
		{base: transientCooldownBaseDuration, count: 1, want: time.Minute},
		{base: transientCooldownBaseDuration, count: 2, want: 2 * time.Minute},
		{base: transientCooldownBaseDuration, count: 3, want: 4 * time.Minute},
		{base: transientCooldownBaseDuration, count: 4, want: transientCooldownMaxDuration},
		{base: transientCooldownBaseDuration, count: 20, want: transientCooldownMaxDuration},
		{base: 0, count: 0, want: transientCooldownBaseDuration},
		{base: 2 * time.Minute, count: 2, want: transientCooldownMaxDuration},
	} {
		if got := escalateCooldownDuration(tc.base, tc.count); got != tc.want {
			t.Fatalf("escalateCooldownDuration(%v, %d) = %v, want %v", tc.base, tc.count, got, tc.want)
		}
	}
}

func TestEscalatableModelCooldownExclusions(t *testing.T) {
	t.Parallel()

	modelID := uuid.New()
	credentialID := uuid.New()
	modelInput := func(reason string) routeengine.CooldownInput {
		return routeengine.CooldownInput{Scope: "model", Reason: reason, SiteModelID: &modelID}
	}

	if !escalatableModelCooldown(modelInput("upstream_http_error"), gatewayAttemptResult{}) {
		t.Fatal("generic upstream failure should escalate")
	}
	if !escalatableModelCooldown(modelInput(store.CooldownReasonUpstreamStreamUnstable), gatewayAttemptResult{}) {
		t.Fatal("stream instability should escalate")
	}
	for _, reason := range []string{store.CooldownReasonUpstreamModelNotFound, "upstream_no_response", "codex_model_capacity"} {
		if escalatableModelCooldown(modelInput(reason), gatewayAttemptResult{}) {
			t.Fatalf("reason %q must not escalate", reason)
		}
	}
	if escalatableModelCooldown(modelInput("upstream_http_error"), gatewayAttemptResult{retryAfterSeconds: 30}) {
		t.Fatal("retry-after driven cooldowns must not escalate")
	}
	credentialInput := routeengine.CooldownInput{Scope: "credential", Reason: "upstream_credential_rate_limited", SiteCredentialID: &credentialID}
	if escalatableModelCooldown(credentialInput, gatewayAttemptResult{}) {
		t.Fatal("credential scope must not use the model ladder")
	}
}

func TestStreamFailureStreakRequiresThresholdAndBreaksOnSuccess(t *testing.T) {
	t.Parallel()

	attempts := []store.RequestLog{
		streamFailureRequestLog(),
		streamFailureRequestLog(),
	}
	if streamFailureStreakReached(attempts, 3) {
		t.Fatal("expected two stream failures to stay below cooldown threshold")
	}

	attempts = append(attempts, streamFailureRequestLog())
	if !streamFailureStreakReached(attempts, 3) {
		t.Fatal("expected three stream failures to reach cooldown threshold")
	}

	broken := []store.RequestLog{
		streamFailureRequestLog(),
		successRequestLog(),
		streamFailureRequestLog(),
		streamFailureRequestLog(),
	}
	if streamFailureStreakReached(broken, 3) {
		t.Fatal("expected successful attempt to break stream failure streak")
	}
}

func TestPreOutputLimitCountsTowardStreamFailureStreak(t *testing.T) {
	t.Parallel()

	item := streamFailureRequestLog()
	item.StatusCode = http.StatusBadGateway
	item.ErrorType = sql.NullString{String: "upstream_stream_preoutput_too_large", Valid: true}
	item.Metadata = store.JSON([]byte(`{"stream_started":false}`))
	if !requestLogStreamFailure(item) {
		t.Fatal("pre-output resource limit must count as an upstream stream failure")
	}
}

func TestClearCooldownAfterRecoveryOnlyForCoolingCandidates(t *testing.T) {
	t.Parallel()

	updates := 0
	db := gatewayOfflineGorm(t)
	if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
		updates++
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace update callback: %v", err)
	}
	handler := Handler{
		router: routeengine.NewService(gatewayStoreWithGorm(t, db)),
		logger: gatewayDiscardLogger(),
	}
	candidate := resolverCooldownCandidate("openai")

	handler.clearCooldownAfterRecovery(context.Background(), candidate)
	if updates != 0 {
		t.Fatalf("updates = %d, want no cooldown clear for healthy candidate", updates)
	}

	candidate.Cooling = true
	handler.clearCooldownAfterRecovery(context.Background(), candidate)
	if updates != 1 {
		t.Fatalf("updates = %d, want one cooldown clear for recovered cooling candidate", updates)
	}

	breakerCandidate := resolverCooldownCandidate("openai")
	breakerCandidate.Cooling = true
	breakerCandidate.CoolingReason = store.CooldownReasonUpstreamSiteBreaker
	handler.clearCooldownAfterRecovery(context.Background(), breakerCandidate)
	if updates != 2 {
		t.Fatalf("updates = %d, want exactly one more clear (the site-level breaker) for a candidate demoted by it", updates)
	}
}

func streamFailureRequestLog() store.RequestLog {
	return store.RequestLog{
		StatusCode: 499,
		ErrorType:  sql.NullString{String: "upstream_stream_incomplete", Valid: true},
		Metadata:   store.JSON([]byte(`{"stream_started":true}`)),
	}
}

func noResponseRequestLog() store.RequestLog {
	return store.RequestLog{
		StatusCode: http.StatusBadGateway,
		ErrorType:  sql.NullString{String: "upstream_timeout", Valid: true},
		Metadata:   store.JSON([]byte(`{"no_upstream_response":true}`)),
	}
}

func successRequestLog() store.RequestLog {
	return store.RequestLog{
		StatusCode: http.StatusOK,
		Success:    true,
		Metadata:   store.JSON([]byte(`{}`)),
	}
}

func abandonedRequestLog(latencyMS int64, metadata string) store.RequestLog {
	return store.RequestLog{
		StatusCode: 499,
		ErrorType:  sql.NullString{String: "downstream_client_cancelled", Valid: true},
		LatencyMS:  sql.NullInt64{Int64: latencyMS, Valid: true},
		Metadata:   store.JSON([]byte(metadata)),
	}
}

func TestClientAbandonedWhileWaitingNeedsSilentUpstreamAndLongWait(t *testing.T) {
	t.Parallel()

	base := gatewayAttemptResult{errorType: "downstream_client_cancelled", statusCode: 499, latencyMS: 29_600}
	if !clientAbandonedWhileWaiting(base) {
		t.Fatal("a 29.6s hang-up before any upstream answer should count")
	}
	for name, mutate := range map[string]func(*gatewayAttemptResult){
		"short wait":        func(r *gatewayAttemptResult) { r.latencyMS = 2_000 },
		"upstream answered": func(r *gatewayAttemptResult) { r.upstreamStatusCode = 200 },
		"stream started":    func(r *gatewayAttemptResult) { r.responseStarted = true },
		"other error":       func(r *gatewayAttemptResult) { r.errorType = "upstream_timeout" },
		"success":           func(r *gatewayAttemptResult) { r.success = true },
	} {
		result := base
		mutate(&result)
		if clientAbandonedWhileWaiting(result) {
			t.Fatalf("%s: must not count as an abandoned slow upstream", name)
		}
	}
}

func TestClientAbandonStreakNeedsThreeConsecutiveHangUps(t *testing.T) {
	t.Parallel()

	slow := abandonedRequestLog(29_500, `{"upstream_status_code":0}`)
	if failureStreakReached([]store.RequestLog{slow, slow}, clientAbandonCooldownThreshold, requestLogClientAbandoned) {
		t.Fatal("two hang-ups stay below the threshold")
	}
	if !failureStreakReached([]store.RequestLog{slow, slow, slow}, clientAbandonCooldownThreshold, requestLogClientAbandoned) {
		t.Fatal("three consecutive hang-ups should reach the threshold")
	}
	if failureStreakReached([]store.RequestLog{slow, successRequestLog(), slow, slow}, clientAbandonCooldownThreshold, requestLogClientAbandoned) {
		t.Fatal("a success in between must break the streak")
	}
	fast := abandonedRequestLog(1_200, `{"upstream_status_code":0}`)
	started := abandonedRequestLog(29_500, `{"upstream_status_code":200,"stream_started":true}`)
	if failureStreakReached([]store.RequestLog{slow, fast, slow}, clientAbandonCooldownThreshold, requestLogClientAbandoned) ||
		failureStreakReached([]store.RequestLog{slow, started, slow}, clientAbandonCooldownThreshold, requestLogClientAbandoned) {
		t.Fatal("quick cancels and cancels after output started are user actions, not latency")
	}
}

func TestTransientModelCooldownDurationClampsRetryAfter(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		retryAfter int64
		want       time.Duration
	}{
		{retryAfter: 0, want: transientCooldownBaseDuration},
		{retryAfter: -5, want: transientCooldownBaseDuration},
		{retryAfter: 2, want: 5 * time.Second},
		{retryAfter: 90, want: 90 * time.Second},
		{retryAfter: 341, want: transientCooldownMaxDuration},
	} {
		if got := transientModelCooldownDuration(tc.retryAfter); got != tc.want {
			t.Fatalf("transientModelCooldownDuration(%d) = %s, want %s", tc.retryAfter, got, tc.want)
		}
	}

	candidate := resolverCooldownCandidate("openai")
	input, ok := cooldownInputForFailure(candidate, gatewayAttemptResult{
		statusCode:        http.StatusBadGateway,
		errorType:         "upstream_response_failed",
		retryAfterSeconds: 90,
	})
	if !ok || input.Scope != "model" || input.Duration != 90*time.Second {
		t.Fatalf("model cooldown input = %#v ok=%v, want 90s model cooldown", input, ok)
	}
	if escalatableModelCooldown(input, gatewayAttemptResult{retryAfterSeconds: 90}) {
		t.Fatal("retry-after model cooldown must not escalate")
	}
}

func TestCooldownAfterFailurePersistsCooldownAndSiteBreakerWithCanceledContext(t *testing.T) {
	t.Parallel()

	var created []store.RouteCooldown
	var streakQueries int
	var escalationQueries int
	db := softMappingGorm(t)
	if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		if tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			_ = tx.AddError(tx.Statement.Context.Err())
			return
		}
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.RequestLog:
			streakQueries++
			*dest = []store.RequestLog{
				streamFailureRequestLog(),
				streamFailureRequestLog(),
				streamFailureRequestLog(),
			}
			tx.Statement.RowsAffected = int64(len(*dest))
		case *int64:
			escalationQueries++
			*dest = 0
			tx.Statement.RowsAffected = 1
		}
	}); err != nil {
		t.Fatalf("replace query callback: %v", err)
	}
	if err := db.Callback().Create().Replace("gorm:create", func(tx *gorm.DB) {
		if tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			_ = tx.AddError(tx.Statement.Context.Err())
			return
		}
		if item, ok := tx.Statement.Dest.(*store.RouteCooldown); ok {
			created = append(created, *item)
		}
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace create callback: %v", err)
	}
	if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
		if tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			_ = tx.AddError(tx.Statement.Context.Err())
			return
		}
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace update callback: %v", err)
	}

	st := gatewayStoreWithGorm(t, db)
	handler := Handler{
		db:          st,
		router:      routeengine.NewService(st),
		logger:      gatewayDiscardLogger(),
		breaker:     newSiteBreakers(),
		modelsCache: newModelsCache(),
	}
	candidate := resolverCooldownCandidate("openai")
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	result := gatewayAttemptResult{
		statusCode:      499,
		errorType:       "upstream_stream_error",
		responseStarted: true,
		downstreamPath:  gatewayEndpointResponses,
	}
	for i := 0; i < siteBreakerMinSamples; i++ {
		handler.cooldownAfterFailure(canceledCtx, candidate, result)
	}

	if streakQueries != siteBreakerMinSamples {
		t.Fatalf("streakQueries = %d, want %d", streakQueries, siteBreakerMinSamples)
	}
	if escalationQueries != siteBreakerMinSamples {
		t.Fatalf("escalationQueries = %d, want %d", escalationQueries, siteBreakerMinSamples)
	}
	modelCooldowns := 0
	siteBreakerCooldowns := 0
	for _, item := range created {
		if item.Scope == "model" && item.Reason == store.CooldownReasonUpstreamStreamUnstable {
			modelCooldowns++
		}
		if item.Scope == "site" && item.Reason == store.CooldownReasonUpstreamSiteBreaker {
			siteBreakerCooldowns++
		}
	}
	if modelCooldowns != siteBreakerMinSamples {
		t.Fatalf("modelCooldowns = %d, want %d", modelCooldowns, siteBreakerMinSamples)
	}
	if siteBreakerCooldowns != 1 {
		t.Fatalf("siteBreakerCooldowns = %d, want 1", siteBreakerCooldowns)
	}
}

func TestClearCooldownAfterRecoveryClearsWithCanceledContext(t *testing.T) {
	t.Parallel()

	updates := 0
	db := gatewayOfflineGorm(t)
	if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
		if tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			_ = tx.AddError(tx.Statement.Context.Err())
			return
		}
		updates++
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace update callback: %v", err)
	}
	handler := Handler{
		router:      routeengine.NewService(gatewayStoreWithGorm(t, db)),
		logger:      gatewayDiscardLogger(),
		modelsCache: newModelsCache(),
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	modelCandidate := resolverCooldownCandidate("openai")
	modelCandidate.Cooling = true
	handler.clearCooldownAfterRecovery(canceledCtx, modelCandidate)

	breakerCandidate := resolverCooldownCandidate("openai")
	breakerCandidate.Cooling = true
	breakerCandidate.CoolingReason = store.CooldownReasonUpstreamSiteBreaker
	handler.clearCooldownAfterRecovery(canceledCtx, breakerCandidate)

	if updates != 2 {
		t.Fatalf("updates = %d, want 2 cleared cooldowns under canceled context", updates)
	}
}
