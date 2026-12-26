package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/auth"
	"xlyra/server/internal/credential"
	"xlyra/server/internal/store"
)

type attemptReply struct {
	status    int
	headers   map[string]string
	body      string
	stream    []string
	truncated bool
	hang      bool
}

type attemptSite struct {
	slug        string
	siteType    string
	models      []string
	endpoints   string
	vanishedKey bool
	cooling     bool
	replies     []attemptReply
	meta        string
	extraKeys   []string
	equalKeys   bool
}

type attemptFixture struct {
	t       *testing.T
	handler Handler
	harness *softMappingHarness

	mu        sync.Mutex
	trace     []string
	replies   map[string][]attemptReply
	names     map[uuid.UUID]string
	abandoned []store.RequestLog
	arrived   chan string
	waits     []time.Duration
	onWait    func(context.Context) bool
	persist   bool
	written   []store.RouteCooldown
	keysGone  bool
	payloads  []map[string]any
}

func (f *attemptFixture) writtenFor(tx *gorm.DB) []store.RouteCooldown {
	named := map[uuid.UUID]bool{}
	for _, value := range tx.Statement.Vars {
		if id, ok := value.(uuid.UUID); ok {
			if _, site := f.names[id]; site {
				named[id] = true
			}
		}
	}
	items := []store.RouteCooldown{}
	for _, item := range f.written {
		if len(named) == 0 || named[item.SiteID] {
			items = append(items, item)
		}
	}
	return items
}

func (f *attemptFixture) pause(ctx context.Context, delay time.Duration) bool {
	f.mu.Lock()
	f.waits = append(f.waits, delay)
	for index := range f.written {
		f.written[index].ActiveUntil = f.written[index].ActiveUntil.Add(-delay)
	}
	hook := f.onWait
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return ctx.Err() == nil
}

func (f *attemptFixture) record(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trace = append(f.trace, fmt.Sprintf(format, args...))
}

func (f *attemptFixture) events() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.trace...)
}

func (f *attemptFixture) nextReply(slug string) attemptReply {
	f.mu.Lock()
	defer f.mu.Unlock()
	queue := f.replies[slug]
	if len(queue) == 0 {
		return attemptReply{status: http.StatusTeapot}
	}
	if len(queue) > 1 {
		f.replies[slug] = queue[1:]
	}
	return queue[0]
}

