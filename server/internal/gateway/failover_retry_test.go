package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

const attemptOverloaded = `{"error":{"message":"upstream exploded","type":"server_error"},"retry_after_seconds":6}`

func callSites(f *attemptFixture) []string {
	sites := []string{}
	for _, call := range f.events() {
		if len(call) > 6 && call[:5] == "call " {
			sites = append(sites, call[5:6])
		}
	}
	return sites
}

func assertWaits(t *testing.T, f *attemptFixture, want ...time.Duration) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()
	ok := len(f.waits) == len(want)
	for index := 0; ok && index < len(want); index++ {
		limit := want[index] + time.Second
		if want[index] == inPlaceRetryDelay {
			limit = want[index] + inPlaceRetryJitter
		}
		ok = f.waits[index] >= want[index] && f.waits[index] < limit
	}
	if !ok {
		t.Errorf("waits = %v, want about %v", f.waits, want)
	}
}

func TestInPlaceRetrySuccessWritesNoCooldown(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError), attemptReply{body: attemptChatOK}), chatSite("b"))
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	assertWaits(t, f, inPlaceRetryDelay)
	assertCooldowns(t, f)
	if got := callSites(f); !slices.Equal(got, []string{"a", "a"}) {
		t.Errorf("calls = %v", got)
	}
}

func TestInPlaceRetryOnlyForLeadSeat(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", failing(404, attemptModelMissing)), chatSite("b", failing(500, attemptServerError)))
	var beforeWait []string
	f.onWait = func(context.Context) bool {
		if beforeWait == nil {
			beforeWait = callSites(f)
		}
		return true
	}
	f.chat(attemptChatBody)

	if !slices.Equal(beforeWait, []string{"a", "b"}) {
		t.Errorf("calls before the first wait = %v", beforeWait)
	}
}

