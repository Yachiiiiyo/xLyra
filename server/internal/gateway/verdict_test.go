package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
	"xlyra/server/internal/upstream"
)

func TestFailureVerdictForTable(t *testing.T) {
	t.Parallel()

	const (
		none    = verdictScopeNone
		request = verdictScopeRequest
		keyed   = verdictScopeCredentialModel
		key     = verdictScopeCredential
		model   = verdictScopeSiteModel
	)
	status := func(code int) gatewayAttemptResult {
		return gatewayAttemptResult{statusCode: code, upstreamStatusCode: code, errorType: "upstream_http_error"}
	}
	typed := func(code int, errorType string) gatewayAttemptResult {
		return gatewayAttemptResult{statusCode: code, errorType: errorType}
	}
	cases := []struct {
		name                                        string
		result                                      gatewayAttemptResult
		scope                                       verdictScope
		next, transient, retry, breaker, hasCooling bool
	}{
		{name: "success", result: gatewayAttemptResult{success: true, statusCode: 200}, scope: none},
		{name: "unauthorized", result: status(401), scope: key, next: true, hasCooling: true},
		{name: "credential invalid", result: typed(502, "upstream_credential_invalid"), scope: key, next: true, hasCooling: true},
		{name: "decrypt failed", result: typed(502, "upstream_credential_decrypt_failed"), scope: key, next: true, hasCooling: true},
		{name: "credential limited", result: gatewayAttemptResult{statusCode: 403, errorType: "upstream_credential_limited", cooldownReason: store.CooldownReasonUpstreamInsufficientBalance, cooldownDuration: time.Hour}, scope: key, next: true, hasCooling: true},
		{name: "subscription", result: typed(429, "upstream_subscription_limit_exceeded"), scope: key, next: true, hasCooling: true},
		{name: "opencode usage", result: typed(429, "opencode_go_usage_limit"), scope: key, next: true, hasCooling: true},
		{name: "forbidden", result: status(403), scope: keyed, next: true, hasCooling: true},
		{name: "rate limit without a named owner", result: status(429), scope: keyed, next: true, hasCooling: true},
		{name: "model missing", result: status(404), scope: model, next: true, hasCooling: true},
		{name: "server error", result: status(500), scope: model, transient: true, retry: true, breaker: true, hasCooling: true},
		{name: "overloaded", result: typed(408, upstreamTransientErrorType), scope: model, transient: true, retry: true, breaker: true, hasCooling: true},
		{name: "timeout", result: typed(502, "upstream_timeout"), scope: model, breaker: true, hasCooling: true},
		{name: "connection failure", result: typed(502, "upstream_transport_error"), scope: model, transient: true, breaker: true, hasCooling: true},
		{name: "stream broken", result: typed(502, "upstream_stream_eof"), scope: model, breaker: true, hasCooling: true},
		{name: "first output timeout", result: typed(502, upstreamFirstOutputTimeoutErrorType), scope: model, breaker: true, hasCooling: true},
		{name: "transform failed", result: typed(502, "upstream_response_transform_failed"), scope: model, hasCooling: true},
		{name: "credential unavailable", result: typed(502, "upstream_credential_unavailable"), scope: model, hasCooling: true},
		{name: "bad request", result: status(400), scope: request},
		{name: "too large", result: status(413), scope: request},
		{name: "unprocessable", result: status(422), scope: request},
		{name: "site concurrency", result: typed(503, "site_concurrency_limited"), scope: none},
		{name: "model concurrency", result: typed(503, "model_concurrency_limited"), scope: none},
		{name: "key concurrency", result: typed(503, "credential_concurrency_limited"), scope: none, next: true},
		{name: "concurrency wait timeout", result: typed(503, "upstream_concurrency_wait_timeout"), scope: none},
		{name: "client cancelled", result: typed(499, "downstream_client_cancelled"), scope: none},
	}
	candidate := resolverCooldownCandidate("openai")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.result
			result.credentialID = uuid.New()
			got := failureVerdictFor(candidate, result)
			if got.Scope != tc.scope || got.NextKey != tc.next || got.Transient != tc.transient || got.RetryInPlace != tc.retry || got.Breaker != tc.breaker || got.HasCooldown != tc.hasCooling {
				t.Fatalf("verdict = %+v", got)
			}
		})
	}
}

