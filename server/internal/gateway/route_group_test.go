package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/credential"
	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

type routeGroupFixture struct {
	*attemptFixture
	group   store.RouteGroup
	members []store.RouteGroupMember
	extra   map[uuid.UUID][]store.SiteCredential
	lookups int
	logs    []store.RequestLog
}

func newRouteGroupFixture(t *testing.T, sites ...attemptSite) *routeGroupFixture {
	t.Helper()

	f := &routeGroupFixture{attemptFixture: newAttemptFixture(t, sites...), extra: map[uuid.UUID][]store.SiteCredential{}}
	f.group = store.RouteGroup{ID: uuid.New(), Name: "team", ModelName: "team-model", Enabled: true, Strategy: store.RouteGroupStrategyOrdered, Access: store.RouteGroupAccessAll}
	db := f.handler.db.DB()
	if err := db.Callback().Query().After("attempt:extra").Register("route-group:query", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.RouteGroup:
			f.lookups++
			if len(tx.Statement.Vars) <= 1 || softMappingVarsContain(tx, f.group.ModelName) || softMappingVarsContain(tx, f.group.ID.String()) {
				*dest = []store.RouteGroup{f.group}
				if softMappingVarsContain(tx, "m-a") {
					*dest = nil
				}
			}
		case *[]store.RouteGroupMember:
			*dest = append([]store.RouteGroupMember(nil), f.members...)
		case *[]store.SiteModel:
			if len(*dest) == 0 {
				for _, model := range f.harness.siteModels {
					if len(tx.Statement.Vars) == 0 || softMappingVarsContain(tx, model.ID.String()) {
						*dest = append(*dest, model)
					}
				}
			}
		case *[]store.SiteCredential:
			for siteID, items := range f.extra {
				if softMappingVarsContain(tx, siteID.String()) || len(tx.Statement.Vars) == 0 {
					*dest = append(*dest, items...)
				}
			}
		}
	}); err != nil {
		t.Fatalf("register route group callback: %v", err)
	}
	if err := db.Callback().Create().After("gorm:create").Register("route-group:create", func(tx *gorm.DB) {
		if log, ok := tx.Statement.Dest.(*store.RequestLog); ok {
			f.logs = append(f.logs, *log)
		}
	}); err != nil {
		t.Fatalf("register route group create callback: %v", err)
	}
	return f
}

func (f *routeGroupFixture) member(canonicalKey string) store.RouteGroupMember {
	member := store.RouteGroupMember{
		ID:               uuid.New(),
		GroupID:          f.group.ID,
		Position:         len(f.members),
		Tier:             1,
		Weight:           1,
		Enabled:          true,
		CanonicalModelID: uuid.NullUUID{UUID: f.harness.canonicalModels[canonicalKey].ID, Valid: true},
	}
	f.members = append(f.members, member)
	return member
}

func (f *routeGroupFixture) calls() []string {
	calls := []string{}
	for _, event := range f.events() {
		if strings.HasPrefix(event, "call ") {
			calls = append(calls, strings.TrimPrefix(event, "call "))
		}
	}
	return calls
}

const routeGroupChatBody = `{"model":"team-model","messages":[{"role":"user","content":"hi"}],"stream":false}`

func TestRouteGroupFailsOverAcrossModels(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t,
		attemptSite{slug: "a", models: []string{"m-a"}, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError)}},
		attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{{body: attemptChatOK}}},
	)
	f.member("m-a")
	second := f.member("m-b")

	recorder := f.chat(routeGroupChatBody)

	assertAttemptResponse(t, recorder, http.StatusOK, attemptChatOK)
	if got, want := f.calls(), []string{"a m-a@a sk-test-a", "a m-a@a sk-test-a", "b m-b@b sk-test-b"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if len(f.logs) != 3 {
		t.Fatalf("logs = %d, want 3", len(f.logs))
	}
	last := f.logs[2]
	if last.CanonicalModelID.UUID != f.harness.canonicalModels["m-b"].ID {
		t.Fatalf("canonical model = %s, want m-b", last.CanonicalModelID.UUID)
	}
	if last.RouteGroupID.UUID != f.group.ID || last.RouteGroupMemberID.UUID != second.ID {
		t.Fatalf("route group ids = %s %s", last.RouteGroupID.UUID, last.RouteGroupMemberID.UUID)
	}
	metadata := map[string]any{}
	if err := json.Unmarshal(last.Metadata, &metadata); err != nil {
		t.Fatal(err)
	}
	if group, _ := metadata["route_group"].(map[string]any); group["name"] != "team" || metadata["requested_model"] != "team-model" {
		t.Fatalf("metadata = %v", metadata)
	}
}