func (f *attemptFixture) serveUpstream(w http.ResponseWriter, r *http.Request) {
	slug := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
	var payload map[string]any
	model := ""
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		_ = r.ParseMultipartForm(1 << 20)
		model = r.FormValue("model")
	} else {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		model, _ = payload["model"].(string)
	}
	f.mu.Lock()
	f.payloads = append(f.payloads, payload)
	f.mu.Unlock()
	f.record("call %s %s %s", slug, model, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	reply := f.nextReply(slug)
	if reply.hang {
		f.arrived <- slug
		select {
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
		}
		return
	}
	for key, value := range reply.headers {
		w.Header().Set(key, value)
	}
	status := reply.status
	if status == 0 {
		status = http.StatusOK
	}
	if reply.stream != nil {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		for _, event := range reply.stream {
			_, _ = w.Write([]byte(event))
			w.(http.Flusher).Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if reply.truncated {
		w.Header().Set("Content-Length", "4096")
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(reply.body))
}

func newAttemptFixture(t *testing.T, sites ...attemptSite) *attemptFixture {
	t.Helper()

	f := &attemptFixture{t: t, harness: &softMappingHarness{}, replies: map[string][]attemptReply{}, names: map[uuid.UUID]string{}, arrived: make(chan string, 16)}
	server := httptest.NewServer(http.HandlerFunc(f.serveUpstream))
	t.Cleanup(server.Close)

	harness := f.harness
	harness.apiKey = store.APIKey{ID: uuid.New(), Name: "attempt-key", Status: "active", ModelPolicy: "allow_all", SitePolicy: "allow_all", QuotaUnlimited: true, ModelMappings: store.JSON(`[]`)}
	harness.canonicalModels = map[string]store.CanonicalModel{}
	harness.sites = map[uuid.UUID]store.Site{}
	harness.credentials = map[uuid.UUID]store.SiteCredential{}
	credentials := credential.NewService("test-master-key")
	cooldowns := []store.RouteCooldown{}
	vanished := []uuid.UUID{}
	extraKeys := map[uuid.UUID][]store.SiteCredential{}
	for index, spec := range sites {
		siteType := spec.siteType
		if siteType == "" {
			siteType = "openai"
		}
		meta := spec.meta
		if meta == "" {
			meta = `{}`
		}
		site := store.Site{ID: uuid.New(), Name: spec.slug, Slug: spec.slug, SiteType: siteType, BaseURL: server.URL + "/" + spec.slug, Enabled: true, Status: "active", RoutingPriority: float64(100 - index), Meta: store.JSON(meta)}
		harness.sites[site.ID] = site
		f.names[site.ID] = spec.slug
		f.replies[spec.slug] = spec.replies
		secret := "sk-test-" + spec.slug
		if spec.vanishedKey {
			vanished = append(vanished, site.ID)
		}
		encrypted, masked, err := credentials.Encrypt(secret)
		if err != nil {
			t.Fatalf("encrypt credential: %v", err)
		}
		credentialType := "api_key"
		harness.credentials[site.ID] = store.SiteCredential{ID: uuid.New(), SiteID: site.ID, CredentialType: credentialType, EncryptedSecret: encrypted, MaskedSecret: masked}
		if len(spec.extraKeys) > 0 && !spec.equalKeys {
			primary := harness.credentials[site.ID]
			primary.RoutingPriority = 2
			harness.credentials[site.ID] = primary
		}
		for position, extra := range spec.extraKeys {
			value := extra
			if value == "" {
				value = "sk-test-" + spec.slug
			}
			sealed, hidden, err := credentials.Encrypt(value)
			if err != nil {
				t.Fatalf("encrypt credential: %v", err)
			}
			if extra == "broken" {
				sealed = "broken"
			}
			extraKeys[site.ID] = append(extraKeys[site.ID], store.SiteCredential{ID: uuid.New(), SiteID: site.ID, CredentialType: credentialType, EncryptedSecret: sealed, MaskedSecret: hidden, CreatedAt: time.Unix(int64(position+1), 0)})
		}
		endpoints := spec.endpoints
		if endpoints == "" {
			endpoints = `"openai"`
		}
		for _, key := range spec.models {
			canonical, ok := harness.canonicalModels[key]
			if !ok {
				canonical = store.CanonicalModel{ID: uuid.New(), ModelKey: key, Status: "active"}
				harness.canonicalModels[key] = canonical
			}
			model := softMappingSiteModel(canonical, site, key+"@"+spec.slug)
			model.Capabilities = store.JSON(`{"supported_endpoint_types":[` + endpoints + `]}`)
			harness.siteModels = append(harness.siteModels, model)
			if spec.cooling {
				cooldowns = append(cooldowns, store.RouteCooldown{ID: uuid.New(), SiteID: site.ID, SiteModelID: uuid.NullUUID{UUID: model.ID, Valid: true}, Scope: "model", Source: "gateway", Reason: "upstream_transient_error", ActiveUntil: time.Now().Add(time.Hour)})
			}
		}
	}

	f.handler = newSoftMappingHandler(t, harness)
	f.handler.sleep = f.pause
	db := f.handler.db.DB()
	if err := db.Callback().Query().After("gorm:query").Register("attempt:extra", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.SiteCredential:
			if len(*dest) == 1 {
				*dest = append(*dest, extraKeys[(*dest)[0].SiteID]...)
				tx.Statement.RowsAffected = int64(len(*dest))
			}
			if f.keysGone {
				*dest = nil
				tx.Statement.RowsAffected = 0
			}
			for _, id := range vanished {
				if len(*dest) == 1 && (*dest)[0].SiteID == id {
					*dest = nil
					tx.Statement.RowsAffected = 0
				}
			}
		case *[]store.RouteCooldown:
			f.mu.Lock()
			*dest = append(append([]store.RouteCooldown(nil), cooldowns...), f.writtenFor(tx)...)
			f.mu.Unlock()
		case *[]store.RequestLog:
			*dest = append([]store.RequestLog(nil), f.abandoned...)
		}
	}); err != nil {
		t.Fatalf("register query callback: %v", err)
	}
	if err := db.Callback().Create().Replace("gorm:create", func(tx *gorm.DB) {
		switch item := tx.Statement.Dest.(type) {
		case *store.RequestLog:
			metadata := map[string]any{}
			_ = json.Unmarshal(item.Metadata, &metadata)
			f.record("log %s attempt=%v status=%d ok=%v error=%s", f.siteName(item.SiteID.UUID), metadata["attempt"], item.StatusCode, item.Success, item.ErrorType.String)
		case *store.RouteCooldown:
			if f.persist {
				f.mu.Lock()
				f.written = append(f.written, *item)
				f.mu.Unlock()
			}
			kind := "model"
			if item.SiteCredentialID.Valid {
				kind = "credential"
			}
			f.record("cooldown %s scope=%s target=%s reason=%s for=%s", f.siteName(item.SiteID), item.Scope, kind, item.Reason, time.Until(item.ActiveUntil).Round(time.Second))
		}
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace create callback: %v", err)
	}
	if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*store.RouteCooldown); ok {
			tx.Statement.Build("WHERE")
			cleared := []string{}
			for _, value := range tx.Statement.Vars {
				if id, ok := value.(uuid.UUID); ok {
					if name := f.siteName(id); name != "-" {
						cleared = append(cleared, name)
					}
				}
			}
			sort.Strings(cleared)
			f.record("clear %s", strings.Join(cleared, ","))
		}
		tx.Statement.RowsAffected = 1
	}); err != nil {
		t.Fatalf("replace update callback: %v", err)
	}
	return f
}

func (f *attemptFixture) siteName(id uuid.UUID) string {
	if name, ok := f.names[id]; ok {
		return name
	}
	return "-"
}

