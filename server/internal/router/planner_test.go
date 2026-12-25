package router

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func randomPlanUUID(r *rand.Rand) uuid.UUID {
	var id uuid.UUID
	for index := range id {
		id[index] = byte(r.IntN(256))
	}
	return id
}

func pickOne[T any](r *rand.Rand, values ...T) T {
	return values[r.IntN(len(values))]
}

func randomFloat(r *rand.Rand, values ...float64) sql.NullFloat64 {
	if r.IntN(3) == 0 {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: pickOne(r, values...), Valid: true}
}

func randomPlanInput(r *rand.Rand) ([]store.RouteCandidateRow, []store.RouteCooldown, CandidateQuery) {
	siteIDs := make([]uuid.UUID, 1+r.IntN(6))
	for index := range siteIDs {
		siteIDs[index] = randomPlanUUID(r)
	}
	rows := make([]store.RouteCandidateRow, r.IntN(10))
	for index := range rows {
		siteID := pickOne(r, siteIDs...)
		rows[index] = store.RouteCandidateRow{
			SiteID:                            siteID,
			SiteName:                          pickOne(r, "a", "b", "c", "d"),
			SiteType:                          pickOne(r, "openai", "newapi", "openai", "blocked"),
			SiteStatus:                        pickOne(r, "active", "active", "active", "active", "paused"),
			SiteEnabled:                       r.IntN(10) != 0,
			SiteRoutingPriority:               pickOne(r, 1.0, 1.0, 2.0),
			SiteMeta:                          store.JSON(pickOne(r, `{}`, `{}`, `{"gateway":{"responses_tool_policy":"compatibility","disabled_responses_tools":["image_generation"]}}`)),
			SiteModelID:                       randomPlanUUID(r),
			SiteModelStatus:                   pickOne(r, "active", "active", "active", "active", "inactive"),
			UpstreamModelName:                 pickOne(r, "model-x", "mimo-v2.5-tts"),
			SupportedEndpointTypes:            pickOne(r, []string{"openai"}, []string{"openai-response"}, []string{"openai-image"}, []string{"openai", "google-gemini"}),
			SiteHealthStatus:                  pickOne(r, "healthy", "healthy", "degraded", "unknown", "down"),
			SiteHealthSuccessRate:             randomFloat(r, 0, 0.5, 1),
			ModelSuccessRate:                  randomFloat(r, 0, 0.5, 1),
			ModelRequestCount:                 pickOne(r, 0, 19, 20, 100),
			ModelAPIKeyCount:                  pickOne(r, 0, 1, 7),
			ModelAvailableKeyCount:            pickOne(r, 0, 1, 1, 7),
			SiteCredentialCount:               pickOne(r, 0, 1, 2),
			PreferredCredentialCostMultiplier: pickOne(r, 0.0, 0.5, 2.0),
			PricingInputValue:                 randomFloat(r, 1, 2, 3),
			PricingOutputValue:                randomFloat(r, 1, 5),
			PricingPerRequestValue:            randomFloat(r, 1, 2),
		}
	}
	cooldowns := []store.RouteCooldown{}
	for range r.IntN(5) {
		if len(rows) == 0 {
			break
		}
		row := pickOne(r, rows...)
		item := store.RouteCooldown{
			SiteID: row.SiteID,
			Source: pickOne(r, "gateway", "manual"),
			Reason: pickOne(r, "upstream_timeout", "upstream_model_not_found"),
			Scope:  "site",
		}
		if r.IntN(2) == 0 {
			item.Scope = "model"
			item.SiteModelID = uuid.NullUUID{UUID: row.SiteModelID, Valid: true}
		}
		if r.IntN(8) == 0 {
			item.SiteCredentialID = uuid.NullUUID{UUID: randomPlanUUID(r), Valid: true}
		}
		cooldowns = append(cooldowns, item)
	}
	query := CandidateQuery{
		EndpointType:    pickOne(r, "", "", "openai", "openai-response", "openai-image", "gemini-image"),
		ImageGeneration: r.IntN(5) == 0,
		Debug:           r.IntN(2) == 0,
		Limit:           pickOne(r, 0, 0, 0, 1, 3),
		FailoverLimit:   pickOne(r, 0, 1, 3, 10),
		Spread:          r.IntN(2) == 0,
		SpreadSeed:      pickOne(r, "", "conversation-1", "conversation-2", fmt.Sprint(r.IntN(1000))),
	}
	for _, row := range rows {
		switch r.IntN(20) {
		case 0:
			query.ExcludeSiteIDs = append(query.ExcludeSiteIDs, row.SiteID)
		case 1:
			query.ExcludeSiteModelIDs = append(query.ExcludeSiteModelIDs, row.SiteModelID)
		}
	}
	if len(rows) > 0 && r.IntN(5) == 0 {
		for _, row := range rows {
			if r.IntN(3) != 0 {
				query.AllowedSiteIDs = append(query.AllowedSiteIDs, row.SiteID)
			}
			if r.IntN(3) != 0 {
				query.AllowedSiteModelIDs = append(query.AllowedSiteModelIDs, row.SiteModelID)
			}
		}
	}
	return rows, cooldowns, query
}

