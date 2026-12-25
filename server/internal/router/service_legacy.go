package router

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

// The legacy planner and the shadow comparison behind ROUTE_PLANNER; remove after one release.

const (
	PlannerNew    = "new"
	PlannerLegacy = "legacy"
	PlannerShadow = "shadow"

	shadowConcurrency = 4
	shadowTimeout     = 5 * time.Second
)

func (s *Service) SetPlanner(mode string, logger *slog.Logger) {
	if s == nil {
		return
	}
	s.plannerMode = mode
	s.logger = logger
}

func (s *Service) legacyRoute(ctx context.Context, query CandidateQuery) (routeResult, error) {
	result, err := s.resolveRoute(ctx, query, func(canonicalModel store.CanonicalModel) (planResult, error) {
		rows, err := store.NewRouteCandidateRepository(s.db.DB()).ListByCanonicalModel(ctx, canonicalModel.ID)
		if err != nil {
			return planResult{}, err
		}
		cooldowns, err := store.NewRouteCooldownRepository(s.db.DB()).ListActive(ctx, time.Now())
		if err != nil {
			return planResult{}, err
		}
		return planResult{Items: s.legacyCandidates(rows, cooldowns, query)}, nil
	})
	if err != nil {
		return routeResult{}, err
	}
	result.Pick = RoutePick{Mode: RoutePickPriority, TierSize: 1}
	if query.Spread && len(result.Items) > 0 {
		result.Items, result.Pick = spreadCandidates(result.Items, query.SpreadSeed, nil)
	}
	return result, nil
}

func (s *Service) legacyCandidates(rows []store.RouteCandidateRow, cooldowns []store.RouteCooldown, query CandidateQuery) []Candidate {
	cooldownState := indexCooldowns(cooldowns)
	allowedSites := uuidSet(query.AllowedSiteIDs)
	allowedModels := uuidSet(query.AllowedSiteModelIDs)
	excludedSites := uuidSet(query.ExcludeSiteIDs)
	excludedModels := uuidSet(query.ExcludeSiteModelIDs)

	candidates := make([]Candidate, 0, len(rows))
	for _, row := range rows {
		availableAPIKeys, totalAPIKeys := routeKeyCounts(row)

		if !row.SiteEnabled || row.SiteStatus != "active" {
			continue
		}
		if !s.SiteTypeAllowed(row.SiteType) {
			continue
		}
		if row.SiteModelStatus != "active" {
			continue
		}
		if !routeCandidateSupportsEndpoint(row, query.EndpointType) {
			continue
		}
		if query.ImageGeneration && sitepkg.ResponsesToolDisabled(siteGatewayConfig(row.SiteMeta), sitepkg.ResponsesHostedToolImageGeneration) {
			continue
		}
		if availableAPIKeys <= 0 {
			continue
		}
		if allowedSites != nil {
			if _, ok := allowedSites[row.SiteID]; !ok {
				continue
			}
		}
		if allowedModels != nil {
			if _, ok := allowedModels[row.SiteModelID]; !ok {
				continue
			}
		}
		if _, ok := excludedSites[row.SiteID]; ok {
			continue
		}
		if _, ok := excludedModels[row.SiteModelID]; ok {
			continue
		}
		if _, ok := cooldownState.sites[row.SiteID]; ok {
			continue
		}
		if _, ok := cooldownState.models[row.SiteModelID]; ok {
			continue
		}
		candidates = append(candidates, newCandidate(row, cooldownState, availableAPIKeys, totalAPIKeys))
	}
	return rankCandidates(candidates, query)
}

func (s *Service) shadow(ctx context.Context, query CandidateQuery, legacy routeResult) {
	select {
	case s.shadowSlots <- struct{}{}:
	default:
		return
	}
	legacy.Items = slices.Clone(legacy.Items)
	query.AllowedSiteIDs = slices.Clone(query.AllowedSiteIDs)
	query.AllowedSiteModelIDs = slices.Clone(query.AllowedSiteModelIDs)
	query.ExcludeSiteIDs = slices.Clone(query.ExcludeSiteIDs)
	query.ExcludeSiteModelIDs = slices.Clone(query.ExcludeSiteModelIDs)
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	s.shadowRuns.Add(1)
	go func() {
		defer s.shadowRuns.Done()
		defer func() { <-s.shadowSlots }()
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Warn("route planner shadow panicked", "model_key", strings.TrimSpace(query.ModelKey), "panic", recovered)
			}
		}()
		shadowCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shadowTimeout)
		defer cancel()
		current, err := s.currentRoute(shadowCtx, query, false)
		if err != nil {
			logger.Warn("route planner shadow failed", "model_key", strings.TrimSpace(query.ModelKey), "error", err)
			return
		}
		random := query.Spread && query.SpreadSeed == ""
		if allCooling(current.Items) || sameRouteOrder(legacy.Items, current.Items, random) {
			return
		}
		logger.Warn("route planner shadow mismatch",
			"model_key", strings.TrimSpace(query.ModelKey),
			"legacy_site_model_ids", siteModelIDs(legacy.Items),
			"new_site_model_ids", siteModelIDs(current.Items))
	}()
}

func sameRouteOrder(a []Candidate, b []Candidate, random bool) bool {
	if len(a) != len(b) {
		return false
	}
	if !random {
		return slices.Equal(siteModelIDs(a), siteModelIDs(b))
	}
	for start := 0; start < len(a); {
		end := footingEnd(a, start)
		if footingEnd(b, start) != end || !sameFooting(a[start], b[start]) {
			return false
		}
		left, right := siteModelIDs(a[start:end]), siteModelIDs(b[start:end])
		slices.SortFunc(left, compareUUID)
		slices.SortFunc(right, compareUUID)
		if !slices.Equal(left, right) {
			return false
		}
		start = end
	}
	return true
}

func siteModelIDs(items []Candidate) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Model.SiteModelID)
	}
	return ids
}

func compareUUID(a uuid.UUID, b uuid.UUID) int {
	return slices.Compare(a[:], b[:])
}