func (f *attemptFixture) request(ctx context.Context, path string, contentType string, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	ctx = context.WithValue(ctx, middleware.RequestIDKey, "req-attempt")
	return req.WithContext(auth.WithAPIKey(ctx, f.harness.apiKey))
}

func (f *attemptFixture) chat(body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	f.handler.ChatCompletions(recorder, f.request(context.Background(), gatewayEndpointChatCompletions, "application/json", body))
	return recorder
}

func (f *attemptFixture) responses(ctx context.Context, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	f.handler.Responses(recorder, f.request(ctx, gatewayEndpointResponses, "application/json", body))
	return recorder
}

func assertAttemptTrace(t *testing.T, f *attemptFixture) {
	t.Helper()

	got := f.events()
	want := attemptTraceGoldens[t.Name()]
	if want == nil {
		raw, _ := json.Marshal(got)
		fmt.Printf("GOLDTRACE\t%s\t%s\n", t.Name(), raw)
		return
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("trace mismatch\n got:\n%q\nwant:\n%q", got, want)
	}
}

func assertAttemptResponse(t *testing.T, recorder *httptest.ResponseRecorder, status int, body string) {
	t.Helper()

	if recorder.Code != status || strings.TrimSpace(recorder.Body.String()) != body {
		t.Errorf("response mismatch: status=%d body=%q, want status=%d body=%q", recorder.Code, strings.TrimSpace(recorder.Body.String()), status, body)
	}
}

const (
	attemptChatBody     = `{"model":"m-a","messages":[{"role":"user","content":"hi"}],"stream":false}`
	attemptChatStream   = `{"model":"m-a","messages":[{"role":"user","content":"hi"}],"stream":true}`
	attemptBridgeBody   = `{"model":"m-a","input":"draw","stream":true,"tools":[{"type":"image_generation"}]}`
	attemptChatOK       = `{"id":"c","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"fine"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	attemptServerError  = `{"error":{"message":"upstream exploded","type":"server_error"}}`
	attemptRateLimited  = `{"error":{"message":"slow down","type":"rate_limit_error"}}`
	attemptModelMissing = `{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`
	attemptBadRequest   = `{"error":{"message":"bad prompt","type":"invalid_request_error"}}`
	attemptImageOK      = `{"data":[{"b64_json":"aGk=","revised_prompt":"a cat"}]}`
)

func chatDelta(content string) string {
	return gatewaySSEEvent("", `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"`+content+`"}}]}`)
}

func chatStreamOK(content string) attemptReply {
	return attemptReply{stream: []string{
		chatDelta(content),
		gatewaySSEEvent("", `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
		chatUsage(),
		gatewaySSEEvent("", `[DONE]`),
	}}
}

