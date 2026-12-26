package router

import (
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

func stableOrderData(strategy string) []string {
	got := []string{}
	for _, seed := range []string{"", "conversation-a", "conversation-b", "conversation-c"} {
		data := testGroupData(strategy,
			testMember{weight: 3, sites: []testSeatSite{{name: "a1", priority: 1, price: 4}, {name: "a2", priority: 1, price: 2}, {name: "a3", priority: 2, price: 9}}},
			testMember{weight: 2, sites: []testSeatSite{{name: "b1", priority: 1, price: 1}, {name: "b2", priority: 1}}},
			testMember{weight: 5, sites: []testSeatSite{{name: "c1", priority: 1, price: 3}, {name: "c2", priority: 1, price: 3, cooling: true}}},
			testMember{tier: 2, sites: []testSeatSite{{name: "d1", priority: 1, price: 1}}},
		)
		n := 0
		result := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Spread: true, SpreadSeed: seed}, Random: func() float64 { n++; return float64(n%9+1) / 11 }})
		got = append(got, strings.Join(seatNames(result.Items), " "))
	}
	return got
}

func TestExistingStrategiesKeepTheirOrder(t *testing.T) {
	t.Parallel()

	cheapest := "b1 a2 c1 a1 a3 b2 d1 c2"
	for strategy, want := range map[string][]string{
		"ordered":  {"a3 a1 a2 b2 b1 c1 d1 c2", "a3 a1 a2 b2 b1 c1 d1 c2", "a3 a2 a1 b1 b2 c1 d1 c2", "a3 a2 a1 b2 b1 c1 d1 c2"},
		"weighted": {"c1 a3 a1 a2 b2 b1 d1 c2", "b2 b1 a3 a1 a2 c1 d1 c2", "a3 a2 a1 c1 b1 b2 d1 c2", "c1 b2 b1 a3 a2 a1 d1 c2"},
		"cheapest": {cheapest, cheapest, cheapest, cheapest},
	} {
		if got := stableOrderData(strategy); !slices.Equal(got, want) {
			t.Errorf("%s = %#v", strategy, got)
		}
	}
}

func latencies(data store.RouteGroupCandidates, values map[string]time.Duration) map[uuid.UUID]time.Duration {
	result := map[uuid.UUID]time.Duration{}
	for _, rows := range data.Rows {
		for _, row := range rows {
			if value, ok := values[row.SiteName]; ok {
				result[row.SiteModelID] = value
			}
		}
	}
	return result
}

func seatByName(t *testing.T, items []Candidate, name string) Candidate {
	t.Helper()
	for _, item := range items {
		if item.Site.Name == name {
			return item
		}
	}
	t.Fatalf("seat %s is missing", name)
	return Candidate{}
}

func TestSpeedBandBoundaries(t *testing.T) {
	t.Parallel()

	data := testGroupData("fastest",
		testMember{sites: sites("base")}, testMember{sites: sites("edge1")}, testMember{sites: sites("over1")},
		testMember{sites: sites("edge2")}, testMember{sites: sites("over2")}, testMember{sites: sites("unknown")},
	)
	result := planGroupCandidates(groupPlanInput{Data: data, FirstOutput: latencies(data, map[string]time.Duration{
		"base": 100 * time.Millisecond, "edge1": 150 * time.Millisecond, "over1": 151 * time.Millisecond,
		"edge2": 300 * time.Millisecond, "over2": 301 * time.Millisecond,
	})})
	for name, want := range map[string]float64{"base": 1, "edge1": 1, "over1": 0.5, "edge2": 0.5, "over2": 0.25, "unknown": 1} {
		if got := seatByName(t, result.Items, name).Group.Factors.Speed; got != want {
			t.Errorf("%s speed = %v, want %v", name, got, want)
		}
	}
	if seatByName(t, result.Items, "unknown").Group.Factors.FirstOutputMS != nil || *seatByName(t, result.Items, "base").Group.Factors.FirstOutputMS != 100 {
		t.Fatal("first output milliseconds are wrong")
	}
}

func TestFastestOrdersByBandThenWeightedHash(t *testing.T) {
	t.Parallel()

	data := testGroupData("fastest",
		testMember{weight: 100, sites: sites("slow")},
		testMember{sites: sites("medium")},
		testMember{sites: sites("quick")},
		testMember{sites: sites("near")},
	)
	base := map[string]time.Duration{"slow": 900 * time.Millisecond, "medium": 250 * time.Millisecond, "quick": 100 * time.Millisecond, "near": 120 * time.Millisecond}
	shifted := map[string]time.Duration{"slow": 800 * time.Millisecond, "medium": 280 * time.Millisecond, "quick": 119 * time.Millisecond, "near": 101 * time.Millisecond}
	for _, seed := range []string{"a", "b", "c", "d"} {
		query := CandidateQuery{Spread: true, SpreadSeed: seed}
		first := seatNames(planGroupCandidates(groupPlanInput{Data: data, Query: query, FirstOutput: latencies(data, base)}).Items)
		second := seatNames(planGroupCandidates(groupPlanInput{Data: data, Query: query, FirstOutput: latencies(data, shifted)}).Items)
		if !slices.Equal(first, second) || !slices.Equal(first[2:], []string{"medium", "slow"}) {
			t.Fatalf("seed %s: %v then %v", seed, first, second)
		}
	}
	preview := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Spread: true}, Preview: true, FirstOutput: latencies(data, base)})
	if preview.Pick.TierSize != 2 {
		t.Fatalf("pick = %+v", preview.Pick)
	}
	for name, want := range map[string]float64{"quick": 0.5, "near": 0.5, "medium": 0, "slow": 0} {
		if got := seatByName(t, preview.Items, name).Group.ExpectedShare; got != want {
			t.Errorf("%s share = %v, want %v", name, got, want)
		}
	}
}

