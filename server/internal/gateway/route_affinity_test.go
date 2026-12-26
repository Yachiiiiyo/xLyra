package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"gorm.io/gorm"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

type affinityTable struct {
	mu     sync.Mutex
	rows   map[string]store.RouteAffinity
	reads  int
	writes int
	fail   error
}

func watchAffinities(t *testing.T, handler Handler) *affinityTable {
	t.Helper()
	table := &affinityTable{rows: map[string]store.RouteAffinity{}}
	db := handler.db.DB()
	if err := db.Callback().Query().After("gorm:query").Register("affinity:query", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*[]store.RouteAffinity)
		if !ok {
			return
		}
		table.mu.Lock()
		defer table.mu.Unlock()
		table.reads++
		if table.fail != nil {
			_ = tx.AddError(table.fail)
			return
		}
		for identity, row := range table.rows {
			if softMappingVarsContain(tx, identity) {
				*dest = []store.RouteAffinity{row}
			}
		}
	}); err != nil {
		t.Fatalf("register affinity query: %v", err)
	}
	if err := db.Callback().Create().Before("gorm:create").Register("affinity:create", func(tx *gorm.DB) {
		row, ok := tx.Statement.Dest.(*store.RouteAffinity)
		if !ok {
			return
		}
		table.mu.Lock()
		defer table.mu.Unlock()
		table.writes++
		if table.fail != nil {
			_ = tx.AddError(table.fail)
			return
		}
		table.rows[row.Identity] = *row
	}); err != nil {
		t.Fatalf("register affinity create: %v", err)
	}
	return table
}

func (a *affinityTable) counts() (int, int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reads, a.writes, len(a.rows)
}

func affinityMetadata(t *testing.T, log store.RequestLog) map[string]any {
	t.Helper()
	metadata := map[string]any{}
	if err := json.Unmarshal(log.Metadata, &metadata); err != nil {
		t.Fatal(err)
	}
	result, _ := metadata["route_affinity"].(map[string]any)
	return result
}

func affinityGroupFixture(t *testing.T, mode string) (*routeGroupFixture, *affinityTable) {
	t.Helper()
	f := newRouteGroupFixture(t,
		attemptSite{slug: "a", models: []string{"m-a"}, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError), failing(http.StatusInternalServerError, attemptServerError), {body: attemptChatOK}}},
		attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{{body: attemptChatOK}}},
	)
	f.group.Affinity = mode
	f.member("m-a")
	f.member("m-b")
	return f, watchAffinities(t, f.handler)
}

const affinityToolBody = `{"model":"team-model","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"done"}],"stream":false}`

func TestRouteAffinityKeepsGroupConversationOnTheServingSeat(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mode   string
		body   string
		next   string
		reason string
	}{
		{"session", "session", routeGroupChatBody, "b", "session"},
		{"tool call", "auto", affinityToolBody, "b", "tool_call"},
		{"new turn", "auto", routeGroupChatBody, "a", "new_turn"},
		{"off", "off", routeGroupChatBody, "a", "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, table := affinityGroupFixture(t, tc.mode)
			assertAttemptResponse(t, f.chat(routeGroupChatBody), http.StatusOK, attemptChatOK)
			before := len(f.calls())
			assertAttemptResponse(t, f.chat(tc.body), http.StatusOK, attemptChatOK)

			calls := f.calls()[before:]
			if len(calls) != 1 || !strings.HasPrefix(calls[0], tc.next+" ") {
				t.Fatalf("calls = %v, want %s", calls, tc.next)
			}
			last := f.logs[len(f.logs)-1]
			metadata := affinityMetadata(t, last)
			applied := tc.next == "b"
			if metadata["reason"] != tc.reason || metadata["applied"] != applied {
				t.Fatalf("route_affinity = %v", metadata)
			}
			if pick := strings.Contains(string(last.Metadata), `"mode":"affinity"`); pick != applied {
				t.Fatalf("route pick affinity = %v, metadata = %s", pick, last.Metadata)
			}
			f.handler.affinities.flush(context.Background())
			_, writes, rows := table.counts()
			if want := map[bool]int{true: 0, false: 2}[tc.mode == "off"]; writes != want {
				t.Fatalf("writes = %d rows = %d, want %d writes", writes, rows, want)
			}
		})
	}
}