func chatUsage() string {
	return gatewaySSEEvent("", `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
}

func failing(status int, body string) attemptReply {
	return attemptReply{status: status, body: body}
}

func rateLimited(retryAfter string) attemptReply {
	return attemptReply{status: http.StatusTooManyRequests, body: attemptRateLimited, headers: map[string]string{"Retry-After": retryAfter}}
}

func chatSite(slug string, replies ...attemptReply) attemptSite {
	return attemptSite{slug: slug, models: []string{"m-a"}, replies: replies}
}

func TestAttemptLoopChatFailsOverToNextCandidate(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError)), chatSite("b", attemptReply{body: attemptChatOK}), chatSite("c"))
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatClearsCooldownOfRecoveredCandidate(t *testing.T) {
	t.Parallel()

	a := chatSite("a", attemptReply{body: attemptChatOK})
	a.cooling = true
	f := newAttemptFixture(t, a)
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatPassesThroughLastUpstreamFailureAtAttemptCap(t *testing.T) {
	t.Parallel()

	fail := func(slug string) attemptSite {
		return chatSite(slug, failing(500, `{"error":{"message":"from `+slug+`"}}`))
	}
	f := newAttemptFixture(t, fail("a"), fail("b"), fail("c"), fail("d"), fail("e"))
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 500, `{"error":{"message":"from d"}}`)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatModelNotFoundEverywhere(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", failing(404, attemptModelMissing)), chatSite("b", failing(404, attemptModelMissing)))
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 502, `{"error":{"code":"upstream_failed","message":"all upstream route candidates failed","request_id":"req-attempt"}}`)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatWaitsWhenEveryCandidateIsRateLimited(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", rateLimited("1"), attemptReply{body: attemptChatOK}), chatSite("b", rateLimited("1")))
	f.persist = true
	recorder := f.chat(attemptChatBody)

	if len(f.waits) != 1 || f.waits[0] < 4*time.Second || f.waits[0] > 7*time.Second {
		t.Errorf("waits = %v, want one wait past the 5s cooldown", f.waits)
	}
	assertAttemptResponse(t, recorder, 200, attemptChatOK)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatReplansAfterMixedFailures(t *testing.T) {
	t.Parallel()

	for name, order := range map[string][]attemptReply{
		"rate limit first": {rateLimited("1"), failing(500, attemptServerError)},
		"rate limit last":  {failing(500, attemptServerError), rateLimited("1")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, chatSite("a", order[0]), chatSite("b", order[1]))
			f.persist = true
			recorder := f.chat(attemptChatBody)
			assertAttemptResponse(t, recorder, 500, attemptServerError)
			assertAttemptTrace(t, f)
		})
	}
}

func TestAttemptLoopChatPrefersRateLimitOverUnavailableCredential(t *testing.T) {
	t.Parallel()

	b := chatSite("b")
	b.vanishedKey = true
	f := newAttemptFixture(t, chatSite("a", rateLimited("60")), b)
	recorder := f.chat(attemptChatBody)

	assertAttemptResponse(t, recorder, 429, attemptRateLimited)
	assertAttemptTrace(t, f)
}

func TestAttemptLoopChatClientCancelStopsFailover(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", attemptReply{hang: true}), chatSite("b"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-f.arrived
		cancel()
	}()
	recorder := httptest.NewRecorder()
	f.handler.ChatCompletions(recorder, f.request(ctx, gatewayEndpointChatCompletions, "application/json", attemptChatBody))

	assertAttemptResponse(t, recorder, 200, "")
	assertAttemptTrace(t, f)
}

func TestAttemptLoopSlowClientAbandonCooldownOnlyOnDirectPath(t *testing.T) {
	if testing.Short() {
		t.Skip("waits past the client abandon threshold")
	}
	t.Parallel()

	for name, body := range map[string]string{"direct": attemptChatBody, "bridged": attemptBridgeBody} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAttemptFixture(t, chatSite("a", attemptReply{hang: true}), chatSite("b"))
			f.harness.apiKey.ImageToolBridge = store.JSON(`{"enabled":true,"model":"m-img"}`)
			for range clientAbandonCooldownThreshold {
				f.abandoned = append(f.abandoned, store.RequestLog{ErrorType: sql.NullString{String: "downstream_client_cancelled", Valid: true}})
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-f.arrived
				time.Sleep(clientAbandonMinWait + 200*time.Millisecond)
				cancel()
			}()
			recorder := httptest.NewRecorder()
			if name == "direct" {
				f.handler.ChatCompletions(recorder, f.request(ctx, gatewayEndpointChatCompletions, "application/json", body))
			} else {
				recorder = f.responses(ctx, body)
			}
			assertAttemptTrace(t, f)
		})
	}
}

func TestAttemptLoopChatStreamSwitchesOnlyBeforeOutput(t *testing.T) {
	t.Parallel()

	t.Run("failure before output", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", failing(500, attemptServerError)), chatSite("b", chatStreamOK("fine")))
		recorder := f.chat(attemptChatStream)

		if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "fine") || strings.Contains(recorder.Body.String(), "exploded") {
			t.Errorf("status=%d body=%s", recorder.Code, recorder.Body.String())
		}
		assertAttemptTrace(t, f)
	})
	t.Run("failure after output", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a", attemptReply{stream: []string{chatDelta("partial")}}), chatSite("b", chatStreamOK("fine")))
		recorder := f.chat(attemptChatStream)

		if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "partial") || strings.Contains(recorder.Body.String(), "fine") {
			t.Errorf("status=%d body=%s", recorder.Code, recorder.Body.String())
		}
		assertAttemptTrace(t, f)
	})
}

func TestAttemptLoopChatSoftMappingFallsBackOnce(t *testing.T) {
	t.Parallel()

	for name, first := range map[string]attemptReply{
		"after upstream failure": failing(500, attemptServerError),
		"after long rate limit":  rateLimited("60"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, chatSite("a", first), attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{failing(500, `{"error":{"message":"from b"}}`)}})
			f.harness.apiKey.ModelMappings = store.JSON(`[{"pattern":"m-a","target":"m-b","mode":"soft"}]`)
			recorder := f.chat(attemptChatBody)

			assertAttemptResponse(t, recorder, 500, `{"error":{"message":"from b"}}`)
			assertAttemptTrace(t, f)
		})
	}
}

func TestAttemptLoopChatImagePolicySkip(t *testing.T) {
	t.Parallel()

	body := "--b\r\nContent-Disposition: form-data; name=\"model\"\r\n\r\nm-a\r\n--b\r\nContent-Disposition: form-data; name=\"prompt\"\r\n\r\ncat\r\n--b\r\nContent-Disposition: form-data; name=\"image\"; filename=\"a.png\"\r\nContent-Type: image/png\r\n\r\npng\r\n--b--\r\n"
	codex := attemptSite{slug: "a", siteType: "codex", models: []string{"m-a"}, endpoints: `"openai-image"`}
	for name, sites := range map[string][]attemptSite{
		"next candidate serves": {codex, imageSiteFor("m-a", "b", attemptReply{body: attemptImageOK})},
		"nothing supports it":   {codex},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttemptFixture(t, sites...)
			recorder := httptest.NewRecorder()
			f.handler.ImagesEdits(recorder, f.request(context.Background(), gatewayEndpointImagesEdits, "multipart/form-data; boundary=b", body))

			if name == "nothing supports it" {
				assertAttemptResponse(t, recorder, 400, `{"error":{"code":"image_generation_not_supported","message":"no available upstream route candidate supports image generation","request_id":"req-attempt"}}`)
			} else if recorder.Code != 200 {
				t.Errorf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			assertAttemptTrace(t, f)
		})
	}
}

func TestAttemptLoopChatSkippedCandidates(t *testing.T) {
	t.Parallel()

	grokBody := `{"model":"m-a","messages":[{"role":"user","content":"hi"}],"stream":false,"logit_bias":{"1":1}}`

	t.Run("unresolvable protocol keeps its attempt number", func(t *testing.T) {
		f := newAttemptFixture(t, chatSite("a"), chatSite("b", attemptReply{body: attemptChatOK}))
		resp := httptest.NewRecorder()
		resolver := slugFailingResolver{inner: openAIProtocolResolver{db: f.handler.db}, fail: map[string]bool{"a": true}}
		f.handler.serveEndpoint(resp, f.request(context.Background(), gatewayEndpointChatCompletions, "application/json", attemptChatBody), chatCompletionsEndpointAdapter{}, resolver)

		assertAttemptResponse(t, resp, 200, attemptChatOK)
		assertAttemptTrace(t, f)
	})
	t.Run("grok incompatible parameters", func(t *testing.T) {
		a := chatSite("a")
		a.siteType = "grok"
		f := newAttemptFixture(t, a, chatSite("b", attemptReply{body: attemptChatOK}))
		recorder := f.chat(grokBody)

		assertAttemptResponse(t, recorder, 200, attemptChatOK)
		assertAttemptTrace(t, f)
	})
	t.Run("only grok incompatible candidates", func(t *testing.T) {
		a := chatSite("a")
		a.siteType = "grok"
		f := newAttemptFixture(t, a)
		recorder := f.chat(grokBody)

		assertAttemptResponse(t, recorder, 422, `{"error":{"code":"upstream_parameter_not_supported","message":"no available upstream route candidate can preserve parameters: logit_bias","request_id":"req-attempt"}}`)
		assertAttemptTrace(t, f)
	})
}

func TestAttemptLoopBridge(t *testing.T) {
	t.Parallel()

	bridged := func(sites ...attemptSite) *attemptFixture {
		f := newAttemptFixture(t, sites...)
		f.harness.apiKey.ImageToolBridge = store.JSON(`{"enabled":true,"model":"m-img"}`)
		return f
	}
	imageSite := func(slug string, replies ...attemptReply) attemptSite {
		return attemptSite{slug: slug, models: []string{"m-img"}, endpoints: `"openai-image"`, replies: replies}
	}

	t.Run("bridged failover", func(t *testing.T) {
		f := bridged(chatSite("a", failing(500, attemptServerError)), chatSite("b", chatStreamOK("fine")))
		recorder := f.responses(context.Background(), attemptBridgeBody)

		assertAttemptBody(t, recorder, "response.completed", "fine")
		assertAttemptTrace(t, f)
	})
	t.Run("bridged all fail", func(t *testing.T) {
		f := bridged(chatSite("a", failing(500, attemptServerError)), chatSite("b", failing(500, attemptServerError)))
		recorder := f.responses(context.Background(), attemptBridgeBody)

		assertAttemptBody(t, recorder, "response.failed", "upstream_failed", "all upstream route candidates failed")
		assertAttemptTrace(t, f)
	})
	t.Run("bridged image call", func(t *testing.T) {
		call := attemptReply{stream: []string{
			gatewaySSEEvent("", `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"`+bridgeImageFunctionName+`","arguments":"{\"prompt\":\"a cat\"}"}}]}}]}`),
			gatewaySSEEvent("", `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`),
			chatUsage(),
			gatewaySSEEvent("", `[DONE]`),
		}}
		f := bridged(chatSite("a", call, chatStreamOK("done")), imageSite("i", failing(500, attemptServerError)), imageSite("j", attemptReply{body: attemptImageOK}))
		recorder := f.responses(context.Background(), attemptBridgeBody)

		assertAttemptBody(t, recorder, "image_generation_call", "aGk=", "done", "response.completed")
		assertAttemptTrace(t, f)
	})
	t.Run("bridge rescue", func(t *testing.T) {
		a := chatSite("a", failing(400, `{"error":{"message":"image generation is not enabled for this group"}}`), chatStreamResponses("rescued"))
		a.endpoints = `"openai-response"`
		f := bridged(a, chatSite("b"))
		recorder := f.responses(context.Background(), attemptBridgeBody)

		assertAttemptBody(t, recorder, "response.completed", "rescued")
		assertAttemptTrace(t, f)
	})
	t.Run("bridge rescue fails then next candidate", func(t *testing.T) {
		a := chatSite("a", failing(400, `{"error":{"message":"image generation is not enabled for this group"}}`), failing(500, attemptServerError))
		a.endpoints = `"openai-response"`
		f := bridged(a, chatSite("b", chatStreamOK("fine")))
		recorder := f.responses(context.Background(), attemptBridgeBody)

		assertAttemptBody(t, recorder, "response.completed", "fine")
		assertAttemptTrace(t, f)
	})
}

func chatStreamResponses(content string) attemptReply {
	return attemptReply{stream: []string{
		gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_ok","model":"m"}}`),
		gatewaySSEEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_ok","delta":"`+content+`"}`),
		gatewaySSEEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_ok","model":"m","output":[]}}`),
	}}
}