func TestSmartPriceFactorsStayInsideCurrencyAndBilling(t *testing.T) {
	t.Parallel()

	seat := func(currency string, value float64, perRequest bool) Candidate {
		item := Candidate{Pricing: CandidatePricing{Currency: &currency}}
		if perRequest {
			item.Pricing.PerRequestValue = &value
		} else {
			item.Pricing.InputValue = &value
		}
		return item
	}
	seats := []Candidate{
		seat("USD", 2, false), seat("USD", 3, false), seat("USD", 3.1, false), seat("USD", 6, false), seat("USD", 6.1, false),
		seat("CNY", 50, false), seat("USD", 40, true), {}, seat("EUR", 0, false), seat("EUR", 1, false),
	}
	factors := make([]SeatFactors, len(seats))
	for index := range factors {
		factors[index].Price = 1
	}
	applyPriceFactors(seats, factors)
	got := []float64{}
	for _, item := range factors {
		got = append(got, item.Price)
	}
	if want := []float64{1, 1, 0.5, 0.5, 0.25, 1, 1, 1, 1, 0.25}; !slices.Equal(got, want) {
		t.Fatalf("price factors = %v, want %v", got, want)
	}
}

func TestSmartQuotaFactors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	soon, late, past := now.Add(24*time.Hour).Format(time.RFC3339), now.Add(25*time.Hour).Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)
	entry := func(label string, remaining string, reset string) string {
		return `{"entries":[{"label":"` + label + `","limit":100,"remaining":` + remaining + `,"reset_at":"` + reset + `"}]}`
	}
	key := func(n int, usage string) store.RouteKeyUsage {
		return store.RouteKeyUsage{CredentialID: testID(6, n), Usage: store.JSON(usage)}
	}
	for _, tc := range []struct {
		name  string
		usage string
		want  float64
	}{
		{"missing", `{}`, 1},
		{"invalid", `[`, 1},
		{"low", entry("five_hour", "9.9", soon), 0.25},
		{"at threshold", entry("five_hour", "10", soon), 1},
		{"spare weekly", entry("weekly", "50", soon), 1.5},
		{"spare weekly far reset", entry("weekly", "90", late), 1},
		{"below half", entry("weekly", "49", soon), 1},
		{"short window", entry("five_hour", "90", soon), 1},
		{"stale window", entry("weekly", "1", past), 1},
		{"absolute only", `{"entries":[{"label":"balance","remaining":0.01}]}`, 1},
		{"percent unit", `{"entries":[{"label":"weekly","unit":"percent","remaining":5}]}`, 0.25},
		{"window object", `{"weekly":{"remaining_percent":80,"reset_at":"` + soon + `","limit_window_seconds":604800},"five_hour":{"used_percent":20}}`, 1.5},
		{"window object low", `{"five_hour":{"used_percent":95}}`, 0.25},
		{"account percent", `{"quota_status":"ok","unit":"percent","remaining":70,"period_type":"weekly","period_end":"` + soon + `"}`, 1.5},
	} {
		if got := quotaFactor(Candidate{}, []store.RouteKeyUsage{key(1, tc.usage)}, now); got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}

	keys := []store.RouteKeyUsage{key(1, entry("weekly", "1", soon)), key(2, entry("weekly", "60", soon))}
	pinned := testID(6, 1)
	if got := quotaFactor(Candidate{}, keys, now); got != 1.5 {
		t.Fatalf("site model factor = %v, want the best key", got)
	}
	if got := quotaFactor(Candidate{Group: &GroupSeat{PinnedCredentialID: &pinned}}, keys, now); got != 0.25 {
		t.Fatalf("pinned factor = %v, want the pinned key", got)
	}
}