func TestRouteAffinitySurvivesRestartAndReadFailure(t *testing.T) {
	t.Parallel()

	f, table := affinityGroupFixture(t, "session")
	f.chat(routeGroupChatBody)
	f.handler.affinities.flush(context.Background())

	f.handler.affinities = newRouteAffinityStore(f.handler.db, nil)
	before := len(f.calls())
	f.chat(routeGroupChatBody)
	if calls := f.calls()[before:]; len(calls) != 1 || !strings.HasPrefix(calls[0], "b ") {
		t.Fatalf("calls after restart = %v", calls)
	}

	table.fail = errors.New("database unavailable")
	f.handler.affinities = newRouteAffinityStore(f.handler.db, nil)
	assertAttemptResponse(t, f.chat(routeGroupChatBody), http.StatusOK, attemptChatOK)
	f.handler.affinities.flush(context.Background())
}

func responsesAffinityFixture(t *testing.T, replies attemptReply) (*attemptFixture, *affinityTable) {
	t.Helper()
	f := newAttemptFixture(t,
		attemptSite{slug: "a", models: []string{"m-a"}, endpoints: `"openai-response"`, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError), failing(http.StatusInternalServerError, attemptServerError), replies}},
		attemptSite{slug: "b", models: []string{"m-a"}, endpoints: `"openai-response"`, replies: []attemptReply{replies}},
	)
	return f, watchAffinities(t, f.handler)
}

func affinityCalls(f *attemptFixture) []string {
	calls := []string{}
	for _, event := range f.events() {
		if strings.HasPrefix(event, "call ") {
			calls = append(calls, strings.Fields(event)[1])
		}
	}
	return calls
}