func imageSiteFor(model string, slug string, replies ...attemptReply) attemptSite {
	return attemptSite{slug: slug, models: []string{model}, endpoints: `"openai-image"`, replies: replies}
}

func imageResultString(result ImageGenerationResult) string {
	parts := []string{fmt.Sprintf("ok=%v model=%s site=%s b64=%s revised=%s error=%q", result.OK, result.Model, result.SiteName, result.B64, result.RevisedPrompt, result.ErrorMessage)}
	for _, attempt := range result.Attempts {
		parts = append(parts, fmt.Sprintf("%s/%s: %s", attempt.Model, attempt.SiteName, attempt.Error))
	}
	return strings.Join(parts, "\n")
}

func TestAttemptLoopImage(t *testing.T) {
	t.Parallel()

	readFailure := attemptReply{body: `{"data":`, truncated: true}
	serverError := failing(500, attemptServerError)
	ok := attemptReply{body: attemptImageOK}
	cases := []struct {
		name   string
		sites  []attemptSite
		models []string
		max    int
	}{
		{name: "rejected request skips the model", models: []string{"m-a", "m-b"}, sites: []attemptSite{imageSiteFor("m-a", "a", failing(400, attemptBadRequest)), imageSiteFor("m-a", "b"), imageSiteFor("m-b", "c", serverError), imageSiteFor("m-b", "d", ok)}},
		{name: "ambiguous failure retries each candidate once", models: []string{"m-a"}, sites: []attemptSite{imageSiteFor("m-a", "a", readFailure), imageSiteFor("m-a", "b", readFailure, ok)}},
		{name: "everything fails", models: []string{"m-a", "m-b"}, sites: []attemptSite{imageSiteFor("m-a", "a", serverError), imageSiteFor("m-a", "b", serverError), imageSiteFor("m-b", "c", failing(404, attemptModelMissing))}},
		{name: "capped at three across models", models: []string{"m-a", "m-b", "m-c"}, max: 3, sites: []attemptSite{imageSiteFor("m-a", "a", failing(400, attemptBadRequest)), imageSiteFor("m-a", "b", serverError), imageSiteFor("m-b", "c", serverError), imageSiteFor("m-b", "d"), imageSiteFor("m-c", "e")}},
		{name: "capped ambiguous failures stop the model", models: []string{"m-a", "m-b"}, max: 3, sites: []attemptSite{imageSiteFor("m-a", "a", readFailure), imageSiteFor("m-a", "b", readFailure), imageSiteFor("m-a", "c"), imageSiteFor("m-b", "d", ok)}},
		{name: "response without an image", models: []string{"m-a"}, sites: []attemptSite{{slug: "a", models: []string{"m-a"}, endpoints: `"openai-image"`, replies: []attemptReply{{body: `{"data":[]}`}}}, imageSiteFor("m-a", "b", ok)}},
		{name: "recovered candidate without an image", models: []string{"m-a"}, sites: []attemptSite{{slug: "a", models: []string{"m-a"}, endpoints: `"openai-image"`, cooling: true, replies: []attemptReply{{body: `{"data":[]}`}}}}},
		{name: "model without a route", models: []string{"missing", "m-a"}, sites: []attemptSite{imageSiteFor("m-a", "a", ok)}},
		{name: "no route at all", models: []string{"missing"}, sites: []attemptSite{imageSiteFor("m-a", "a")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttemptFixture(t, tc.sites...)
			request := ImageGenerationRequest{RequestID: "req-attempt", APIKeyID: f.harness.apiKey.ID, Prompt: "cat"}
			for _, model := range tc.models {
				request.Models = append(request.Models, ImageGenerationModel{Model: model})
			}
			result := f.handler.generateImage(context.Background(), request, "", tc.max)

			assertImageResult(t, result)
			assertAttemptTrace(t, f)
		})
	}
}

