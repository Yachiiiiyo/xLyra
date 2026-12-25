package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Legacy uncached loader kept for the ROUTE_PLANNER=legacy|shadow switch; remove after one release.
func (r RouteCandidateRepository) ListByCanonicalModel(ctx context.Context, canonicalModelID uuid.UUID) ([]RouteCandidateRow, error) {
	canonical, err := NewCanonicalModelRepository(r.db).GetByID(ctx, canonicalModelID)
	if err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if canonical.Status != "active" {
		return []RouteCandidateRow{}, nil
	}
	siteModels, err := NewSiteModelRepository(r.db).ListByCanonical(ctx, canonicalModelID)
	if err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if len(siteModels) == 0 {
		return []RouteCandidateRow{}, nil
	}
	// Every lookup below is scoped to the sites and site models of this one
	// canonical model. Loading whole tables (health snapshots grow with every
	// request) made route selection cost grow with total traffic.
	siteIDs := make([]uuid.UUID, 0, len(siteModels))
	siteIDSeen := map[uuid.UUID]struct{}{}
	siteModelIDs := make([]uuid.UUID, 0, len(siteModels))
	for _, model := range siteModels {
		siteModelIDs = append(siteModelIDs, model.ID)
		if _, ok := siteIDSeen[model.SiteID]; !ok {
			siteIDSeen[model.SiteID] = struct{}{}
			siteIDs = append(siteIDs, model.SiteID)
		}
	}
	var sites []Site
	var healthStates []SiteHealthState
	var healthSnapshots []HealthSnapshot
	var apiKeyModels []SiteAPIKeyModel
	var credentials []SiteCredential
	var keyStates []SiteAPIKeyState
	var pricings []SiteModelPricing
	var overrides []SiteModelEndpointOverride
	if err := r.db.WithContext(ctx).Where("id IN ?", siteIDs).Find(&sites).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("site_id IN ?", siteIDs).Find(&healthStates).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).
		Where("site_model_id IN ? AND scope = ? AND source = ? AND checked_at >= ?", siteModelIDs, "model", "gateway", time.Now().Add(-modelHealthWindow)).
		Find(&healthSnapshots).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("site_model_id IN ?", siteModelIDs).Find(&apiKeyModels).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("site_id IN ?", siteIDs).Find(&credentials).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("site_id IN ?", siteIDs).Find(&keyStates).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where(&SiteModelPricing{Available: true}).Where("site_model_id IN ?", siteModelIDs).Find(&pricings).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	if err := r.db.WithContext(ctx).Where("site_model_id IN ?", siteModelIDs).Find(&overrides).Error; err != nil {
		return nil, fmt.Errorf("list route candidates: %w", err)
	}
	overrideByModel := map[uuid.UUID]SiteModelEndpointOverride{}
	for _, override := range overrides {
		overrideByModel[override.SiteModelID] = override
	}
	cooldowns, err := NewRouteCooldownRepository(r.db).ListActive(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	sitesByID := map[uuid.UUID]Site{}
	for _, site := range filterActiveSites(sites) {
		sitesByID[site.ID] = site
	}
	healthBySiteID := map[uuid.UUID]SiteHealthState{}
	for _, state := range healthStates {
		healthBySiteID[state.SiteID] = state
	}
	credentialsByID := map[uuid.UUID]SiteCredential{}
	for _, credential := range credentials {
		credentialsByID[credential.ID] = credential
	}
	keyStatesByCredentialID := map[uuid.UUID]SiteAPIKeyState{}
	for _, state := range keyStates {
		keyStatesByCredentialID[state.SiteCredentialID] = state
	}

	items := make([]RouteCandidateRow, 0, len(siteModels))
	for _, model := range siteModels {
		site := sitesByID[model.SiteID]
		if site.ID == uuid.Nil {
			continue
		}
		state := healthBySiteID[site.ID]
		row := RouteCandidateRow{
			CanonicalModelID:       canonical.ID,
			CanonicalModelKey:      canonical.ModelKey,
			CanonicalDisplayName:   canonical.DisplayName,
			PricingVariants:        canonical.PricingVariants,
			SiteID:                 site.ID,
			SiteName:               site.Name,
			SiteSlug:               site.Slug,
			SiteType:               site.SiteType,
			SiteBaseURL:            site.BaseURL,
			SiteStatus:             site.Status,
			SiteEnabled:            site.Enabled,
			SiteRoutingPriority:    site.RoutingPriority,
			SiteMeta:               site.Meta,
			SiteModelID:            model.ID,
			UpstreamModelName:      model.UpstreamName,
			SiteModelDisplayName:   model.DisplayName,
			SiteModelStatus:        model.Status,
			MatchSource:            model.MatchSource,
			MatchConfidence:        model.MatchConfidence,
			SiteHealthStatus:       defaultHealthStatus(state.Status),
			SiteHealthSuccessRate:  state.RecentSuccessRate,
			SiteHealthAvgLatencyMS: state.RecentAvgLatencyMS,
			SiteHealthFailures:     state.ConsecutiveFailures,
			SiteHealthCheckedAt:    state.CheckedAt,
		}
		fillModelHealth(&row, healthSnapshots)
		fillRouteKeyCounts(&row, apiKeyModels, credentialsByID, keyStatesByCredentialID, cooldowns)
		fillRouteSiteCredentialCount(&row, credentials, keyStatesByCredentialID, cooldowns)
		fillRoutePricing(&row, pricings)
		endpointPolicy, err := ResolveSiteModelEndpointPolicyForSite(canonical, model, overrideByModel[model.ID], site.SiteType, site.BaseURL)
		if err != nil {
			return nil, fmt.Errorf("resolve route candidate endpoint policy: %w", err)
		}
		row.SupportedEndpointTypes = endpointPolicy.SupportedEndpointTypes
		row.SiteModelCapabilities = model.Capabilities
		items = append(items, row)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].SiteName != items[j].SiteName {
			return items[i].SiteName < items[j].SiteName
		}
		return items[i].UpstreamModelName < items[j].UpstreamModelName
	})
	return items, nil
}
