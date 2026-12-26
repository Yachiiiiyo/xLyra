package router

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

func affinityRecordOf(data store.RouteGroupCandidates, canonical int, seat int) *AffinityRecord {
	return &AffinityRecord{SiteModelID: data.Rows[testID(2, canonical)][seat].SiteModelID}
}

func TestDecideAffinity(t *testing.T) {
	t.Parallel()

	now := time.Unix(10_000, 0)
	warm, cool, gone := testID(4, 1), testID(4, 2), testID(4, 9)
	seats := []Candidate{
		{Model: CandidateModel{SiteModelID: testID(4, 3)}},
		{Model: CandidateModel{SiteModelID: warm}},
		{Model: CandidateModel{SiteModelID: cool}, Cooling: true},
	}
	record := func(id uuid.UUID, tokens int, age time.Duration) *AffinityRecord {
		return &AffinityRecord{SiteModelID: id, CachedTokens: tokens, UpdatedAt: now.Add(-age)}
	}

	for _, tc := range []struct {
		name    string
		mode    string
		input   AffinityInput
		applied bool
		reason  string
		forced  bool
		index   int
	}{
		{"response reference", "auto", AffinityInput{Response: record(warm, 0, time.Hour)}, true, "response", true, 1},
		{"response reference ignores off", "off", AffinityInput{Response: record(warm, 0, time.Hour)}, true, "response", true, 1},
		{"cooling response falls through", "off", AffinityInput{Response: record(cool, 0, 0)}, false, "off", false, -1},
		{"missing response falls through to session", "session", AffinityInput{Response: record(gone, 0, 0), Session: record(warm, 0, 0)}, true, "session", false, 1},
		{"off", "off", AffinityInput{Session: record(warm, 4096, 0)}, false, "off", false, -1},
		{"no record", "auto", AffinityInput{ToolTurn: true}, false, "no_record", false, -1},
		{"unavailable", "session", AffinityInput{Session: record(gone, 0, 0)}, false, "unavailable", false, -1},
		{"cooling", "session", AffinityInput{Session: record(cool, 0, 0), ToolTurn: true}, false, "cooling", false, -1},
		{"tool call", "auto", AffinityInput{Session: record(warm, 0, time.Hour), ToolTurn: true}, true, "tool_call", true, 1},
		{"tool call in session mode", "session", AffinityInput{Session: record(warm, 0, time.Hour), ToolTurn: true}, true, "tool_call", true, 1},
		{"session mode", "session", AffinityInput{Session: record(warm, 0, time.Hour)}, true, "session", false, 1},
		{"warm cache at both limits", "auto", AffinityInput{Session: record(warm, 1024, 5*time.Minute)}, true, "cache_warm", false, 1},
		{"small cache", "auto", AffinityInput{Session: record(warm, 1023, 0)}, false, "new_turn", false, -1},
		{"stale cache", "auto", AffinityInput{Session: record(warm, 1024, 5*time.Minute+time.Second)}, false, "new_turn", false, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.input.Now = now
			result, index := decideAffinity(tc.mode, tc.input, seats)
			if result.Applied != tc.applied || result.Reason != tc.reason || result.Forced != tc.forced || index != tc.index {
				t.Fatalf("result = %+v index %d", result, index)
			}
		})
	}
}

func TestDecideAffinityMatchesSeatsThatAllowTheKey(t *testing.T) {
	t.Parallel()

	siteModel, first, second := testID(4, 1), testID(6, 1), testID(6, 2)
	seats := []Candidate{
		{Model: CandidateModel{SiteModelID: siteModel}, Group: &GroupSeat{PinnedCredentialID: &first}},
		{Model: CandidateModel{SiteModelID: siteModel}, Group: &GroupSeat{ExcludedCredentialIDs: []uuid.UUID{first}}},
	}
	input := AffinityInput{Response: &AffinityRecord{SiteModelID: siteModel, CredentialID: second}}
	if _, index := decideAffinity("auto", input, seats); index != 1 {
		t.Fatalf("index = %d, want the seat that allows the key", index)
	}
}