func assertImageResult(t *testing.T, result ImageGenerationResult) {
	t.Helper()

	if got := imageResultString(result); got != imageResultGoldens[t.Name()] {
		raw, _ := json.Marshal(got)
		fmt.Printf("GOLDRESULT\t%s\t%s\n", t.Name(), raw)
		return
	}
	if got := ""; got != "" {
		t.Errorf("result = %q, want %q", got, imageResultGoldens[t.Name()])
	}
}

func TestAttemptLoopImageCancelledContext(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, imageSiteFor("m-a", "a", attemptReply{hang: true}), imageSiteFor("m-a", "b"), imageSiteFor("m-b", "c"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-f.arrived
		cancel()
	}()
	result := f.handler.GenerateImage(ctx, ImageGenerationRequest{RequestID: "req-attempt", APIKeyID: f.harness.apiKey.ID, Prompt: "cat", Models: []ImageGenerationModel{{Model: "m-a"}, {Model: "m-b"}}})

	if len(result.Attempts) != 1 || result.ErrorMessage != context.Canceled.Error() || result.OK {
		t.Errorf("result = %s", imageResultString(result))
	}
	assertAttemptTrace(t, f)
}

func assertAttemptBody(t *testing.T, recorder *httptest.ResponseRecorder, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(recorder.Body.String(), want) {
			t.Errorf("expected %q in body %q", want, recorder.Body.String())
			return
		}
	}
}