func TestRouteAffinityFollowsThePreviousResponse(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		stream string
		reply  attemptReply
	}{
		{"stream", "true", chatStreamResponses("fine")},
		{"buffered", "false", attemptReply{body: `{"id":"resp_ok","object":"response","model":"m","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"fine"}]}]}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f, table := responsesAffinityFixture(t, tc.reply)
			first := f.responses(context.Background(), `{"model":"m-a","input":"hi","stream":`+tc.stream+`}`)
			if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "resp_ok") {
				t.Fatalf("first = %d %s", first.Code, first.Body.String())
			}
			if reads, _, _ := table.counts(); reads != 0 {
				t.Fatalf("reads without a previous response = %d", reads)
			}
			before := len(affinityCalls(f))
			second := f.responses(context.Background(), `{"model":"m-a","input":"more","previous_response_id":"resp_ok","stream":`+tc.stream+`}`)
			if calls := affinityCalls(f)[before:]; second.Code != http.StatusOK || !slices.Equal(calls, []string{"b"}) {
				t.Fatalf("second = %d calls = %v", second.Code, calls)
			}
			f.handler.affinities.flush(context.Background())
			if _, _, rows := table.counts(); rows != 1 {
				t.Fatalf("rows = %d, want only the response reference", rows)
			}
		})
	}
}

type affinityWebSocketWriter struct{}

func (affinityWebSocketWriter) Write(context.Context, websocket.MessageType, []byte) error {
	return nil
}

func TestRouteAffinityRecordsResponsesWebSocketTurns(t *testing.T) {
	t.Parallel()

	f, table := responsesAffinityFixture(t, chatStreamResponses("fine"))
	var writeMu sync.Mutex
	turn := func(ctx context.Context) {
		writer := newResponsesWebSocketResponseWriter(ctx, affinityWebSocketWriter{}, &writeMu, &responsesWebSocketState{}, nil, nil, "req")
		f.handler.Responses(writer, f.request(ctx, gatewayEndpointResponses, "application/json", `{"model":"m-a","input":"hi","stream":true}`))
	}
	turn(context.Background())
	before := len(affinityCalls(f))
	turn(withResponsesWebSocketMetadata(context.Background(), responsesWebSocketMetadata{PreviousResponseID: "resp_ok"}))

	if calls := affinityCalls(f)[before:]; !slices.Equal(calls, []string{"b"}) {
		t.Fatalf("calls = %v", calls)
	}
	f.handler.affinities.flush(context.Background())
	if _, _, rows := table.counts(); rows != 1 {
		t.Fatalf("rows = %d", rows)
	}
}

func TestRouteAffinityDoesNotReadWithoutGroupOrPreviousResponse(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
	table := watchAffinities(t, f.handler)

	assertAttemptResponse(t, f.chat(attemptChatBody), http.StatusOK, attemptChatOK)
	assertAttemptResponse(t, f.chat(attemptChatBody), http.StatusOK, attemptChatOK)

	f.handler.affinities.flush(context.Background())
	if reads, writes, _ := table.counts(); reads != 0 || writes != 0 {
		t.Fatalf("reads = %d writes = %d", reads, writes)
	}
}

func TestRouteAffinityIsNotRecordedForFailedRequests(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, chatSite("a", failing(http.StatusInternalServerError, attemptServerError)))
	f.member("m-a")
	table := watchAffinities(t, f.handler)

	if recorder := f.chat(routeGroupChatBody); recorder.Code < http.StatusBadRequest {
		t.Fatalf("status = %d", recorder.Code)
	}
	f.handler.affinities.flush(context.Background())
	if _, writes, _ := table.counts(); writes != 0 {
		t.Fatalf("writes = %d, want none", writes)
	}
}

func TestRouteAffinityStoreBoundsExpiryAndQueue(t *testing.T) {
	t.Parallel()

	s := newRouteAffinityStore(nil, gatewayDiscardLogger())
	s.capacity = 2
	s.queue = make(chan store.RouteAffinity, 1)
	now := time.Now()
	item := func(identity string, ttl time.Duration) store.RouteAffinity {
		return store.RouteAffinity{Identity: identity, SiteModelID: uuid.New(), ExpiresAt: now.Add(ttl)}
	}
	has := func(identity string) bool {
		_, ok := s.get(context.Background(), identity, now)
		return ok
	}

	s.put(context.Background(), item("one", time.Hour))
	s.put(context.Background(), item("two", time.Hour))
	if !has("one") || !has("two") || len(s.queue) != 1 {
		t.Fatalf("a full queue must keep memory and drop the write, queued = %d", len(s.queue))
	}
	has("one")
	s.put(context.Background(), item("three", time.Hour))
	if !has("one") || has("two") || !has("three") {
		t.Fatal("the least recently used entry must be evicted")
	}
	s.put(context.Background(), item("old", -time.Second))
	if has("old") {
		t.Fatal("expired entry was returned")
	}
}

func TestRouteAffinityWriterDrainsAndStops(t *testing.T) {
	t.Parallel()

	f := newAttemptFixture(t, chatSite("a"))
	table := watchAffinities(t, f.handler)
	f.handler.affinities.put(context.Background(), store.RouteAffinity{Identity: "one", SiteModelID: uuid.New(), ExpiresAt: time.Now().Add(time.Hour)})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.handler.RunRouteAffinityWriter(ctx)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not stop")
	}
	if _, writes, _ := table.counts(); writes != 1 {
		t.Fatalf("writes = %d, want 1", writes)
	}
}

func TestRouteAffinityCredentialPreference(t *testing.T) {
	grokType := store.CredentialPrefixGrok + "oauth"
	const poolSite = "acme.example/affinity"
	pool := testPluginAccountSpec("ordered", 300)
	if err := site.SetPluginSiteTypes([]site.PluginSiteType{{
		Descriptor: site.SiteTypeDescriptor{SiteType: poolSite, DisplayName: "Pool"},
		PluginID:   "acme.example",
		Enabled:    true,
		Pool:       &pool,
	}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.SetPluginSiteTypes(nil) })

	siteModel, wanted := uuid.New(), uuid.New()
	for _, tc := range []struct {
		name           string
		siteType       string
		credentialType string
		forced         bool
		moved          bool
	}{
		{"key", "openai", "api_key", false, true},
		{"key on a pool site", poolSite, "api_key", false, true},
		{"pool account", poolSite, store.NewAccountCredentialType(poolSite, uuid.New()), false, false},
		{"pool account forced", poolSite, store.NewAccountCredentialType(poolSite, uuid.New()), true, true},
		{"grok", "grok", grokType, false, false},
		{"grok forced", "grok", grokType, true, true},
	} {
		ctx := withRouteAffinity(context.Background(), &routeengine.AffinityResult{Applied: true, Forced: tc.forced, SiteModelID: siteModel, CredentialID: wanted})
		candidate := routeengine.Candidate{Site: routeengine.CandidateSite{SiteType: tc.siteType}, Model: routeengine.CandidateModel{SiteModelID: siteModel}}
		other := store.GatewayCredential{Credential: store.SiteCredential{ID: uuid.New(), CredentialType: tc.credentialType}}
		credentials := []store.GatewayCredential{other, {Credential: store.SiteCredential{ID: wanted, CredentialType: tc.credentialType}}}

		got := preferAffinityCredential(ctx, candidate, credentials)
		if moved := got[0].Credential.ID == wanted; moved != tc.moved || len(got) != 2 {
			t.Fatalf("%s: moved = %v", tc.name, moved)
		}
		if tc.siteType == "grok" {
			pool := grokAffinityPool(ctx, candidate, []grokCredentialCandidate{{Credential: credentials[0]}, {Credential: credentials[1]}})
			if len(pool) != map[bool]int{true: 1, false: 2}[tc.forced] || (tc.forced && pool[0].Credential.Credential.ID != wanted) {
				t.Fatalf("%s: pool = %v", tc.name, pool)
			}
		}
		candidate.Model.SiteModelID = uuid.New()
		if preferAffinityCredential(ctx, candidate, credentials)[0].Credential.ID != other.Credential.ID {
			t.Fatalf("%s: another seat was reordered", tc.name)
		}
	}
}

func TestResponseIDSnifferReadsSplitEvents(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	sniffer := &responseIDSniffer{}
	body := gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_split"}}`) +
		gatewaySSEEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"{\"response\":{\"id\":\"no\"}}"}`)
	for _, part := range []string{body[:7], body[7:50], body[50:]} {
		sniffer.observe([]byte(part))
		_, _ = recorder.WriteString(part)
	}
	if sniffer.id != "resp_split" {
		t.Fatalf("id = %q", sniffer.id)
	}
}

func TestRouteAffinityToolTurnAndSource(t *testing.T) {
	message := func(kind string, role string) canonicalMessage { return canonicalMessage{Type: kind, Role: role} }
	for name, item := range map[string]struct {
		messages []canonicalMessage
		want     bool
	}{
		"empty":                 {nil, false},
		"tool result":           {[]canonicalMessage{message("function_call", "assistant"), message("function_call_output", "")}, true},
		"text after result":     {[]canonicalMessage{message("function_call_output", ""), message("message", "user")}, true},
		"new turn after answer": {[]canonicalMessage{message("function_call_output", ""), message("message", "assistant"), message("message", "user")}, false},
	} {
		request := gatewayRequest{Canonical: &canonicalRequest{Messages: item.messages}}
		if got := routeAffinityToolTurn(request); got != item.want {
			t.Fatalf("%s: tool turn = %v, want %v", name, got, item.want)
		}
	}
	request := gatewayRequest{
		Payload:   map[string]any{"previous_response_id": "resp-a"},
		Canonical: &canonicalRequest{SourceProtocol: canonicalProtocolOpenAIResponses, Messages: []canonicalMessage{message("message", "user")}},
	}
	if source := routeAffinitySessionSource(request); source != "" {
		t.Fatalf("incremental request source = %q, want none", source)
	}
	delete(request.Payload, "previous_response_id")
	if routeAffinitySessionSource(request) == "" {
		t.Fatal("full request should have a session source")
	}
}