func TestSmartCombinesFactorsIntoMemberWeights(t *testing.T) {
	t.Parallel()

	data := testGroupData("smart",
		testMember{weight: 2, sites: []testSeatSite{{name: "high", priority: 2, price: 8}, {name: "cheap", priority: 1, price: 2}}},
		testMember{weight: 1, sites: []testSeatSite{{name: "solo", priority: 1, price: 2}}},
	)
	result := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Spread: true}, Preview: true})

	if got, want := seatNames(result.Items), []string{"high", "cheap", "solo"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	high, cheap, solo := seatByName(t, result.Items, "high").Group, seatByName(t, result.Items, "cheap").Group, seatByName(t, result.Items, "solo").Group
	if high.Factors.Price != 0.25 || cheap.Factors.Price != 1 || high.Factors.Health != 0.7 {
		t.Fatalf("factors = %+v %+v", high.Factors, cheap.Factors)
	}
	if math.Abs(high.EffectiveWeight-1.4) > 1e-9 || cheap.EffectiveWeight != high.EffectiveWeight || math.Abs(solo.EffectiveWeight-0.7) > 1e-9 {
		t.Fatalf("effective weights = %v %v %v", high.EffectiveWeight, cheap.EffectiveWeight, solo.EffectiveWeight)
	}
	if math.Abs(high.ExpectedShare-2.0/3) > 1e-9 || cheap.ExpectedShare != 0 || math.Abs(solo.ExpectedShare-1.0/3) > 1e-9 {
		t.Fatalf("shares = %v %v %v", high.ExpectedShare, cheap.ExpectedShare, solo.ExpectedShare)
	}
}

func TestSmartLeadsFollowSharesAndStayWithTheSession(t *testing.T) {
	t.Parallel()

	data := testGroupData("smart",
		testMember{weight: 3, sites: []testSeatSite{{name: "a", priority: 1, price: 1}}},
		testMember{weight: 3, sites: []testSeatSite{{name: "b", priority: 1, price: 2}, {name: "b2", priority: 1, price: 10}}},
	)
	preview := planGroupCandidates(groupPlanInput{Data: data, Query: CandidateQuery{Spread: true}, Preview: true})
	leads := map[string]int{}
	const total = 4000
	for index := range total {
		query := CandidateQuery{Spread: true, SpreadSeed: "session-" + uuid.NewSHA1(uuid.Nil, []byte{byte(index), byte(index >> 8)}).String()}
		first := planGroupCandidates(groupPlanInput{Data: data, Query: query})
		leads[first.Items[0].Site.Name]++
		if index < 50 && !slices.Equal(seatNames(first.Items), seatNames(planGroupCandidates(groupPlanInput{Data: data, Query: query}).Items)) {
			t.Fatal("one session must keep one order")
		}
	}
	for _, item := range preview.Items {
		if got := float64(leads[item.Site.Name]) / total; math.Abs(got-item.Group.ExpectedShare) > 0.03 {
			t.Errorf("%s led %v of sessions, expected %v", item.Site.Name, got, item.Group.ExpectedShare)
		}
	}
}

func TestFirstOutputTrackerMedianWindowAndBound(t *testing.T) {
	t.Parallel()

	var tracker firstOutputTracker
	now := time.Unix(100_000, 0)
	id, other := testID(4, 1), testID(4, 2)
	tracker.record(id, 10*time.Millisecond, now)
	tracker.record(id, 30*time.Millisecond, now)
	if got := tracker.medians(now); len(got) != 0 {
		t.Fatalf("two samples = %v, want unknown", got)
	}
	tracker.record(id, 20*time.Millisecond, now)
	if got := tracker.medians(now)[id]; got != 20*time.Millisecond {
		t.Fatalf("median = %v", got)
	}
	tracker.record(id, 40*time.Millisecond, now)
	if got := tracker.medians(now)[id]; got != 25*time.Millisecond {
		t.Fatalf("even median = %v", got)
	}
	for index := range 30 {
		tracker.record(other, time.Duration(index+1)*time.Millisecond, now.Add(time.Minute))
	}
	if got := tracker.medians(now.Add(time.Minute))[other]; got != 20500*time.Microsecond || len(tracker.samples[other]) != 20 {
		t.Fatalf("bounded median = %v of %d", got, len(tracker.samples[other]))
	}
	got := tracker.medians(now.Add(30*time.Minute + time.Second))
	if _, ok := got[id]; ok || len(got) != 1 || len(tracker.samples) != 1 {
		t.Fatalf("after expiry = %v", got)
	}
}

func TestFirstOutputTrackerIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	service := NewService(nil)
	var group sync.WaitGroup
	for worker := range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range 200 {
				service.RecordFirstOutput(testID(4, worker%3), time.Duration(index+1)*time.Millisecond)
				service.firstOutput.medians(time.Now())
			}
		}()
	}
	group.Wait()
	if got := service.firstOutput.medians(time.Now()); len(got) != 3 {
		t.Fatalf("medians = %v", got)
	}
}

func TestNewStrategiesAreAccepted(t *testing.T) {
	t.Parallel()

	for _, strategy := range []string{"fastest", "smart"} {
		var group store.RouteGroup
		if err := applyRouteGroupInput(&group, RouteGroupInput{Name: "g", ModelName: "g", Strategy: strategy}); err != nil || group.Strategy != strategy {
			t.Fatalf("%s: %q %v", strategy, group.Strategy, err)
		}
	}
}