func TestRouteGroupPinnedSeatUsesOnlyItsKey(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, attemptSite{slug: "a", models: []string{"m-a"}, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError)}})
	encrypted, masked, err := credential.NewService("test-master-key").Encrypt("sk-test-pinned")
	if err != nil {
		t.Fatal(err)
	}
	siteModel := f.harness.siteModels[0]
	pinned := store.SiteCredential{ID: uuid.New(), SiteID: siteModel.SiteID, CredentialType: "api_key", EncryptedSecret: encrypted, MaskedSecret: masked}
	f.extra[siteModel.SiteID] = []store.SiteCredential{pinned}
	f.members = []store.RouteGroupMember{{ID: uuid.New(), GroupID: f.group.ID, Tier: 1, Weight: 1, Enabled: true, SiteModelID: uuid.NullUUID{UUID: siteModel.ID, Valid: true}, SiteCredentialID: uuid.NullUUID{UUID: pinned.ID, Valid: true}}}

	f.chat(routeGroupChatBody)

	if got, want := f.calls(), slices.Repeat([]string{"a m-a@a sk-test-pinned"}, 2+failoverMaxReplans); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestRouteGroupDoesNotExposeMemberModels(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
	f.member("m-a")
	f.harness.apiKey.ModelPolicy = "allow_list"

	if recorder := f.chat(attemptChatBody); recorder.Code != http.StatusForbidden {
		t.Fatalf("direct member request status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder := f.chat(routeGroupChatBody); recorder.Code != http.StatusForbidden {
		t.Fatalf("unselected restricted key status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("calls = %v, want none", calls)
	}
}

func TestRouteGroupMappingTarget(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"hard", "soft"} {
		t.Run(mode, func(t *testing.T) {
			f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
			f.member("m-a")
			f.harness.apiKey.ModelMappings = store.JSON(`[{"pattern":"nickname","target":"team-model","mode":"` + mode + `"}]`)

			recorder := f.chat(strings.Replace(routeGroupChatBody, "team-model", "nickname", 1))

			if recorder.Code != http.StatusOK || len(f.calls()) != 1 {
				t.Fatalf("status = %d, calls = %v, body = %s", recorder.Code, f.calls(), recorder.Body.String())
			}
		})
	}
}

func TestRequestWithoutRouteGroupOnlyLooksTheGroupUp(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))

	assertAttemptResponse(t, f.chat(attemptChatBody), http.StatusOK, attemptChatOK)
	if f.lookups != 1 {
		t.Fatalf("group lookups = %d, want 1", f.lookups)
	}
}

func TestModelsListRouteGroups(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		modelPolicy string
		groupName   string
		noMembers   bool
		want        []string
	}{
		{name: "usable group is listed", groupName: "team-model", want: []string{"m-a", "m-b", "team-model"}},
		{name: "same name appears once", groupName: "m-a", want: []string{"m-a", "m-b"}},
		{name: "group without a seat is hidden", groupName: "team-model", noMembers: true, want: []string{"m-a", "m-b"}},
		{name: "restricted key without selection", modelPolicy: "allow_list", groupName: "team-model", want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRouteGroupFixture(t,
				attemptSite{slug: "a", models: []string{"m-a"}},
				attemptSite{slug: "b", models: []string{"m-b"}},
			)
			f.group.ModelName = tc.groupName
			if !tc.noMembers {
				f.member("m-a")
				f.member("m-b")
			}
			if tc.modelPolicy != "" {
				f.harness.apiKey.ModelPolicy = tc.modelPolicy
			}
			payload, err := f.handler.modelsPayloadForAPIKey(context.Background(), f.harness.apiKey)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{}
			for _, item := range payload["data"].([]map[string]any) {
				ids = append(ids, item["id"].(string))
			}
			slices.Sort(ids)
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("models = %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestUnavailablePinnedKeyDoesNotCoolTheSiteModel(t *testing.T) {
	t.Parallel()

	for name, pinned := range map[string]bool{"pinned seat": true, "whole model": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
			f.member("m-a")
			plan, err := f.handler.router.Plan(context.Background(), routeengine.CandidateQuery{GroupID: f.group.ID, EndpointType: "openai"})
			if err != nil {
				t.Fatal(err)
			}
			candidate := plan.Selected
			if pinned {
				gone := uuid.New()
				candidate.Group.PinnedCredentialID = &gone
			}
			f.mu.Lock()
			f.keysGone = !pinned
			f.mu.Unlock()
			request := gatewayRequest{DownstreamPath: gatewayEndpointChatCompletions, RequestedModel: "team-model", Payload: map[string]any{"model": "team-model", "messages": []any{}}}
			result := f.handler.forwardGatewayRequest(context.Background(), httptest.NewRecorder(), "req-pin", 1, f.harness.apiKey.ID, plan.CanonicalModel.ID, candidate, request, nil, openAIChatProtocolAdapter{})
			f.handler.cooldownAfterFailure(context.Background(), candidate, result)

			if result.errorType != "upstream_credential_unavailable" || len(f.calls()) != 0 {
				t.Fatalf("result = %#v calls = %v", result, f.calls())
			}
			if got := countEvents(f.events(), "cooldown "); (got == 0) != pinned {
				t.Fatalf("cooldowns = %d, events = %v", got, f.events())
			}
		})
	}
}

func TestEmptyRouteGroupKeepsTheModelListed(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
	groups, err := f.handler.usableRouteGroups(context.Background(), f.harness.apiKey)
	if err != nil || len(groups.groups) != 0 {
		t.Fatalf("empty group listed: %v err = %v", groups.groups, err)
	}
	f.member("m-a")
	groups, err = f.handler.usableRouteGroups(context.Background(), f.harness.apiKey)
	if err != nil || len(groups.groups) != 1 {
		t.Fatalf("groups = %v err = %v", groups.groups, err)
	}
}