func planTestSiteType(siteType string) bool { return siteType != "blocked" }

func TestPlannerMatchesLegacyOnRandomInputs(t *testing.T) {
	t.Parallel()

	service := NewService(nil)
	service.SetSiteTypeFilter(planTestSiteType)
	r := rand.New(rand.NewPCG(1, 2))
	nonEmpty := 0
	for iteration := range 5000 {
		rows, cooldowns, query := randomPlanInput(r)
		legacy := routeResult{planResult: planResult{Items: service.legacyCandidates(rows, cooldowns, query), Pick: RoutePick{Mode: RoutePickPriority, TierSize: 1}}}
		if query.Spread && len(legacy.Items) > 0 {
			legacy.Items, legacy.Pick = spreadCandidates(legacy.Items, query.SpreadSeed, nil)
		}
		planned := planCandidates(planInput{Rows: rows, Cooldowns: cooldowns, Query: query, SiteTypeAllowed: service.SiteTypeAllowed})
		current := routeResult{planResult: planned}
		if len(current.Items) > 0 {
			nonEmpty++
		}
		if query.Limit == 0 && len(planned.Items)+len(planned.Excluded) != len(rows) {
			t.Fatalf("iteration %d: %d items + %d excluded != %d rows", iteration, len(planned.Items), len(planned.Excluded), len(rows))
		}
		if legacy.Pick != current.Pick {
			t.Fatalf("iteration %d: pick = %#v, want %#v", iteration, current.Pick, legacy.Pick)
		}
		if query.Spread && query.SpreadSeed == "" {
			if !sameRouteOrder(legacy.Items, current.Items, true) {
				t.Fatalf("iteration %d: footing differs", iteration)
			}
			continue
		}
		legacyPlan, legacyErr := selectionPlan(legacy, query.FailoverLimit)
		currentPlan, currentErr := selectionPlan(current, query.FailoverLimit)
		if !reflect.DeepEqual(legacy.Items, current.Items) || !reflect.DeepEqual(legacyPlan, currentPlan) || legacyErr != currentErr {
			t.Fatalf("iteration %d: legacy %#v (%v) current %#v (%v)", iteration, legacy.Items, legacyErr, current.Items, currentErr)
		}
	}
	if nonEmpty < 1000 {
		t.Fatalf("only %d inputs produced candidates", nonEmpty)
	}
}