func TestInPlaceRetryDelayFor(t *testing.T) {
	t.Parallel()

	later := time.Now().Add(time.Minute)
	server := gatewayAttemptResult{statusCode: 503, upstreamStatusCode: 503, errorType: "upstream_http_error"}
	hinted := server
	hinted.retryAfterSeconds = 3
	cases := []struct {
		name     string
		result   gatewayAttemptResult
		image    bool
		deadline time.Time
		want     bool
	}{
		{name: "server error", result: server, deadline: later, want: true},
		{name: "image request", result: server, image: true, deadline: later},
		{name: "short budget", result: server, deadline: time.Now().Add(5 * time.Second)},
		{name: "long hint", result: hinted, deadline: later},
		{name: "rate limit", result: gatewayAttemptResult{statusCode: 429, upstreamStatusCode: 429, errorType: upstreamTransientErrorType}, deadline: later},
		{name: "timeout", result: gatewayAttemptResult{statusCode: 502, errorType: "upstream_timeout"}, deadline: later},
		{name: "bad request", result: gatewayAttemptResult{statusCode: 400, errorType: "upstream_http_error"}, deadline: later},
	}
	for _, tc := range cases {
		if _, got := inPlaceRetryDelayFor(resolverCooldownCandidate("openai"), tc.result, tc.image, tc.deadline); got != tc.want {
			t.Errorf("%s: retry = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRoundFailures(t *testing.T) {
	t.Parallel()

	candidate := resolverCooldownCandidate("openai")
	limited := gatewayAttemptResult{statusCode: 429, upstreamStatusCode: 429, errorType: "upstream_credential_limited", retryAfterSeconds: 1}
	unhinted := limited
	unhinted.retryAfterSeconds = 0
	timeout := gatewayAttemptResult{statusCode: http.StatusBadGateway, errorType: "upstream_timeout"}
	unreachable := gatewayAttemptResult{statusCode: http.StatusBadGateway, errorType: "upstream_transport_error"}
	dropped := unreachable
	dropped.upstreamConnectionObserved = true
	badGateway := gatewayAttemptResult{statusCode: 502, upstreamStatusCode: 502, errorType: "upstream_http_error"}
	overloaded := gatewayAttemptResult{statusCode: 503, upstreamStatusCode: 503, errorType: "upstream_http_error"}
	cases := []struct {
		name                string
		results             []gatewayAttemptResult
		image               bool
		waitable, onlyLimit bool
		delay               time.Duration
	}{
		{name: "rate limit waits past the key cooldown", results: []gatewayAttemptResult{limited}, waitable: true, onlyLimit: true, delay: 5 * time.Second},
		{name: "rate limit without a hint", results: []gatewayAttemptResult{unhinted}},
		{name: "shortest hint wins", results: []gatewayAttemptResult{limited, unreachable}, waitable: true, delay: 2 * time.Second},
		{name: "connection failure", results: []gatewayAttemptResult{unreachable}, waitable: true, delay: 2 * time.Second},
		{name: "connection lost after sending", results: []gatewayAttemptResult{dropped}},
		{name: "timeout", results: []gatewayAttemptResult{timeout}},
		{name: "timeout does not block other seats", results: []gatewayAttemptResult{timeout, unreachable}, waitable: true, delay: 2 * time.Second},
		{name: "bad gateway", results: []gatewayAttemptResult{badGateway}, waitable: true, delay: 2 * time.Second},
		{name: "image bad gateway", results: []gatewayAttemptResult{badGateway}, image: true},
		{name: "image overload", results: []gatewayAttemptResult{overloaded}, image: true, waitable: true, delay: 2 * time.Second},
		{name: "model missing", results: []gatewayAttemptResult{{statusCode: 404, errorType: "upstream_http_error"}}},
	}
	for _, tc := range cases {
		var failures roundFailures
		for _, result := range tc.results {
			failures.add(candidate, result, tc.image)
		}
		if failures.waitable != tc.waitable || failures.onlyRateLimits() != tc.onlyLimit {
			t.Errorf("%s: %+v", tc.name, failures)
		}
		if tc.waitable {
			if got := failures.replanDelay(0); got < tc.delay-100*time.Millisecond || got >= tc.delay+time.Second {
				t.Errorf("%s: delay = %s, want about %s", tc.name, got, tc.delay)
			}
		}
	}
	var googleFailures roundFailures
	googleCandidate := resolverCooldownCandidate("google_gemini")
	googleFailures.add(googleCandidate, unhinted, false)
	if !googleFailures.waitable || !googleFailures.onlyRateLimits() {
		t.Fatalf("google unhinted 429 failures = %+v, want waitable and onlyRateLimits", googleFailures)
	}
	if got := googleFailures.replanDelay(0); got < 2*time.Second || got >= 3*time.Second {
		t.Fatalf("google unhinted 429 replan delay = %s, want ~2s", got)
	}
}

func TestGoogleGenericRateLimitReplansAndClearsCooldown(t *testing.T) {
	t.Parallel()

	google429 := `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource exhausted. Please try again later."}}`
	googleOK := `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1,"totalTokenCount":6}}`
	f := newAttemptFixture(t, attemptSite{
		slug:      "a",
		siteType:  "google_gemini",
		models:    []string{"m-a"},
		endpoints: `"google-gemini"`,
		replies: []attemptReply{
			failing(http.StatusTooManyRequests, google429),
			{body: googleOK},
		},
	})
	f.persist = true
	recorder := f.chat(attemptChatBody)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s, trace = %v", recorder.Code, recorder.Body.String(), f.events())
	}
	assertWaits(t, f, 2*time.Second)
	if got := callSites(f); !slices.Equal(got, []string{"a", "a"}) {
		t.Fatalf("calls = %v, want [a a]", got)
	}
	assertCooldowns(t, f, "a google_rate_limited")
	events := f.events()
	recoveredIdx := slices.Index(events, "log a attempt=2 status=200 ok=true error=")
	if recoveredIdx < 0 || !slices.Contains(events[recoveredIdx+1:], "clear a") {
		t.Fatalf("expected google_rate_limited cooldown to be cleared after recovery, trace = %v", events)
	}
}

func TestReplanWaitsBackOffAndRespectHints(t *testing.T) {
	t.Parallel()

	t.Run("backoff", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError)))
		recorder := f.chat(attemptChatBody)

		assertAttemptResponse(t, recorder, 500, attemptServerError)
		assertWaits(t, f, inPlaceRetryDelay, 2*time.Second, 4*time.Second, 8*time.Second)
	})
	t.Run("longer hint", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", failing(503, attemptOverloaded)))
		f.chat(attemptChatBody)

		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.waits) != 3 || f.waits[0] < 5*time.Second || f.waits[0] >= 7*time.Second || f.waits[2] < 8*time.Second {
			t.Errorf("waits = %v", f.waits)
		}
	})
	t.Run("hint beyond the budget", func(t *testing.T) {
		body := `{"error":{"message":"upstream exploded","type":"server_error"},"retry_after_seconds":400}`
		f := newAttemptFixture(t, chatSite("a", failing(503, body)))
		recorder := f.chat(attemptChatBody)

		assertAttemptResponse(t, recorder, 503, body)
		assertWaits(t, f)
	})
}

