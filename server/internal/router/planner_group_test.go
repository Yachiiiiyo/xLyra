package router

import (
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

type testSeatSite struct {
	name     string
	price    float64
	priority float64
	cooling  bool
}

type testMember struct {
	tier   int
	weight int
	pin    int
	sites  []testSeatSite
}

func testID(kind byte, n int) uuid.UUID {
	id := uuid.UUID{}
	id[0] = kind
	id[14] = byte(n >> 8)
	id[15] = byte(n)
	return id
}

func testGroupData(strategy string, members ...testMember) store.RouteGroupCandidates {
	data := store.RouteGroupCandidates{
		Group:  store.RouteGroup{ID: testID(1, 1), Name: "g", ModelName: "g", Enabled: true, Strategy: strategy},
		Models: map[uuid.UUID]store.CanonicalModel{},
		Rows:   map[uuid.UUID][]store.RouteCandidateRow{},
		Pins:   map[store.RouteSeatKey]store.RouteCandidateRow{},
		Keys:   map[uuid.UUID][]uuid.UUID{},
	}
	seat := 0
	for index, spec := range members {
		canonicalID := testID(2, index)
		data.Models[canonicalID] = store.CanonicalModel{ID: canonicalID, ModelKey: "m-" + strconv.Itoa(index)}
		for _, site := range spec.sites {
			seat++
			row := store.RouteCandidateRow{
				CanonicalModelID:       canonicalID,
				SiteID:                 testID(3, seat),
				SiteName:               site.name,
				SiteSlug:               site.name,
				SiteType:               "openai",
				SiteStatus:             "active",
				SiteEnabled:            true,
				SiteRoutingPriority:    site.priority,
				SiteModelID:            testID(4, seat),
				UpstreamModelName:      site.name,
				SiteModelStatus:        "active",
				ModelAPIKeyCount:       2,
				ModelAvailableKeyCount: 2,
				SiteCredentialCount:    2,
			}
			if site.price > 0 {
				row.PricingInputValue.Float64, row.PricingInputValue.Valid = site.price, true
				row.PricingOutputValue.Float64, row.PricingOutputValue.Valid = site.price, true
			}
			data.Rows[canonicalID] = append(data.Rows[canonicalID], row)
			if site.cooling {
				data.Cooldowns = append(data.Cooldowns, store.RouteCooldown{SiteID: row.SiteID, SiteModelID: uuid.NullUUID{UUID: row.SiteModelID, Valid: true}, Scope: "model", Source: "gateway", Reason: "upstream_transient_error"})
			}
		}
		member := store.RouteGroupMember{
			ID:               testID(5, index),
			Position:         index,
			Tier:             max(spec.tier, 1),
			Weight:           max(spec.weight, 1),
			Enabled:          true,
			CanonicalModelID: uuid.NullUUID{UUID: canonicalID, Valid: true},
		}
		if spec.pin > 0 {
			row := data.Rows[canonicalID][0]
			key := testID(6, spec.pin)
			member.SiteModelID = uuid.NullUUID{UUID: row.SiteModelID, Valid: true}
			member.SiteCredentialID = uuid.NullUUID{UUID: key, Valid: true}
			data.Pins[store.RouteSeatKey{SiteModelID: row.SiteModelID, CredentialID: key}] = row
			data.Keys[row.SiteModelID] = append(data.Keys[row.SiteModelID], key)
		}
		data.Members = append(data.Members, member)
	}
	return data
}

func seatNames(items []Candidate) []string {
	names := []string{}
	for _, item := range items {
		names = append(names, item.Site.Name)
	}
	return names
}

func sites(names ...string) []testSeatSite {
	result := []testSeatSite{}
	for _, name := range names {
		result = append(result, testSeatSite{name: name, priority: 1})
	}
	return result
}

func TestGroupPlanOrder(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		strategy string
		members  []testMember
		want     []string
	}{
		{"ordered follows position", "ordered", []testMember{{sites: sites("a")}, {sites: sites("b")}}, []string{"a", "b"}},
		{"tier before position", "ordered", []testMember{{tier: 2, sites: sites("a")}, {tier: 1, sites: sites("b")}}, []string{"b", "a"}},
		{"soft cooling after every tier", "ordered", []testMember{{sites: []testSeatSite{{name: "a", cooling: true}}}, {tier: 2, sites: sites("b")}}, []string{"b", "a"}},
		{"site priority inside member", "ordered", []testMember{{sites: []testSeatSite{{name: "low", priority: 1}, {name: "high", priority: 2}}}}, []string{"high", "low"}},
		{"cheapest unpriced last and ties by position", "cheapest", []testMember{
			{sites: sites("unpriced")},
			{sites: []testSeatSite{{name: "dear", price: 5}}},
			{sites: []testSeatSite{{name: "cheap", price: 1}}},
			{sites: []testSeatSite{{name: "cheap-later", price: 1}}},
		}, []string{"cheap", "cheap-later", "dear", "unpriced"}},
		{"attempt cap keeps three per member first", "ordered", []testMember{
			{sites: []testSeatSite{{name: "a1", priority: 5}, {name: "a2", priority: 4}, {name: "a3", priority: 3}, {name: "a4", priority: 2}, {name: "a5", priority: 1}}},
			{sites: sites("b1")},
		}, []string{"a1", "a2", "a3", "b1", "a4", "a5"}},
		{"surplus never passes into cooling", "ordered", []testMember{
			{sites: []testSeatSite{{name: "a1", priority: 4}, {name: "a2", priority: 3}, {name: "a3", priority: 2}, {name: "a4", priority: 1}}},
			{sites: []testSeatSite{{name: "cold", cooling: true}}},
		}, []string{"a1", "a2", "a3", "a4", "cold"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := planGroupCandidates(groupPlanInput{Data: testGroupData(tc.strategy, tc.members...)})
			if got := seatNames(result.Items); !slices.Equal(got, tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGroupPlanFailoverLimit(t *testing.T) {
	t.Parallel()

	members := []testMember{}
	for index := range 9 {
		members = append(members, testMember{sites: sites("s" + strconv.Itoa(index))})
	}
	result := planGroupCandidates(groupPlanInput{Data: testGroupData("ordered", members...)})
	for limit, want := range map[int]int{0: store.RouteGroupDefaultMaxAttempts, 200: 9} {
		plan, err := selectionPlan(routeResult{planResult: result}, limit)
		if err != nil {
			t.Fatal(err)
		}
		if got := 1 + len(plan.Failover); got != want {
			t.Fatalf("limit %d: seats = %d, want %d", limit, got, want)
		}
	}
}

func TestGroupPlanMaxAttempts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		limit int
		want  []string
	}{
		{1, []string{"a1"}},
		{3, []string{"a1", "b1", "c1"}},
		{10, []string{"a1", "a2", "a3", "b1", "b2", "b3", "c1", "c2", "c3", "a4"}},
	} {
		data := testGroupData("ordered",
			testMember{sites: sites("a1", "a2", "a3", "a4")},
			testMember{tier: 2, sites: sites("b1", "b2", "b3", "b4")},
			testMember{tier: 3, sites: sites("c1", "c2", "c3", "c4")},
		)
		data.Group.MaxAttempts = tc.limit
		result := planGroupCandidates(groupPlanInput{Data: data})
		plan, err := selectionPlan(routeResult{planResult: result}, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := seatNames(append([]Candidate{plan.Selected}, plan.Failover...))
		if !slices.Equal(got, tc.want) {
			t.Fatalf("limit %d: seats = %v, want %v", tc.limit, got, tc.want)
		}
		last := result.Items[len(result.Items)-1]
		pinned := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Affinity: &AffinityInput{Response: &AffinityRecord{SiteModelID: last.Model.SiteModelID}}}})
		plan, err = selectionPlan(routeResult{planResult: pinned}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Selected.Model.SiteModelID != last.Model.SiteModelID || 1+len(plan.Failover) != tc.limit {
			t.Fatalf("limit %d: affinity lead = %s, seats = %d", tc.limit, plan.Selected.Site.Name, 1+len(plan.Failover))
		}
		plan, err = selectionPlan(routeResult{planResult: result}, 200)
		if err != nil || 1+len(plan.Failover) != 12 {
			t.Fatalf("limit %d: explicit limit seats = %d, err = %v", tc.limit, 1+len(plan.Failover), err)
		}
	}
}

func TestGroupPlanWeightedShareIgnoresSiteCount(t *testing.T) {
	t.Parallel()

	data := testGroupData("weighted",
		testMember{weight: 3, sites: sites("a")},
		testMember{weight: 1, sites: sites("b1", "b2", "b3", "b4")},
	)
	first := 0
	const runs = 8000
	for index := range runs {
		result := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Spread: true, SpreadSeed: "session-" + strconv.Itoa(index)}})
		if result.Items[0].Group.MemberID == testID(5, 0) {
			first++
		}
	}
	if share := float64(first) / runs; math.Abs(share-0.75) > 0.03 {
		t.Fatalf("share = %.3f, want about 0.75", share)
	}
	preview := planGroupCandidates(groupPlanInput{Data: data, Preview: true, Query: CandidateQuery{Spread: true}})
	total := 0.0
	for _, item := range preview.Items {
		total += item.Group.ExpectedShare
	}
	if math.Abs(total-1) > 1e-9 {
		t.Fatalf("expected shares sum to %v", total)
	}
}