func TestPlannerExclusionReasons(t *testing.T) {
	t.Parallel()

	allowed := uuid.New()
	base := func() store.RouteCandidateRow {
		return store.RouteCandidateRow{SiteID: allowed, SiteModelID: uuid.New(), SiteType: "openai", SiteStatus: "active", SiteEnabled: true, SiteModelStatus: "active", SupportedEndpointTypes: []string{"openai"}, SiteCredentialCount: 1}
	}
	want := []string{ExcludedSiteDisabled, ExcludedSiteType, ExcludedModelInactive, ExcludedEndpoint, ExcludedImageToolDisabled, ExcludedNoKey, ExcludedNotAllowed, ExcludedByRequest, ExcludedCoolingHard}
	rows := make([]store.RouteCandidateRow, len(want))
	for index := range rows {
		rows[index] = base()
	}
	rows[0].SiteEnabled = false
	rows[1].SiteType = "blocked"
	rows[2].SiteModelStatus = "inactive"
	rows[3].SupportedEndpointTypes = []string{"openai-embedding"}
	rows[4].SiteMeta = store.JSON(`{"gateway":{"responses_tool_policy":"compatibility","disabled_responses_tools":["image_generation"]}}`)
	rows[5].SiteCredentialCount = 0
	rows[6].SiteID = uuid.New()
	result := planCandidates(planInput{
		Rows:            rows,
		Cooldowns:       []store.RouteCooldown{{SiteID: allowed, SiteModelID: uuid.NullUUID{UUID: rows[8].SiteModelID, Valid: true}, Source: "manual", Scope: "model"}},
		SiteTypeAllowed: planTestSiteType,
		Query: CandidateQuery{
			EndpointType:        "openai",
			ImageGeneration:     true,
			AllowedSiteIDs:      []uuid.UUID{allowed},
			ExcludeSiteModelIDs: []uuid.UUID{rows[7].SiteModelID},
		},
	})
	got := []string{}
	for _, item := range result.Excluded {
		got = append(got, item.Reason)
	}
	if len(result.Items) != 0 || !slices.Equal(got, want) {
		t.Fatalf("items = %d, reasons = %v, want %v", len(result.Items), got, want)
	}
}

func previewTestRows() routerRepositoryRows {
	rows := routerPlanRepositoryRows(uuid.New(), "gpt-test", []string{"a", "b", "c", "d"})
	for index := range rows.sites {
		rows.sites[index].RoutingPriority = 1
	}
	rows.healthStates = []store.SiteHealthState{
		{SiteID: rows.sites[0].ID, Status: "degraded"},
		{SiteID: rows.sites[1].ID, Status: "healthy"},
		{SiteID: rows.sites[2].ID, Status: "unknown"},
		{SiteID: rows.sites[3].ID, Status: "healthy"},
	}
	return rows
}

func TestPreviewWithoutSessionIsDeterministicByExpectedShare(t *testing.T) {
	t.Parallel()

	service := routerServiceWithRepositoryRows(t, previewTestRows())
	var first []string
	for range 20 {
		preview, err := service.Preview(context.Background(), CandidateQuery{ModelKey: "gpt-test"})
		if err != nil {
			t.Fatal(err)
		}
		names := goldenNames(preview.Items)
		if first == nil {
			first = names
		}
		if !slices.Equal(names, first) {
			t.Fatalf("order changed: %v then %v", first, names)
		}
		total, previous := 0.0, math.Inf(1)
		for index, item := range preview.WithShares(preview.Items) {
			if item.ExpectedShare > previous || item.Rank != index+1 {
				t.Fatalf("items not ordered by share: %#v", preview.Items)
			}
			previous = item.ExpectedShare
			total += item.ExpectedShare
		}
		if math.Abs(total-1) > 1e-9 {
			t.Fatalf("shares sum to %v", total)
		}
		if preview.Excluded == nil {
			t.Fatal("excluded must not be nil")
		}
	}
}

func TestExpectedSharesSumToOnePerFooting(t *testing.T) {
	t.Parallel()

	items := []Candidate{
		goldenCandidate("a", 1, 3, "healthy", false),
		goldenCandidate("b", 2, 3, "degraded", false),
		goldenCandidate("c", 3, 1, "healthy", false),
		goldenCandidate("d", 4, 3, "healthy", true),
		goldenCandidate("e", 5, 3, "down", true),
	}
	shares := expectedShares(items)
	for _, group := range [][]Candidate{items[:2], items[2:3], items[3:]} {
		total := 0.0
		for _, item := range group {
			total += shares[item.Model.SiteModelID]
		}
		if math.Abs(total-1) > 1e-9 {
			t.Fatalf("group share = %v", total)
		}
	}
}

