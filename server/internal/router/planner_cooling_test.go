package router

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

func coolingRow(index int, name string, priority float64) store.RouteCandidateRow {
	return store.RouteCandidateRow{
		SiteID: testID(3, index), SiteName: name, SiteType: "openai", SiteStatus: "active", SiteEnabled: true, SiteRoutingPriority: priority,
		SiteModelID: testID(4, index), SiteModelStatus: "active", UpstreamModelName: name, SiteCredentialCount: 1,
	}
}

func modelCooling(row store.RouteCandidateRow, until time.Time) store.RouteCooldown {
	return store.RouteCooldown{SiteID: row.SiteID, SiteModelID: uuid.NullUUID{UUID: row.SiteModelID, Valid: true}, Scope: "model", Source: "gateway", Reason: "upstream_transient_error", ActiveUntil: until}
}

func TestPlanOrdersAllCoolingByRecovery(t *testing.T) {
	t.Parallel()

	now := time.Now()
	rows := []store.RouteCandidateRow{coolingRow(1, "high", 3), coolingRow(2, "mid", 2), coolingRow(3, "low", 1)}
	breaker := store.RouteCooldown{SiteID: rows[1].SiteID, Scope: "site", Source: "gateway", Reason: store.CooldownReasonUpstreamSiteBreaker, ActiveUntil: now.Add(4 * time.Minute)}
	cooldowns := []store.RouteCooldown{modelCooling(rows[0], now.Add(3*time.Minute)), modelCooling(rows[1], now.Add(time.Minute)), breaker, modelCooling(rows[2], now.Add(2*time.Minute))}
	want := []string{"low", "high", "mid"}

	for _, preview := range []bool{false, true} {
		for _, spread := range []bool{false, true} {
			input := planInput{Rows: rows, Cooldowns: cooldowns, Preview: preview, Query: CandidateQuery{Spread: spread}}
			result := planCandidates(input)
			if got := goldenNames(result.Items); !slices.Equal(got, want) {
				t.Fatalf("preview %v spread %v: order = %v, want %v", preview, spread, got, want)
			}
			if result.Pick.Mode != RoutePickPriority || result.Items[0].Rank != 1 || result.Items[2].Rank != 3 {
				t.Fatalf("pick = %#v, items = %#v", result.Pick, result.Items)
			}
			input.Query.Limit = 1
			if got := goldenNames(planCandidates(input).Items); !slices.Equal(got, want[:1]) {
				t.Fatalf("preview %v spread %v: limited = %v", preview, spread, got)
			}
		}
	}

	preview := planCandidates(planInput{Rows: rows, Cooldowns: cooldowns, Preview: true, Query: CandidateQuery{Spread: true}})
	if preview.ExpectedShares[rows[2].SiteModelID] != 1 || preview.ExpectedShares[rows[0].SiteModelID] != 0 || preview.ExpectedShares[rows[1].SiteModelID] != 0 {
		t.Fatalf("shares = %v", preview.ExpectedShares)
	}

	partial := planCandidates(planInput{Rows: rows, Cooldowns: cooldowns[:3]})
	if got := goldenNames(partial.Items); !slices.Equal(got, []string{"low", "high", "mid"}) {
		t.Fatalf("partial = %v", got)
	}
	partial = planCandidates(planInput{Rows: rows, Cooldowns: cooldowns[3:]})
	if got := goldenNames(partial.Items); !slices.Equal(got, []string{"high", "mid", "low"}) {
		t.Fatalf("partial = %v", got)
	}
}

func TestGroupPlanOrdersAllCoolingByRecovery(t *testing.T) {
	t.Parallel()

	now := time.Now()
	data := testGroupData("ordered",
		testMember{sites: []testSeatSite{{name: "a1", priority: 4, cooling: true}, {name: "a2", priority: 3, cooling: true}, {name: "a3", priority: 2, cooling: true}, {name: "a4", priority: 1, cooling: true}}},
		testMember{tier: 2, sites: []testSeatSite{{name: "b1", cooling: true}}},
	)
	for index, minutes := range []int{5, 2, 3, 4, 1} {
		data.Cooldowns[index].ActiveUntil = now.Add(time.Duration(minutes) * time.Minute)
	}

	for _, preview := range []bool{false, true} {
		query := CandidateQuery{Spread: true}
		result := planGroupCandidates(groupPlanInput{Data: data, Query: query, Preview: preview})
		if got := seatNames(result.Items); !slices.Equal(got, []string{"b1", "a2", "a3", "a4", "a1"}) {
			t.Fatalf("preview %v: order = %v", preview, got)
		}
		share := 0.0
		if preview {
			share = 1
		}
		if result.Items[0].Group.ExpectedShare != share || result.Items[1].Group.ExpectedShare != 0 || result.Pick.Mode != RoutePickPriority {
			t.Fatalf("preview %v: shares = %v %v", preview, result.Items[0].Group.ExpectedShare, result.Items[1].Group.ExpectedShare)
		}
		query.Limit = 2
		if got := seatNames(planGroupCandidates(groupPlanInput{Data: data, Query: query, Preview: preview}).Items); !slices.Equal(got, []string{"b1", "a2"}) {
			t.Fatalf("preview %v: limited = %v", preview, got)
		}
	}

	data.Cooldowns[4].ActiveUntil = now.Add(time.Hour)
	if got := seatNames(planGroupCandidates(groupPlanInput{Data: data}).Items); !slices.Equal(got, []string{"a2", "a3", "a4", "b1", "a1"}) {
		t.Fatalf("member cap order = %v", got)
	}
}

func TestShadowIgnoresRecoveryOrder(t *testing.T) {
	t.Parallel()

	rows := routerPlanRepositoryRows(uuid.New(), "gpt-test", []string{"first", "second"})
	for index, model := range rows.siteModels {
		rows.cooldowns = append(rows.cooldowns, modelCooling(store.RouteCandidateRow{SiteID: model.SiteID, SiteModelID: model.ID}, time.Now().Add(time.Duration(2-index)*time.Minute)))
	}
	service, output := shadowTestService(t, rows, func(int32, []store.Site) {})
	plan, err := service.Plan(context.Background(), CandidateQuery{ModelKey: "gpt-test"})
	if err != nil {
		t.Fatal(err)
	}
	service.shadowRuns.Wait()
	current, err := service.currentRoute(context.Background(), CandidateQuery{ModelKey: "gpt-test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Selected.Site.Name != "first" || current.Items[0].Site.Name != "second" {
		t.Fatalf("legacy = %s, current = %v", plan.Selected.Site.Name, goldenNames(current.Items))
	}
	if strings.Contains(output.String(), "route planner shadow mismatch") {
		t.Fatalf("log = %q", output.String())
	}
}
