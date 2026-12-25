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

func countActivationsSince(t *testing.T, handler Handler, activations ...time.Time) {
	t.Helper()

	gatewayReplaceQueryCallback(t, handler.db.DB(), func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*int64)
		if !ok {
			return
		}
		tx.Statement.Build("WHERE")
		var since time.Time
		for _, value := range tx.Statement.Vars {
			if at, ok := value.(time.Time); ok {
				since = at
			}
		}
		*dest = 0
		tx.Statement.RowsAffected = 1
		for _, at := range activations {
			if !at.Before(since) {
				*dest++
			}
		}
	})
}

func captureCooldowns(t *testing.T, handler Handler) *[]store.RouteCooldown {
	t.Helper()

	created := &[]store.RouteCooldown{}
	if err := handler.db.DB().Callback().Create().Replace("gorm:create", func(tx *gorm.DB) {
		if item, ok := tx.Statement.Dest.(*store.RouteCooldown); ok {
			*created = append(*created, *item)
		}
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace create callback: %v", err)
	}
	if err := handler.db.DB().Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace update callback: %v", err)
	}
	return created
}

func assertCooldownLength(t *testing.T, item store.RouteCooldown, want time.Duration) {
	t.Helper()

	if got := time.Until(item.ActiveUntil); got > want || got < want-time.Second {
		t.Fatalf("cooldown %s lasts %v, want %v", item.Reason, got, want)
	}
}

func lowestJitter() float64 { return 0 }

func TestEscalationStartsOverAfterSuccess(t *testing.T) {
	handler := newSoftMappingHandler(t, &softMappingHarness{})
	earlier := time.Now().Add(-time.Minute)
	countActivationsSince(t, handler, earlier, earlier)
	candidate := resolverCooldownCandidate("openai")
	keyID := uuid.New()
	modelID := candidate.Model.SiteModelID
	model := routeengine.CooldownInput{SiteID: candidate.Site.ID, SiteModelID: &modelID, Scope: "model", Reason: "upstream_transient_error", Duration: transientCooldownBaseDuration}
	unauthorized := routeengine.CooldownInput{SiteID: candidate.Site.ID, SiteCredentialID: &keyID, Scope: "credential", Reason: store.CooldownReasonUpstreamCredentialUnauthorized, Duration: credentialUnauthorizedCooldownDuration}
	escalate := func(input routeengine.CooldownInput) time.Duration {
		return handler.escalatedCooldownDuration(context.Background(), candidate, input, gatewayAttemptResult{})
	}

	if got := escalate(model); got != 2*time.Minute {
		t.Fatalf("without success = %v, want 2m", got)
	}
	if got := escalate(unauthorized); got != credentialUnauthorizedRepeatCooldownDuration {
		t.Fatalf("repeat 401 without success = %v", got)
	}
	handler.successes.record(modelID, keyID)
	if got := escalate(model); got != transientCooldownBaseDuration {
		t.Fatalf("after success = %v, want base", got)
	}
	if got := escalate(unauthorized); got != credentialUnauthorizedCooldownDuration {
		t.Fatalf("401 after success = %v, want first duration", got)
	}
}

func TestSuccessIsRecordedForSiteModelAndKey(t *testing.T) {
	for name, reply := range map[string][]attemptReply{
		"first try":      {{body: attemptChatOK}},
		"in-place retry": {failing(500, attemptServerError), {body: attemptChatOK}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, chatSite("a", reply...))
			if recorder := f.chat(attemptChatBody); recorder.Code != http.StatusOK {
				t.Fatalf("status = %d", recorder.Code)
			}
			if len(f.handler.successes.siteModels) != 1 || len(f.handler.successes.credentials) != 1 {
				t.Fatalf("successes = %v %v", f.handler.successes.siteModels, f.handler.successes.credentials)
			}
		})
	}
}

func TestSuccessHistoryAndJitterTolerateEmptyHandler(t *testing.T) {
	t.Parallel()

	handler := Handler{}
	id := uuid.New()
	handler.successes.record(id, id)
	if !handler.successes.siteModel(id).IsZero() || !handler.successes.credential(id).IsZero() {
		t.Fatal("nil history must be empty")
	}
	if got := handler.jitter.apply(time.Minute); got != time.Minute {
		t.Fatalf("nil jitter = %v", got)
	}
}

func TestCooldownJitterRange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		random float64
		want   time.Duration
	}{{0, 80 * time.Second}, {0.5, 100 * time.Second}, {1, 120 * time.Second}} {
		jitter := &cooldownJitter{random: func() float64 { return tc.random }}
		if got := jitter.apply(100 * time.Second); got != tc.want {
			t.Fatalf("random %v = %v, want %v", tc.random, got, tc.want)
		}
	}
}