func TestGroupPlanWeightedStableWhenMemberDropsOut(t *testing.T) {
	t.Parallel()

	data := testGroupData("weighted", testMember{sites: sites("a")}, testMember{sites: sites("b")}, testMember{sites: sites("c")})
	smaller := data
	smaller.Members = data.Members[:2]
	for index := range 500 {
		query := CandidateQuery{Spread: true, SpreadSeed: "session-" + strconv.Itoa(index)}
		before := planGroupCandidates(groupPlanInput{Data: data, Query: query}).Items[0].Site.Name
		after := planGroupCandidates(groupPlanInput{Data: smaller, Query: query}).Items[0].Site.Name
		if before != "c" && before != after {
			t.Fatalf("session %d moved from %s to %s", index, before, after)
		}
	}
}

func TestGroupPlanDedupeAndPinnedKeys(t *testing.T) {
	t.Parallel()

	data := testGroupData("ordered", testMember{pin: 1, sites: sites("a")})
	siteModelID := data.Members[0].SiteModelID.UUID
	canonicalID := data.Members[0].CanonicalModelID.UUID
	second := testID(6, 2)
	data.Keys[siteModelID] = append(data.Keys[siteModelID], second)
	data.Pins[store.RouteSeatKey{SiteModelID: siteModelID, CredentialID: second}] = data.Rows[canonicalID][0]
	whole := store.RouteGroupMember{ID: testID(5, 1), Position: 1, Tier: 1, Weight: 1, Enabled: true, CanonicalModelID: data.Members[0].CanonicalModelID}
	data.Members = append(data.Members, whole, store.RouteGroupMember{ID: testID(5, 2), Position: 2, Tier: 1, Weight: 1, Enabled: true, CanonicalModelID: whole.CanonicalModelID})

	result := planGroupCandidates(groupPlanInput{Data: data})
	if len(result.Items) != 2 {
		t.Fatalf("seats = %d, want the pinned seat and one seat for the other key", len(result.Items))
	}
	pinned, rest := result.Items[0], result.Items[1]
	if !pinned.AllowsCredential(testID(6, 1)) || pinned.AllowsCredential(second) {
		t.Fatal("pinned seat must use only its key")
	}
	if rest.AllowsCredential(testID(6, 1)) || !rest.AllowsCredential(second) {
		t.Fatal("later seat must skip the pinned key")
	}

	missing := testGroupData("ordered", testMember{pin: 1, sites: sites("a")})
	missing.Pins = map[store.RouteSeatKey]store.RouteCandidateRow{}
	empty := planGroupCandidates(groupPlanInput{Data: missing})
	if len(empty.Items) != 0 || len(empty.Excluded) != 1 || empty.Excluded[0].Reason != ExcludedNoKey || empty.Excluded[0].Member == nil {
		t.Fatalf("result = %#v, excluded = %#v", empty.Items, empty.Excluded)
	}
}

func TestGroupPlanFallsBackWhenStrategyMisbehaves(t *testing.T) {
	t.Parallel()

	for name, strategy := range map[string]groupStrategy{
		"drops a seat":      func(seats []Candidate, _ strategyOptions) []Candidate { return seats[1:] },
		"duplicates a seat": func(seats []Candidate, _ strategyOptions) []Candidate { return []Candidate{seats[0], seats[0]} },
		"panics":            func([]Candidate, strategyOptions) []Candidate { panic("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			data := testGroupData("ordered", testMember{sites: sites("a")}, testMember{sites: sites("b")})
			result := planGroupCandidates(groupPlanInput{Data: data, Strategy: strategy})
			if got := seatNames(result.Items); !slices.Equal(got, []string{"a", "b"}) {
				t.Fatalf("order = %v", got)
			}
		})
	}
}