func TestRateLimitScope(t *testing.T) {
	t.Parallel()

	candidate := resolverCooldownCandidate("openai")
	candidate.Model.UpstreamName = "vendor-large"
	cases := []struct {
		name    string
		site    string
		failure upstream.Failure
		key     bool
	}{
		{name: "plain", failure: upstream.Failure{Message: "slow down", Type: "rate_limit_error"}},
		{name: "scope field", failure: upstream.Failure{Scope: "Organization"}, key: true},
		{name: "unrelated scope field", failure: upstream.Failure{Scope: "model"}},
		{name: "quota code", failure: upstream.Failure{Code: "insufficient_quota"}, key: true},
		{name: "api key message", failure: upstream.Failure{Message: "API key rate limit exceeded"}, key: true},
		{name: "account message", failure: upstream.Failure{Message: "账号额度已用完"}, key: true},
		{name: "names the word model", failure: upstream.Failure{Message: "account limit reached for this model"}},
		{name: "names the upstream model", failure: upstream.Failure{Code: "insufficient_quota", Message: "quota exhausted for vendor-large"}},
		{name: "plugin verdict", failure: upstream.Failure{FromPlugin: true}, key: true},
		{name: "codex site", site: "codex", failure: upstream.Failure{Message: "slow down"}, key: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := candidate
			if tc.site != "" {
				item.Site.SiteType = tc.site
			}
			input, ok := cooldownInputForFailure(item, gatewayAttemptResult{statusCode: 429, upstreamStatusCode: 429, errorType: "upstream_credential_limited", credentialID: uuid.New(), upstreamFailure: tc.failure})
			if !ok || input.SiteCredentialID == nil || (input.SiteModelID == nil) != tc.key {
				t.Fatalf("input = %#v ok=%v, want credential wide %v", input, ok, tc.key)
			}
		})
	}
}

func TestGoogleGenericRateLimitUsesHalfOpenModelCooldown(t *testing.T) {
	t.Parallel()

	candidate := resolverCooldownCandidate("google_gemini")
	generic := gatewayAttemptResult{
		statusCode:         http.StatusTooManyRequests,
		upstreamStatusCode: http.StatusTooManyRequests,
		errorType:          "upstream_credential_limited",
		credentialID:       uuid.New(),
		upstreamFailure: upstream.Failure{
			Class:      upstream.FailureLimited,
			StatusCode: http.StatusTooManyRequests,
			Message:    "Resource exhausted. Please try again later.",
		},
	}
	verdict := failureVerdictFor(candidate, generic)
	if verdict.Scope != verdictScopeSiteModel || !verdict.NextKey || !verdict.Transient || verdict.RetryInPlace || verdict.Breaker || !verdict.HasCooldown {
		t.Fatalf("generic google 429 verdict = %+v", verdict)
	}
	if verdict.Cooldown.SiteCredentialID != nil || verdict.Cooldown.SiteModelID == nil {
		t.Fatalf("generic google 429 cooldown must be model-scoped without credential id: %#v", verdict.Cooldown)
	}
	if verdict.Cooldown.Reason != store.CooldownReasonGoogleRateLimited || verdict.Cooldown.Duration != 15*time.Second {
		t.Fatalf("generic google 429 cooldown = %#v, want reason=%s duration=15s", verdict.Cooldown, store.CooldownReasonGoogleRateLimited)
	}
	if escalatableModelCooldown(verdict.Cooldown, generic) {
		t.Fatal("google_rate_limited cooldown must be excluded from escalation")
	}

	handler := newSoftMappingHandler(t, &softMappingHarness{})
	modelID := candidate.Model.SiteModelID
	widened := handler.widenRateLimitCooldown(context.Background(), routeengine.CooldownInput{
		SiteID:      candidate.Site.ID,
		SiteModelID: &modelID,
		Reason:      store.CooldownReasonGoogleRateLimited,
	})
	if widened.SiteModelID == nil || widened.SiteCredentialID != nil {
		t.Fatalf("google_rate_limited cooldown must never widen to credential: %#v", widened)
	}

	accountQuota := generic
	accountQuota.upstreamFailure = upstream.Failure{
		Class:      upstream.FailureLimited,
		StatusCode: http.StatusTooManyRequests,
		Message:    "You exceeded your current quota, please check your plan and billing details.",
	}
	accountVerdict := failureVerdictFor(candidate, accountQuota)
	if accountVerdict.Scope != verdictScopeCredential || accountVerdict.Cooldown.SiteCredentialID == nil || accountVerdict.Cooldown.SiteModelID != nil {
		t.Fatalf("google account quota verdict = %+v, want credential-wide cooldown", accountVerdict)
	}
}