func TestGroupPlanAffinityMovesOneSeatAfterMemberCapAndBeforeLimit(t *testing.T) {
	t.Parallel()

	data := testGroupData("ordered",
		testMember{sites: []testSeatSite{{name: "a1", priority: 5}, {name: "a2", priority: 4}, {name: "a3", priority: 3}, {name: "a4", priority: 2}}},
		testMember{sites: sites("b1")},
		testMember{sites: sites("c1")},
		testMember{sites: sites("d1")},
	)
	data.Group.Affinity = "session"
	query := CandidateQuery{Affinity: &AffinityInput{Session: affinityRecordOf(data, 0, 3)}}

	result := planGroupCandidates(groupPlanInput{Data: data, Query: query})
	if got, want := seatNames(result.Items), []string{"a4", "a1", "a2", "a3", "b1", "c1", "d1"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if result.Pick.Mode != RoutePickAffinity || result.Affinity == nil || !result.Affinity.Applied || result.Items[0].Rank != 1 {
		t.Fatalf("pick = %+v affinity = %+v", result.Pick, result.Affinity)
	}

	query.Limit = 2
	query.Affinity = &AffinityInput{Session: affinityRecordOf(data, 3, 0)}
	if got, want := seatNames(planGroupCandidates(groupPlanInput{Data: data, Query: query}).Items), []string{"d1", "a1"}; !slices.Equal(got, want) {
		t.Fatalf("limited order = %v, want %v", got, want)
	}
}

func TestPlanAffinityWithoutGroup(t *testing.T) {
	t.Parallel()

	data := testGroupData("ordered", testMember{sites: []testSeatSite{{name: "a", priority: 3}, {name: "b", priority: 2}, {name: "c", priority: 1}}})
	rows := data.Rows[testID(2, 0)]
	input := &AffinityInput{Response: &AffinityRecord{SiteModelID: rows[2].SiteModelID}}

	for _, spread := range []bool{false, true} {
		result := planCandidates(planInput{Rows: rows, Query: CandidateQuery{Spread: spread, Limit: 2, Affinity: input}})
		if got, want := seatNames(result.Items), []string{"c", "a"}; !slices.Equal(got, want) {
			t.Fatalf("spread %v order = %v, want %v", spread, got, want)
		}
		if result.Affinity.Reason != "response" {
			t.Fatalf("affinity = %+v", result.Affinity)
		}
	}
	if result := planCandidates(planInput{Rows: rows}); result.Affinity != nil {
		t.Fatalf("affinity = %+v, want none", result.Affinity)
	}
}

func TestGroupAffinityInput(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]string{"": "auto", "auto": "auto", "session": "session", "off": "off", "sticky": ""} {
		var group store.RouteGroup
		err := applyRouteGroupInput(&group, RouteGroupInput{Name: "g", ModelName: "g", Affinity: input})
		if (err != nil) != (want == "") || group.Affinity != want {
			t.Fatalf("affinity %q = %q, %v", input, group.Affinity, err)
		}
	}
}

func TestRouteGroupInputKeepsAffinityWhenOmitted(t *testing.T) {
	input := RouteGroupInput{Name: "group", ModelName: "model"}
	group := store.RouteGroup{Affinity: store.RouteGroupAffinitySession}
	if err := applyRouteGroupInput(&group, input); err != nil || group.Affinity != store.RouteGroupAffinitySession {
		t.Fatalf("affinity = %q, err = %v", group.Affinity, err)
	}
	group = store.RouteGroup{}
	if err := applyRouteGroupInput(&group, input); err != nil || group.Affinity != store.RouteGroupAffinityAuto {
		t.Fatalf("new group affinity = %q, err = %v", group.Affinity, err)
	}
}