var attemptTraceGoldens = map[string][]string{
	"TestAttemptLoopBridge/bridge_rescue": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=400 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
	},
	"TestAttemptLoopBridge/bridge_rescue_fails_then_next_candidate": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=400 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopBridge/bridged_all_fail": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=4 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=5 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=6 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=7 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=8 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=9 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopBridge/bridged_failover": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopBridge/bridged_image_call": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
		"call i m-img@i sk-test-i",
		"log i attempt=1 status=500 ok=false error=upstream_http_error",
		"clear i",
		"cooldown i scope=model target=model reason=upstream_http_error for=30s",
		"call j m-img@j sk-test-j",
		"log j attempt=2 status=200 ok=true error=",
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
	},
	"TestAttemptLoopChatClearsCooldownOfRecoveredCandidate": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
		"clear a",
	},
	"TestAttemptLoopChatClientCancelStopsFailover": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=499 ok=false error=downstream_client_cancelled",
	},
	"TestAttemptLoopChatReplansAfterMixedFailures/rate_limit_first": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=4 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call b m-a@b sk-test-b",
		"log b attempt=5 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=6 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call b m-a@b sk-test-b",
		"log b attempt=7 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopChatReplansAfterMixedFailures/rate_limit_last": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=429 ok=false error=upstream_credential_limited",
		"clear b",
		"cooldown b scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call a m-a@a sk-test-a",
		"log a attempt=4 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=5 status=429 ok=false error=upstream_credential_limited",
		"clear b",
		"cooldown b scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call a m-a@a sk-test-a",
		"log a attempt=6 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=7 status=429 ok=false error=upstream_credential_limited",
		"clear b",
		"cooldown b scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call a m-a@a sk-test-a",
		"log a attempt=8 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopChatFailsOverToNextCandidate": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopChatImagePolicySkip/next_candidate_serves": {
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=200 ok=true error=",
	},
	"TestAttemptLoopChatImagePolicySkip/nothing_supports_it": {
		"log - attempt=0 status=400 ok=false error=image_generation_not_supported",
	},
	"TestAttemptLoopChatModelNotFoundEverywhere": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=404 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_model_not_found for=30m0s",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=404 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_model_not_found for=30m0s",
	},
	"TestAttemptLoopChatPassesThroughLastUpstreamFailureAtAttemptCap": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-a@c sk-test-c",
		"log c attempt=4 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
		"call d m-a@d sk-test-d",
		"log d attempt=5 status=500 ok=false error=upstream_http_error",
		"clear d",
		"cooldown d scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=6 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=7 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-a@c sk-test-c",
		"log c attempt=8 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
		"call d m-a@d sk-test-d",
		"log d attempt=9 status=500 ok=false error=upstream_http_error",
		"clear d",
		"cooldown d scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=10 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=11 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-a@c sk-test-c",
		"log c attempt=12 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
		"call d m-a@d sk-test-d",
		"log d attempt=13 status=500 ok=false error=upstream_http_error",
		"clear d",
		"cooldown d scope=model target=model reason=upstream_http_error for=30s",
		"call a m-a@a sk-test-a",
		"log a attempt=14 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=15 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-a@c sk-test-c",
		"log c attempt=16 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
		"call d m-a@d sk-test-d",
		"log d attempt=17 status=500 ok=false error=upstream_http_error",
		"clear d",
		"cooldown d scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopChatPrefersRateLimitOverUnavailableCredential": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=1m0s",
		"log b attempt=2 status=502 ok=false error=upstream_credential_unavailable",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_credentials_exhausted for=30s",
	},
	"TestAttemptLoopChatSkippedCandidates/grok_incompatible_parameters": {
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=200 ok=true error=",
	},
	"TestAttemptLoopChatSkippedCandidates/only_grok_incompatible_candidates": {
		"log - attempt=0 status=422 ok=false error=upstream_parameter_not_supported",
	},
	"TestAttemptLoopChatSkippedCandidates/unresolvable_protocol_keeps_its_attempt_number": {
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=200 ok=true error=",
	},
	"TestAttemptLoopChatSoftMappingFallsBackOnce/after_long_rate_limit": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=1m0s",
		"call b m-b@b sk-test-b",
		"log b attempt=2 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=3 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=4 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=5 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopChatSoftMappingFallsBackOnce/after_upstream_failure": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=3 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=4 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=5 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call b m-b@b sk-test-b",
		"log b attempt=6 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopChatStreamSwitchesOnlyBeforeOutput/failure_after_output": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=false error=upstream_stream_eof",
	},
	"TestAttemptLoopChatStreamSwitchesOnlyBeforeOutput/failure_before_output": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopChatWaitsWhenEveryCandidateIsRateLimited": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=429 ok=false error=upstream_credential_limited",
		"clear a",
		"cooldown a scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=429 ok=false error=upstream_credential_limited",
		"clear b",
		"cooldown b scope=credential target=credential reason=upstream_credential_limited for=5s",
		"call a m-a@a sk-test-a",
		"log a attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopImage/ambiguous_failure_retries_each_candidate_once": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=false error=upstream_response_read_failed",
		"call a m-a@a sk-test-a",
		"log a attempt=2 status=200 ok=false error=upstream_response_read_failed",
		"call b m-a@b sk-test-b",
		"log b attempt=3 status=200 ok=false error=upstream_response_read_failed",
		"call b m-a@b sk-test-b",
		"log b attempt=4 status=200 ok=true error=",
	},
	"TestAttemptLoopImage/capped_ambiguous_failures_stop_the_model": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=false error=upstream_response_read_failed",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=200 ok=false error=upstream_response_read_failed",
		"call d m-b@d sk-test-d",
		"log d attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopImage/capped_at_three_across_models": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=400 ok=false error=upstream_http_error",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-b@c sk-test-c",
		"log c attempt=3 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
	},
	"TestAttemptLoopImage/everything_fails": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=500 ok=false error=upstream_http_error",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_http_error for=30s",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=500 ok=false error=upstream_http_error",
		"clear b",
		"cooldown b scope=model target=model reason=upstream_http_error for=30s",
		"call c m-b@c sk-test-c",
		"log c attempt=3 status=404 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_model_not_found for=30m0s",
	},
	"TestAttemptLoopImage/model_without_a_route": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
	},
	"TestAttemptLoopImage/recovered_candidate_without_an_image": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
		"clear a",
	},
	"TestAttemptLoopImage/rejected_request_skips_the_model": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=400 ok=false error=upstream_http_error",
		"call c m-b@c sk-test-c",
		"log c attempt=2 status=500 ok=false error=upstream_http_error",
		"clear c",
		"cooldown c scope=model target=model reason=upstream_http_error for=30s",
		"call d m-b@d sk-test-d",
		"log d attempt=3 status=200 ok=true error=",
	},
	"TestAttemptLoopImage/response_without_an_image": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=200 ok=true error=",
		"call b m-a@b sk-test-b",
		"log b attempt=2 status=200 ok=true error=",
	},
	"TestAttemptLoopImageCancelledContext": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=499 ok=false error=downstream_client_cancelled",
	},
	"TestAttemptLoopSlowClientAbandonCooldownOnlyOnDirectPath/bridged": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=499 ok=false error=downstream_client_cancelled",
	},
	"TestAttemptLoopSlowClientAbandonCooldownOnlyOnDirectPath/direct": {
		"call a m-a@a sk-test-a",
		"log a attempt=1 status=499 ok=false error=downstream_client_cancelled",
		"clear a",
		"cooldown a scope=model target=model reason=upstream_client_abandoned for=2m0s",
	},
}