func TestWidenRateLimitCooldown(t *testing.T) {
	t.Parallel()

	siteID, modelID, otherModelID, keyID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	row := func(model uuid.UUID, source, reason string) store.RouteCooldown {
		return store.RouteCooldown{SiteID: siteID, SiteModelID: uuid.NullUUID{UUID: model, Valid: true}, SiteCredentialID: uuid.NullUUID{UUID: keyID, Valid: true}, Source: source, Reason: reason, ActiveUntil: time.Now().Add(time.Minute)}
	}
	limited := store.CooldownReasonUpstreamCredentialLimited
	expired := row(otherModelID, "gateway", limited)
	expired.ActiveUntil = time.Now().Add(-time.Minute)
	cases := []struct {
		name  string
		rows  []store.RouteCooldown
		err   error
		widen bool
	}{
		{name: "none"},
		{name: "another model", rows: []store.RouteCooldown{row(otherModelID, "gateway", cooldownReasonCredentialRateLimited)}, widen: true},
		{name: "same model", rows: []store.RouteCooldown{row(modelID, "gateway", limited)}},
		{name: "manual", rows: []store.RouteCooldown{row(otherModelID, "manual", limited)}},
		{name: "forbidden", rows: []store.RouteCooldown{row(otherModelID, "gateway", cooldownReasonCredentialForbidden)}},
		{name: "expired", rows: []store.RouteCooldown{expired}},
		{name: "query failure", rows: []store.RouteCooldown{row(otherModelID, "gateway", limited)}, err: errors.New("boom")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := newSoftMappingHandler(t, &softMappingHarness{})
			gatewayReplaceQueryCallback(t, handler.db.DB(), func(tx *gorm.DB) {
				if tc.err != nil {
					_ = tx.AddError(tc.err)
					return
				}
				if dest, ok := tx.Statement.Dest.(*[]store.RouteCooldown); ok {
					*dest = tc.rows
				}
			})
			model := modelID
			got := handler.widenRateLimitCooldown(context.Background(), routeengine.CooldownInput{SiteID: siteID, SiteModelID: &model, SiteCredentialID: &keyID, Reason: limited})
			if (got.SiteModelID == nil) != tc.widen {
				t.Fatalf("SiteModelID = %v, want widened %v", got.SiteModelID, tc.widen)
			}
		})
	}
}

const attemptForbidden = `{"error":{"message":"not permitted","type":"permission_error"}}`

func keyedSite(slug string, keys []string, replies ...attemptReply) attemptSite {
	site := chatSite(slug, replies...)
	site.extraKeys = keys
	return site
}

func countEvents(events []string, prefix string) int {
	count := 0
	for _, event := range events {
		if strings.HasPrefix(event, prefix) {
			count++
		}
	}
	return count
}