func TestOnlyUpstreamTimesAreExact(t *testing.T) {
	t.Parallel()

	limited := `{"error":{"message":"rate limit","type":"rate_limit_error"}}`
	for _, tc := range []struct {
		name       string
		siteType   string
		status     int
		retryAfter int64
		body       string
		exact      bool
	}{
		{"default rate limit", "openai", 429, 0, limited, false},
		{"rate limit with retry after", "openai", 429, 20, limited, true},
		{"server error", "openai", 500, 0, `{}`, false},
		{"default insufficient balance", "openai", 429, 0, `{"error":{"message":"insufficient balance","code":"insufficient_balance"}}`, false},
		{"codex usage without reset", "codex", 429, 0, `{"error":{"type":"usage_limit_reached"}}`, false},
		{"codex usage with reset", "codex", 429, 0, `{"error":{"type":"usage_limit_reached","resets_in_seconds":600}}`, true},
		{"codex capacity", "codex", 429, 0, `{"error":{"message":"selected model is at capacity"}}`, false},
		{"opencode without retry after", "opencode_go", 429, 0, `{"error":{"type":"GoUsageLimitError"}}`, false},
		{"opencode with retry after", "opencode_go", 429, 900, `{"error":{"type":"GoUsageLimitError"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := resolverCooldownCandidate(tc.siteType)
			result := gatewayAttemptResult{statusCode: tc.status, upstreamStatusCode: tc.status, retryAfterSeconds: tc.retryAfter, errorType: "upstream_status", credentialID: uuid.New()}
			result = classifyGatewayUpstreamError(candidate, result, []byte(tc.body), time.Now())
			verdict := failureVerdictFor(candidate, result)
			if !verdict.HasCooldown || verdict.Exact != tc.exact {
				t.Fatalf("verdict = %#v, want exact %v", verdict, tc.exact)
			}
		})
	}
}

func TestCooldownWritesJitterOnlyDefaultDurations(t *testing.T) {
	handler := newSoftMappingHandler(t, &softMappingHarness{})
	created := captureCooldowns(t, handler)
	handler.jitter.random = lowestJitter
	candidate := resolverCooldownCandidate("openai")
	result := gatewayAttemptResult{statusCode: 429, upstreamStatusCode: 429, credentialID: uuid.New()}

	handler.cooldownAfterFailure(context.Background(), candidate, result)
	result.retryAfterSeconds = 60
	handler.cooldownAfterFailure(context.Background(), candidate, result)

	if len(*created) != 2 {
		t.Fatalf("cooldowns = %d, want 2", len(*created))
	}
	assertCooldownLength(t, (*created)[0], transientCooldownBaseDuration*4/5)
	assertCooldownLength(t, (*created)[1], time.Minute)
}

func TestClientAbandonCooldownIsJittered(t *testing.T) {
	handler := newSoftMappingHandler(t, &softMappingHarness{})
	gatewayReplaceQueryCallback(t, handler.db.DB(), func(tx *gorm.DB) {
		if dest, ok := tx.Statement.Dest.(*[]store.RequestLog); ok {
			for range clientAbandonCooldownThreshold {
				*dest = append(*dest, store.RequestLog{ErrorType: sql.NullString{String: "downstream_client_cancelled", Valid: true}})
			}
		}
	})
	created := captureCooldowns(t, handler)
	handler.jitter.random = lowestJitter

	handler.cooldownAfterClientAbandon(context.Background(), resolverCooldownCandidate("openai"), gatewayAttemptResult{errorType: "downstream_client_cancelled", latencyMS: clientAbandonMinWait.Milliseconds()})

	if len(*created) != 1 {
		t.Fatalf("cooldowns = %d, want 1", len(*created))
	}
	assertCooldownLength(t, (*created)[0], clientAbandonCooldownDuration*4/5)
}

func TestQuotaProbeCooldownIsNotJittered(t *testing.T) {
	handler := newSoftMappingHandler(t, &softMappingHarness{})
	created := captureCooldowns(t, handler)
	handler.jitter.random = lowestJitter

	handler.activateQuotaExhaustedCooldown(context.Background(), uuid.New(), quotaExhaustedAccount{CredentialID: uuid.New(), ResetAt: time.Now().Add(time.Hour)})

	if len(*created) != 1 {
		t.Fatalf("cooldowns = %d, want 1", len(*created))
	}
	assertCooldownLength(t, (*created)[0], time.Hour)
}

func TestSiteBreakerOpenTimeMatchesJitteredDuration(t *testing.T) {
	t.Parallel()

	now := time.Now()
	breaker := newSiteBreakers()
	breaker.now = func() time.Time { return now }
	breaker.jitter = &cooldownJitter{random: lowestJitter}
	siteID := uuid.New()
	for range siteBreakerMinSamples {
		opening, opened := breaker.recordFailure(siteID)
		if !opened {
			continue
		}
		if opening.Duration != siteBreakerBaseOpen*4/5 || breaker.sites[siteID].openUntil.Sub(now) != opening.Duration {
			t.Fatalf("opening = %v, open until %v", opening.Duration, breaker.sites[siteID].openUntil.Sub(now))
		}
		return
	}
	t.Fatal("breaker did not open")
}