var imageResultGoldens = map[string]string{
	"TestAttemptLoopImage/ambiguous_failure_retries_each_candidate_once": "ok=true model=m-a site=b b64=aGk= revised=a cat error=\"\"\nm-a/a: unexpected EOF\nm-a/a: unexpected EOF\nm-a/b: unexpected EOF",
	"TestAttemptLoopImage/capped_ambiguous_failures_stop_the_model":      "ok=true model=m-b site=d b64=aGk= revised=a cat error=\"\"\nm-a/a: unexpected EOF\nm-a/b: unexpected EOF",
	"TestAttemptLoopImage/capped_at_three_across_models":                 "ok=false model= site= b64= revised= error=\"m-a: upstream returned HTTP 500\\nm-b: upstream returned HTTP 500\\nm-c: image generation failed\"\nm-a/a: upstream returned HTTP 400\nm-a/b: upstream returned HTTP 500\nm-b/c: upstream returned HTTP 500",
	"TestAttemptLoopImage/everything_fails":                              "ok=false model= site= b64= revised= error=\"m-a: upstream returned HTTP 500\\nm-b: upstream returned HTTP 404\"\nm-a/a: upstream returned HTTP 500\nm-a/b: upstream returned HTTP 500\nm-b/c: upstream returned HTTP 404",
	"TestAttemptLoopImage/model_without_a_route":                         "ok=true model=m-a site=a b64=aGk= revised=a cat error=\"\"\nmissing/: no route for image model missing: canonical model \"missing\" was not found",
	"TestAttemptLoopImage/no_route_at_all":                               "ok=false model= site= b64= revised= error=\"missing: canonical model \\\"missing\\\" was not found\"\nmissing/: no route for image model missing: canonical model \"missing\" was not found",
	"TestAttemptLoopImage/recovered_candidate_without_an_image":          "ok=false model= site= b64= revised= error=\"m-a: image response did not include base64 image data\"\nm-a/a: image response did not include base64 image data",
	"TestAttemptLoopImage/rejected_request_skips_the_model":              "ok=true model=m-b site=d b64=aGk= revised=a cat error=\"\"\nm-a/a: upstream returned HTTP 400\nm-b/c: upstream returned HTTP 500",
	"TestAttemptLoopImage/response_without_an_image":                     "ok=true model=m-a site=b b64=aGk= revised=a cat error=\"\"\nm-a/a: image response did not include base64 image data",
}