func assertCooldowns(t *testing.T, f *attemptFixture, want ...string) {
	t.Helper()

	var got []string
	for _, event := range f.events() {
		if rest, ok := strings.CutPrefix(event, "cooldown "); ok {
			site, _, _ := strings.Cut(rest, " ")
			_, reason, _ := strings.Cut(rest, "reason=")
			reason, _, _ = strings.Cut(reason, " ")
			got = append(got, site+" "+reason)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("cooldowns = %v, want %v\ntrace: %q", got, want, f.events())
	}
}

func TestForbiddenCooldownIsHeldPerRequest(t *testing.T) {
	t.Parallel()

	forbidden := failing(403, attemptForbidden)
	ok := attemptReply{body: attemptChatOK}
	cases := []struct {
		name  string
		keys  []string
		first []attemptReply
		calls int
		want  []string
	}{
		{name: "every key forbidden", keys: []string{"", ""}, first: []attemptReply{forbidden}, calls: 3},
		{name: "third key succeeds", keys: []string{"", ""}, first: []attemptReply{forbidden, forbidden, ok}, calls: 3, want: []string{"a upstream_credential_forbidden", "a upstream_credential_forbidden"}},
		{name: "third key fails on the model", keys: []string{"", ""}, first: []attemptReply{forbidden, forbidden, failing(500, attemptServerError)}, calls: 4, want: []string{"a upstream_http_error"}},
		{name: "second key succeeds", keys: []string{""}, first: []attemptReply{forbidden, ok}, calls: 2, want: []string{"a upstream_credential_forbidden"}},
		{name: "second key fails on the model", keys: []string{""}, first: []attemptReply{forbidden, failing(500, attemptServerError)}, calls: 3, want: []string{"a upstream_credential_forbidden", "a upstream_http_error"}},
		{name: "second key cannot be decrypted", keys: []string{"broken"}, first: []attemptReply{forbidden}, calls: 1, want: []string{"a upstream_credential_forbidden", "a upstream_credential_decrypt_failed"}},
		{name: "single key", first: []attemptReply{forbidden}, calls: 1, want: []string{"a upstream_credential_forbidden"}},
		{name: "only the last key forbidden", keys: []string{""}, first: []attemptReply{rateLimited("60"), forbidden}, calls: 2, want: []string{"a upstream_credential_limited", "a upstream_credential_forbidden"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttemptFixture(t, keyedSite("a", tc.keys, tc.first...), chatSite("b", ok))
			f.chat(attemptChatBody)

			if got := countEvents(f.events(), "call a "); got != tc.calls {
				t.Errorf("calls = %d, want %d: %q", got, tc.calls, f.events())
			}
			assertCooldowns(t, f, tc.want...)
		})
	}
	t.Run("streaming", func(t *testing.T) {
		f := newAttemptFixture(t, keyedSite("a", []string{"", ""}, forbidden), chatSite("b", chatStreamOK("fine")))
		recorder := f.chat(attemptChatStream)

		if !strings.Contains(recorder.Body.String(), "fine") || countEvents(f.events(), "call a ") != 3 {
			t.Errorf("body=%s trace=%q", recorder.Body.String(), f.events())
		}
		assertCooldowns(t, f)
	})
	t.Run("client cancels on the second key", func(t *testing.T) {
		f := newAttemptFixture(t, keyedSite("a", []string{"", ""}, forbidden, attemptReply{hang: true}), chatSite("b", ok))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-f.arrived
			cancel()
		}()
		f.handler.ChatCompletions(httptest.NewRecorder(), f.request(ctx, gatewayEndpointChatCompletions, "application/json", attemptChatBody))

		if countEvents(f.events(), "call ") != 2 {
			t.Errorf("trace = %q", f.events())
		}
		assertCooldowns(t, f, "a upstream_credential_forbidden")
	})
}

func TestKeyLoopCooldownIsWrittenOnce(t *testing.T) {
	t.Parallel()

	for name, reply := range map[string]attemptReply{"forbidden": failing(403, attemptForbidden), "rate limited": rateLimited("60")} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, keyedSite("a", []string{""}, reply))
			plan, err := f.handler.router.Plan(context.Background(), routeengine.CandidateQuery{ModelKey: "m-a", EndpointType: "openai"})
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			ctx := withFailoverDeadline(context.Background(), time.Now().Add(-time.Second))
			request := gatewayRequest{DownstreamPath: gatewayEndpointChatCompletions, RequestedModel: "m-a", Payload: map[string]any{"model": "m-a", "messages": []any{}}}
			result := f.handler.forwardGatewayRequest(ctx, httptest.NewRecorder(), "req-once", 1, f.harness.apiKey.ID, plan.CanonicalModel.ID, plan.Selected, request, nil, openAIChatProtocolAdapter{})
			f.handler.cooldownAfterFailure(ctx, plan.Selected, result)

			if !result.cooldownSettled || result.statusCode == http.StatusOK || countEvents(f.events(), "call ") != 1 || countEvents(f.events(), "cooldown ") != 1 {
				t.Errorf("settled=%v trace=%q", result.cooldownSettled, f.events())
			}
		})
	}
}

func TestRunAttemptLoopStopsWhenCancelledDuringAttempt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	runs := 0
	outcome := Handler{}.runAttemptLoop(ctx, attemptLoop{
		candidates: make([]routeengine.Candidate, 3),
		run: func(routeengine.Candidate, int, int) candidateRun {
			runs++
			cancel()
			return candidateRun{result: gatewayAttemptResult{statusCode: http.StatusBadGateway, errorType: "upstream_http_error"}}
		},
	})
	if runs != 1 || outcome.end != attemptsCancelled {
		t.Fatalf("runs=%d end=%d", runs, outcome.end)
	}
}