func TestReplanPicksUpOtherSeats(t *testing.T) {
	t.Parallel()

	missing := failing(404, attemptModelMissing)
	f := newAttemptFixture(t, chatSite("a", rateLimited("1")), chatSite("b", missing), chatSite("c", missing), chatSite("d", missing), chatSite("e", attemptReply{body: attemptChatOK}))
	f.persist = true
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	if got := callSites(f); !slices.Equal(got, []string{"a", "b", "c", "d", "a", "e"}) {
		t.Errorf("calls = %v", got)
	}
}

func TestReplanKeepsTheUpstreamFailure(t *testing.T) {
	t.Parallel()

	t.Run("no route left", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", rateLimited("1")))
		f.persist = true
		f.onWait = func(context.Context) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			for index := range f.written {
				f.written[index].ActiveUntil = time.Now().Add(time.Hour)
			}
			return true
		}
		recorder := f.chat(attemptChatBody)

		assertAttemptResponse(t, recorder, 429, attemptRateLimited)
	})
	t.Run("keys unavailable in the next round", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError)))
		f.onWait = func(context.Context) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.keysGone = len(f.waits) > 1
			return true
		}
		recorder := f.chat(attemptChatBody)

		assertAttemptResponse(t, recorder, 500, attemptServerError)
	})
}

func TestCancelledWaitStopsTheRequest(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		waits     int
		calls     int
		cooldowns []string
	}{
		"during the retry":  {waits: 1, calls: 1},
		"during the replan": {waits: 2, calls: 2, cooldowns: []string{"a upstream_http_error"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError)))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.onWait = func(context.Context) bool {
				f.mu.Lock()
				done := len(f.waits) == tc.waits
				f.mu.Unlock()
				if done {
					cancel()
				}
				return !done
			}
			f.handler.ChatCompletions(httptest.NewRecorder(), f.request(ctx, gatewayEndpointChatCompletions, "application/json", attemptChatBody))

			if got := countEvents(f.events(), "call "); got != tc.calls {
				t.Errorf("calls = %d, want %d", got, tc.calls)
			}
			assertCooldowns(t, f, tc.cooldowns...)
		})
	}
}

func TestSoftMappingWaitsFirstWhenOnlyRateLimited(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", rateLimited("1")), attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{{body: attemptChatOK}}})
	f.harness.apiKey.ModelMappings = store.JSON(`[{"pattern":"m-a","target":"m-b","mode":"soft"}]`)
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	if got := callSites(f); !slices.Equal(got, []string{"a", "a", "a", "a", "b"}) {
		t.Errorf("calls = %v", got)
	}
}

func TestRunAttemptLoopInPlaceRetry(t *testing.T) {
	t.Parallel()

	for name, passes := range map[string]bool{"retry fails": false, "retry yields no result": true} {
		t.Run(name, func(t *testing.T) {
			runs, asked, settled := 0, 0, []int{}
			handler := newSoftMappingHandler(t, &softMappingHarness{})
			handler.runAttemptLoop(context.Background(), attemptLoop{
				candidates: make([]routeengine.Candidate, 1),
				run: func(routeengine.Candidate, int, int) candidateRun {
					runs++
					if runs > 1 && passes {
						return candidateRun{passed: true}
					}
					return candidateRun{result: gatewayAttemptResult{statusCode: 500 + runs}}
				},
				retryDelay: func(routeengine.Candidate, gatewayAttemptResult, int) (time.Duration, bool) {
					asked++
					return time.Second, true
				},
				settle: func(_ routeengine.Candidate, result gatewayAttemptResult, _ int) attemptStep {
					settled = append(settled, result.statusCode)
					return attemptNext
				},
			})
			want := []int{502}
			if passes {
				want = []int{501}
			}
			if runs != 2 || asked != 1 || !slices.Equal(settled, want) {
				t.Fatalf("runs=%d asked=%d settled=%v", runs, asked, settled)
			}
		})
	}
}

func TestReplanSkipsSeatsThatRejectedTheRequest(t *testing.T) {
	t.Parallel()

	forbidden := failing(403, `{"error":{"message":"not allowed","type":"forbidden"}}`)
	f := newAttemptFixture(t,
		chatSite("a", failing(400, attemptBadRequest)),
		attemptSite{slug: "b", models: []string{"m-a"}, extraKeys: []string{""}, replies: []attemptReply{forbidden}},
		chatSite("c", failing(500, attemptServerError)))
	f.chat(attemptChatBody)

	if got := callSites(f); !slices.Equal(got, []string{"a", "b", "b", "c", "c", "c", "c"}) {
		t.Errorf("calls = %v", got)
	}
}