func TestPreviewWithSessionMatchesGatewayPlan(t *testing.T) {
	t.Parallel()

	service := routerServiceWithRepositoryRows(t, previewTestRows())
	for index := range 30 {
		seed := fmt.Sprintf(" session %d ", index)
		query := CandidateQuery{ModelKey: "gpt-test", SpreadSeed: seed, FailoverLimit: 3, Spread: true}
		gateway, err := service.Plan(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := service.Preview(context.Background(), CandidateQuery{ModelKey: "gpt-test", SpreadSeed: seed})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := preview.Plan(0)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plan, gateway) {
			t.Fatalf("seed %q: preview %v gateway %v", seed, goldenNames(plan.Failover), goldenNames(gateway.Failover))
		}
		limited, err := service.Preview(context.Background(), CandidateQuery{ModelKey: "gpt-test", SpreadSeed: seed, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(limited.Items) != 1 || !reflect.DeepEqual(limited.Items[0], gateway.Selected) || limited.Share(gateway.Selected.Model.SiteModelID) != preview.Share(gateway.Selected.Model.SiteModelID) {
			t.Fatalf("seed %q: limited preview %v gateway lead %s", seed, goldenNames(limited.Items), gateway.Selected.Site.Name)
		}
	}
}

func shadowTestService(t *testing.T, rows routerRepositoryRows, onSites func(call int32, sites []store.Site)) (*Service, *bytes.Buffer) {
	t.Helper()

	var calls atomic.Int32
	db := routerOfflinePostgresGorm(t)
	if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		routerAssignRepositoryRows(tx, rows)
		if dest, ok := tx.Statement.Dest.(*[]store.Site); ok {
			copied := slices.Clone(*dest)
			onSites(calls.Add(1), copied)
			*dest = copied
		}
	}); err != nil {
		t.Fatalf("replace query callback: %v", err)
	}
	service := NewService(routerStoreBackedByGorm(t, db))
	output := &bytes.Buffer{}
	service.SetPlanner(PlannerShadow, slog.New(slog.NewTextHandler(output, nil)))
	return service, output
}

func TestShadowExecutesLegacyAndLogsOnlyDifferences(t *testing.T) {
	t.Parallel()

	for _, differ := range []bool{false, true} {
		rows := routerPlanRepositoryRows(uuid.New(), "gpt-test", []string{"first", "second"})
		service, output := shadowTestService(t, rows, func(call int32, sites []store.Site) {
			if differ && call > 1 {
				sites[1].RoutingPriority = 100
			}
		})
		plan, err := service.Plan(context.Background(), CandidateQuery{ModelKey: "gpt-test", Spread: true, SpreadSeed: "s"})
		if err != nil {
			t.Fatal(err)
		}
		service.shadowRuns.Wait()
		if plan.Selected.Site.Name != "first" {
			t.Fatalf("selected = %s, want the legacy result", plan.Selected.Site.Name)
		}
		logged := output.String()
		if differ != strings.Contains(logged, "route planner shadow mismatch") {
			t.Fatalf("differ = %v, log = %q", differ, logged)
		}
		if strings.Contains(logged, "https://") {
			t.Fatalf("log leaks site details: %q", logged)
		}
	}
}

func TestShadowPanicAndSaturationDoNotAffectRequest(t *testing.T) {
	t.Parallel()

	rows := routerPlanRepositoryRows(uuid.New(), "gpt-test", []string{"first"})
	service, output := shadowTestService(t, rows, func(call int32, _ []store.Site) {
		if call > 1 {
			panic("shadow boom")
		}
	})
	service.SetSiteTypeFilter(nil)
	list, err := service.Candidates(context.Background(), CandidateQuery{ModelKey: "gpt-test"})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("items = %d, err = %v", len(list.Items), err)
	}
	service.shadowRuns.Wait()
	if !strings.Contains(output.String(), "shadow boom") {
		t.Fatalf("log = %q", output.String())
	}

	for range shadowConcurrency {
		service.shadowSlots <- struct{}{}
	}
	done := make(chan struct{})
	go func() {
		service.shadow(context.Background(), CandidateQuery{ModelKey: "gpt-test"}, routeResult{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shadow blocked when saturated")
	}
}

func TestLegacyPlannerModeUsesLegacyPath(t *testing.T) {
	t.Parallel()

	service := routerServiceWithRepositoryRows(t, previewTestRows())
	query := CandidateQuery{ModelKey: "gpt-test", Spread: true, SpreadSeed: "s"}
	current, err := service.Plan(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	service.SetPlanner(PlannerLegacy, nil)
	legacy, err := service.Plan(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(current, legacy) {
		t.Fatalf("legacy = %v, current = %v", legacy.Selected.Site.Name, current.Selected.Site.Name)
	}
}
