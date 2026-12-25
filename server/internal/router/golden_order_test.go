package router

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

func goldenCandidate(name string, index int, priority float64, health string, cooling bool) Candidate {
	candidate := Candidate{Cooling: cooling}
	candidate.Site.Name = name
	candidate.Site.RoutingPriority = priority
	candidate.Model.SiteModelID = uuid.UUID{15: byte(index)}
	candidate.Health.Status = health
	return candidate
}

func goldenNames(items []Candidate) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Site.Name)
	}
	return names
}

func TestSpreadGoldenOrder(t *testing.T) {
	t.Parallel()

	flat := []Candidate{
		goldenCandidate("a", 1, 2, "healthy", false),
		goldenCandidate("b", 2, 2, "healthy", false),
		goldenCandidate("c", 3, 2, "healthy", false),
		goldenCandidate("d", 4, 2, "healthy", false),
	}
	mixed := []Candidate{
		goldenCandidate("a", 1, 3, "healthy", false),
		goldenCandidate("b", 2, 3, "degraded", false),
		goldenCandidate("c", 3, 3, "unknown", false),
		goldenCandidate("d", 4, 1, "healthy", false),
		goldenCandidate("e", 5, 1, "healthy", false),
		goldenCandidate("f", 6, 3, "healthy", true),
		goldenCandidate("g", 7, 3, "healthy", true),
	}
	cases := []struct {
		name  string
		items []Candidate
		seed  string
		want  []string
	}{
		{"flat one", flat, "conversation-1", []string{"d", "c", "b", "a"}},
		{"flat two", flat, "conversation-2", []string{"b", "a", "d", "c"}},
		{"flat three", flat, "conversation-3", []string{"b", "c", "d", "a"}},
		{"mixed one", mixed, "conversation-1", []string{"c", "b", "a", "d", "e", "f", "g"}},
		{"mixed two", mixed, "conversation-2", []string{"a", "b", "c", "e", "d", "f", "g"}},
		{"mixed three", mixed, "conversation-3", []string{"b", "c", "a", "e", "d", "f", "g"}},
	}
	for _, tc := range cases {
		ordered, _ := spreadCandidates(tc.items, tc.seed, nil)
		if got := goldenNames(ordered); !slices.Equal(got, tc.want) {
			t.Errorf("%s: order = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPlanGoldenOrderCoolingPriorityAndFailoverLimit(t *testing.T) {
	t.Parallel()

	names := []string{"low", "high-cooling", "high", "mid", "mid-cooling"}
	priorities := []float64{1, 5, 5, 3, 3}
	rows := routerPlanRepositoryRows(uuid.UUID{15: 100}, "gpt-5-mini", names)
	for index := range names {
		rows.sites[index].RoutingPriority = priorities[index]
		if names[index] == "high-cooling" || names[index] == "mid-cooling" {
			rows.cooldowns = append(rows.cooldowns, store.RouteCooldown{
				SiteID:      rows.sites[index].ID,
				SiteModelID: uuid.NullUUID{UUID: rows.siteModels[index].ID, Valid: true},
				Source:      "gateway",
				Scope:       "model",
				Reason:      "upstream_timeout",
				ActiveUntil: time.Now().Add(time.Hour),
			})
		}
	}
	service := routerServiceWithRepositoryRows(t, rows)

	cases := []struct {
		limit int
		want  []string
	}{
		{0, []string{"high", "mid", "low", "high-cooling"}},
		{1, []string{"high", "mid"}},
		{10, []string{"high", "mid", "low", "high-cooling", "mid-cooling"}},
	}
	for _, tc := range cases {
		plan, err := service.Plan(context.Background(), CandidateQuery{ModelKey: "openai/gpt-5-mini", FailoverLimit: tc.limit, Spread: true, SpreadSeed: "conversation-1"})
		if err != nil {
			t.Fatalf("limit %d: %v", tc.limit, err)
		}
		if got := goldenNames(append([]Candidate{plan.Selected}, plan.Failover...)); !slices.Equal(got, tc.want) {
			t.Errorf("limit %d: order = %#v, want %v", tc.limit, got, tc.want)
		}
	}
}
