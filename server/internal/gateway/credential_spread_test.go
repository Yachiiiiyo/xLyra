package gateway

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

func spreadKeys(count int) []store.GatewayCredential {
	keys := make([]store.GatewayCredential, count)
	for index := range keys {
		id := uuid.UUID{15: byte(index + 1)}
		keys[index] = store.GatewayCredential{Credential: store.SiteCredential{ID: id, RoutingPriority: 1}, State: store.SiteAPIKeyState{SiteCredentialID: id}}
	}
	return keys
}

func keyIDs(keys []store.GatewayCredential) []uuid.UUID {
	ids := make([]uuid.UUID, len(keys))
	for index, key := range keys {
		ids[index] = key.Credential.ID
	}
	return ids
}

func sessionContext(session string) context.Context {
	return withCredentialSeed(context.Background(), gatewayRequest{DownstreamHeaders: http.Header{}, Payload: map[string]any{"prompt_cache_key": session}})
}

func TestCredentialSeedSources(t *testing.T) {
	t.Parallel()

	header := http.Header{}
	header.Set(claudeCodeGatewaySessionHeader, "s1")
	canonical := &canonicalRequest{SourceProtocol: canonicalProtocolOpenAIChat, Instructions: "be brief"}
	previous := map[string]any{"previous_response_id": "resp_1"}
	chat := gatewayRequest{DownstreamHeaders: http.Header{}, DownstreamPath: gatewayEndpointChatCompletions, Canonical: canonical}
	lineage := lineageAffinitySeed(chat)
	if lineage == "" {
		t.Fatal("chat request has no lineage seed")
	}

	for _, tc := range []struct {
		name    string
		request gatewayRequest
		want    credentialSeed
	}{
		{"session header wins", gatewayRequest{DownstreamHeaders: header, DownstreamPath: gatewayEndpointResponses, Payload: map[string]any{"prompt_cache_key": "k"}}, credentialSeed{value: "session:" + claudeCodeGatewaySessionHeader + ":s1", spread: true}},
		{"prompt cache key", gatewayRequest{DownstreamHeaders: http.Header{}, DownstreamPath: gatewayEndpointResponses, Payload: map[string]any{"prompt_cache_key": " k "}}, credentialSeed{value: "cache-key:k", spread: true}},
		{"responses stays fixed", gatewayRequest{DownstreamHeaders: http.Header{}, DownstreamPath: gatewayEndpointResponses, Canonical: canonical, Payload: previous}, credentialSeed{}},
		{"lineage ignores previous response", gatewayRequest{DownstreamHeaders: http.Header{}, DownstreamPath: gatewayEndpointChatCompletions, Canonical: canonical, Payload: previous}, credentialSeed{value: lineage, spread: true}},
		{"nothing identifying is random", gatewayRequest{DownstreamHeaders: http.Header{}, Payload: previous}, credentialSeed{spread: true}},
	} {
		if got := credentialSeedFor(tc.request); got != tc.want {
			t.Errorf("%s: seed = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

func TestSpreadCredentialsIsStableAndKeepsTiers(t *testing.T) {
	t.Parallel()

	keys := spreadKeys(6)
	keys[0].Credential.RoutingPriority, keys[1].Credential.RoutingPriority = 2, 2
	keys[5].State.RemainQuota = sql.NullInt64{Valid: true}
	original := keyIDs(keys)
	first := map[uuid.UUID]int{}
	for index := range 300 {
		ctx := sessionContext("conversation-" + strconv.Itoa(index))
		got := spreadCredentials(ctx, keys)
		if !slices.Equal(keyIDs(got), keyIDs(spreadCredentials(ctx, keys))) {
			t.Fatal("order changed within one conversation")
		}
		ids := keyIDs(got)
		if !slices.Contains(original[:2], ids[0]) || !slices.Contains(original[:2], ids[1]) || ids[5] != original[5] {
			t.Fatalf("order crossed priority or quota tiers: %v", ids)
		}
		first[ids[2]]++
	}
	if len(first) != 3 {
		t.Fatalf("middle tier leaders = %v, want all three keys", first)
	}
	if !slices.Equal(keyIDs(keys), original) {
		t.Fatal("input was reordered")
	}
	for name, ctx := range map[string]context.Context{"no seed": context.Background(), "stripped": withoutCredentialSeed(sessionContext("x"))} {
		if got := keyIDs(spreadCredentials(ctx, keys)); !slices.Equal(got, original) {
			t.Fatalf("%s: order = %v", name, got)
		}
	}
}

func TestSpreadCredentialsRemovalOnlyMovesItsOwnConversations(t *testing.T) {
	t.Parallel()

	keys := spreadKeys(4)
	removed := keys[1].Credential.ID
	remaining := slices.Delete(slices.Clone(keys), 1, 2)
	for index := range 200 {
		ctx := sessionContext("conversation-" + strconv.Itoa(index))
		before := keyIDs(spreadCredentials(ctx, keys))
		after := keyIDs(spreadCredentials(ctx, remaining))
		want := slices.DeleteFunc(before, func(id uuid.UUID) bool { return id == removed })
		if !slices.Equal(after, want) {
			t.Fatalf("after removal = %v, want %v", after, want)
		}
	}
}

func TestServeEndpointSpreadsKeysByConversation(t *testing.T) {
	ok := attemptReply{body: attemptChatOK}
	usedKeys := func(t *testing.T, send func(f *attemptFixture, index int) *httptest.ResponseRecorder) int {
		t.Helper()
		site := keyedSite("a", []string{"", "", ""}, ok)
		site.equalKeys = true
		f := newAttemptFixture(t, site)
		for index := range 24 {
			if recorder := send(f, index); recorder.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
			}
		}
		return len(f.handler.successes.credentials)
	}
	chat := func(content string) string {
		return `{"model":"m-a","messages":[{"role":"user","content":"` + content + `"}],"stream":false}`
	}

	if got := usedKeys(t, func(f *attemptFixture, _ int) *httptest.ResponseRecorder { return f.chat(chat("hi")) }); got != 1 {
		t.Errorf("one conversation used %d keys", got)
	}
	if got := usedKeys(t, func(f *attemptFixture, index int) *httptest.ResponseRecorder {
		return f.chat(chat("hi " + strconv.Itoa(index)))
	}); got < 2 {
		t.Errorf("different conversations used %d keys", got)
	}
	if got := usedKeys(t, func(f *attemptFixture, index int) *httptest.ResponseRecorder {
		return f.responses(context.Background(), `{"model":"m-a","input":"hi `+strconv.Itoa(index)+`"}`)
	}); got != 1 {
		t.Errorf("responses without a session used %d keys", got)
	}
}

func TestGrokSelectionIgnoresCredentialOrder(t *testing.T) {
	t.Parallel()

	candidates := []grokCredentialCandidate{}
	for index, key := range spreadKeys(5) {
		candidates = append(candidates, grokCredentialCandidate{Credential: key, RemainingQuota: int64(index % 2)})
	}
	reversed := slices.Clone(candidates)
	slices.Reverse(reversed)
	left, right := newCredentialWindowSelector(time.Minute), newCredentialWindowSelector(time.Minute)
	now := time.Now()
	left.now = func() time.Time { return now }
	right.now = left.now
	for range 12 {
		a, releaseA, _ := left.selectCredential(candidates)
		b, releaseB, _ := right.selectCredential(reversed)
		if a.Credential.Credential.ID != b.Credential.Credential.ID {
			t.Fatalf("selected %s and %s", a.Credential.Credential.ID, b.Credential.Credential.ID)
		}
		releaseA()
		releaseB()
	}
}

func TestPoolAccountsKeepPreviousOrder(t *testing.T) {
	t.Parallel()

	siteType := "acme.example/chat"
	now := time.Now()
	account := func(number int, remain int64, updated int) store.GatewayCredential {
		id := uuid.UUID{15: byte(number)}
		return store.GatewayCredential{
			Credential:     store.SiteCredential{ID: id, CredentialType: store.NewAccountCredentialType(siteType, id), RoutingPriority: 1, CreatedAt: now},
			State:          store.SiteAPIKeyState{SiteCredentialID: id, RemainQuota: sql.NullInt64{Int64: remain, Valid: true}},
			ModelUpdatedAt: now.Add(time.Duration(updated) * time.Hour),
		}
	}
	apiKey := spreadKeys(9)[8]
	apiKey.Credential.CredentialType = store.CredentialTypeAPIKey
	low, high, fresh := account(1, 1, 0), account(2, 50, 0), account(3, 1, 1)
	want := keyIDs([]store.GatewayCredential{high, apiKey, fresh, low})
	for _, input := range [][]store.GatewayCredential{{low, apiKey, high, fresh}, {fresh, apiKey, low, high}} {
		if got := keyIDs(orderPoolAccounts(siteType, input)); !slices.Equal(got, want) {
			t.Fatalf("order = %v, want %v", got, want)
		}
		weighted := orderPoolAccounts(siteType, input)
		sortPluginAccountsByQuota(weighted)
		if got := keyIDs(weighted); !slices.Equal(got, want) {
			t.Fatalf("quota weighted order = %v", got)
		}
	}
}
