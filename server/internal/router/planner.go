package router

import (
	"sort"
	"time"

	"github.com/google/uuid"

	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

const (
	ExcludedSiteDisabled      = "site_disabled"
	ExcludedSiteType          = "site_type"
	ExcludedModelInactive     = "model_inactive"
	ExcludedEndpoint          = "endpoint"
	ExcludedImageToolDisabled = "image_tool_disabled"
	ExcludedNoKey             = "no_key"
	ExcludedNotAllowed        = "not_allowed"
	ExcludedByRequest         = "excluded"
	ExcludedCoolingHard       = "cooling_hard"
)

type ExcludedCandidate struct {
	SiteID            uuid.UUID   `json:"site_id"`
	SiteName          string      `json:"site_name"`
	SiteSlug          string      `json:"site_slug"`
	SiteModelID       uuid.UUID   `json:"site_model_id"`
	UpstreamModelName string      `json:"upstream_model_name"`
	Reason            string      `json:"reason"`
	Member            *SeatMember `json:"member,omitempty"`
}

type planInput struct {
	Rows            []store.RouteCandidateRow
	Cooldowns       []store.RouteCooldown
	Query           CandidateQuery
	SiteTypeAllowed func(siteType string) bool
	Random          func() float64
	Preview         bool
}

type planResult struct {
	Items          []Candidate
	Pick           RoutePick
	Excluded       []ExcludedCandidate
	ExpectedShares map[uuid.UUID]float64
	Group          *store.RouteGroup
	Affinity       *AffinityResult
	Rule           *RuleHit
}

func planCandidates(input planInput) planResult {
	query := input.Query
	cooldownState := indexCooldowns(input.Cooldowns)
	allowedSites := uuidSet(query.AllowedSiteIDs)
	allowedModels := uuidSet(query.AllowedSiteModelIDs)
	excludedSites := uuidSet(query.ExcludeSiteIDs)
	excludedModels := uuidSet(query.ExcludeSiteModelIDs)

	result := planResult{Pick: RoutePick{Mode: RoutePickPriority, TierSize: 1}}
	candidates := make([]Candidate, 0, len(input.Rows))
	for _, row := range input.Rows {
		availableAPIKeys, totalAPIKeys := routeKeyCounts(row)
		reason := rowExclusion(row, availableAPIKeys, input.SiteTypeAllowed, query, cooldownState, planSets{
			allowedSites:   allowedSites,
			allowedModels:  allowedModels,
			excludedSites:  excludedSites,
			excludedModels: excludedModels,
		})
		if reason != "" {
			result.Excluded = append(result.Excluded, excludedCandidate(row, reason))
			continue
		}
		candidates = append(candidates, newCandidate(row, cooldownState, availableAPIKeys, totalAPIKeys))
	}

	limit := query.Limit
	query.Limit = 0
	result.Items = rankCandidates(candidates, query)
	if allCooling(result.Items) {
		orderByRecovery(result.Items)
		if input.Preview && query.Spread {
			result.ExpectedShares = leadShares(result.Items)
		}
		applyAffinity(&result, store.RouteGroupAffinityOff, query.Affinity, result.Items, uuid.Nil)
		result.Items = truncateCandidates(result.Items, limit)
		return result
	}
	ranked := result.Items
	if !input.Preview {
		result.Items = truncateCandidates(result.Items, limit)
	}
	if !query.Spread {
		applyAffinity(&result, store.RouteGroupAffinityOff, query.Affinity, ranked, uuid.Nil)
		if !input.Preview {
			result.Items = truncateCandidates(result.Items, limit)
		}
		return result
	}
	if input.Preview {
		result.ExpectedShares = expectedShares(result.Items)
	}
	if input.Preview && query.SpreadSeed == "" {
		result.Items, result.Pick = shareOrder(result.Items, result.ExpectedShares)
	} else {
		result.Items, result.Pick = spreadCandidates(result.Items, query.SpreadSeed, input.Random)
	}
	applyAffinity(&result, store.RouteGroupAffinityOff, query.Affinity, ranked, uuid.Nil)
	result.Items = truncateCandidates(result.Items, limit)
	return result
}

type planSets struct {
	allowedSites   map[uuid.UUID]struct{}
	allowedModels  map[uuid.UUID]struct{}
	excludedSites  map[uuid.UUID]struct{}
	excludedModels map[uuid.UUID]struct{}
}

func rowExclusion(row store.RouteCandidateRow, availableAPIKeys int, siteTypeAllowed func(string) bool, query CandidateQuery, cooldownState cooldownIndex, sets planSets) string {
	switch {
	case !row.SiteEnabled || row.SiteStatus != "active":
		return ExcludedSiteDisabled
	case siteTypeAllowed != nil && !siteTypeAllowed(row.SiteType):
		return ExcludedSiteType
	case row.SiteModelStatus != "active":
		return ExcludedModelInactive
	case !routeCandidateSupportsEndpoint(row, query.EndpointType):
		return ExcludedEndpoint
	case query.ImageGeneration && sitepkg.ResponsesToolDisabled(siteGatewayConfig(row.SiteMeta), sitepkg.ResponsesHostedToolImageGeneration):
		return ExcludedImageToolDisabled
	case availableAPIKeys <= 0:
		return ExcludedNoKey
	case !allowedBy(sets.allowedSites, row.SiteID) || !allowedBy(sets.allowedModels, row.SiteModelID):
		return ExcludedNotAllowed
	case contains(sets.excludedSites, row.SiteID) || contains(sets.excludedModels, row.SiteModelID):
		return ExcludedByRequest
	case contains(cooldownState.sites, row.SiteID) || contains(cooldownState.models, row.SiteModelID):
		return ExcludedCoolingHard
	}
	return ""
}

func excludedCandidate(row store.RouteCandidateRow, reason string) ExcludedCandidate {
	return ExcludedCandidate{
		SiteID:            row.SiteID,
		SiteName:          row.SiteName,
		SiteSlug:          row.SiteSlug,
		SiteModelID:       row.SiteModelID,
		UpstreamModelName: row.UpstreamModelName,
		Reason:            reason,
	}
}

func allowedBy(set map[uuid.UUID]struct{}, id uuid.UUID) bool {
	return set == nil || contains(set, id)
}

func contains[V any](set map[uuid.UUID]V, id uuid.UUID) bool {
	_, ok := set[id]
	return ok
}

func footingEnd(items []Candidate, start int) int {
	end := start + 1
	for end < len(items) && sameFooting(items[start], items[end]) {
		end++
	}
	return end
}

func expectedShares(items []Candidate) map[uuid.UUID]float64 {
	shares := make(map[uuid.UUID]float64, len(items))
	for start := 0; start < len(items); {
		end := footingEnd(items, start)
		total := 0.0
		for _, item := range items[start:end] {
			total += spreadWeight(item)
		}
		for _, item := range items[start:end] {
			shares[item.Model.SiteModelID] = spreadWeight(item) / total
		}
		start = end
	}
	return shares
}

func shareOrder(items []Candidate, shares map[uuid.UUID]float64) ([]Candidate, RoutePick) {
	pick := RoutePick{Mode: RoutePickPriority, TierSize: 1}
	ordered := append([]Candidate(nil), items...)
	for start := 0; start < len(ordered); {
		end := footingEnd(ordered, start)
		tier := ordered[start:end]
		sort.SliceStable(tier, func(i, j int) bool {
			return shares[tier[i].Model.SiteModelID] > shares[tier[j].Model.SiteModelID]
		})
		if start == 0 && end > 1 {
			pick = RoutePick{Mode: RoutePickRandom, TierSize: end}
		}
		start = end
	}
	for index := range ordered {
		ordered[index].Rank = index + 1
	}
	return ordered, pick
}

func routeKeyCounts(row store.RouteCandidateRow) (int, int) {
	availableAPIKeys := row.ModelAvailableKeyCount
	totalAPIKeys := row.ModelAPIKeyCount
	if row.SiteType != "newapi" && totalAPIKeys == 0 {
		availableAPIKeys = row.SiteCredentialCount
		totalAPIKeys = row.SiteCredentialCount
	}
	return availableAPIKeys, totalAPIKeys
}

func newCandidate(row store.RouteCandidateRow, cooldownState cooldownIndex, availableAPIKeys int, totalAPIKeys int) Candidate {
	cooling, coolingReason := false, ""
	var recoverAt time.Time
	if item, ok := cooldownState.transientSites[row.SiteID]; ok {
		cooling, coolingReason, recoverAt = true, item.Reason, item.ActiveUntil
	}
	if item, ok := cooldownState.transientModels[row.SiteModelID]; ok {
		cooling, coolingReason = true, item.Reason
		if item.ActiveUntil.After(recoverAt) {
			recoverAt = item.ActiveUntil
		}
	}
	gatewayCfg := siteGatewayConfig(row.SiteMeta)
	var pluginSettings map[string]map[string]any
	if gatewayCfg != nil {
		pluginSettings = gatewayCfg.PluginSettings
	}

	costMultiplier := row.PreferredCredentialCostMultiplier
	if costMultiplier <= 0 {
		costMultiplier = 1
	}
	baseInputValue := nullableFloat(row.PricingInputValue)
	baseOutputValue := nullableFloat(row.PricingOutputValue)
	basePerRequestValue := nullableFloat(row.PricingPerRequestValue)
	return Candidate{
		Cooling:       cooling,
		CoolingReason: coolingReason,
		RecoverAt:     recoverAt,
		Site: CandidateSite{
			ID:                     row.SiteID,
			Name:                   row.SiteName,
			Slug:                   row.SiteSlug,
			SiteType:               row.SiteType,
			BaseURL:                row.SiteBaseURL,
			RoutingPriority:        row.SiteRoutingPriority,
			ResponsesToolPolicy:    siteResponsesToolPolicy(row.SiteMeta),
			DisabledResponsesTools: siteDisabledResponsesTools(row.SiteMeta),
			PluginIDs:              sitepkg.SitePluginIDs(gatewayCfg),
			PluginSettings:         pluginSettings,
		},
		Model: CandidateModel{
			SiteModelID:            row.SiteModelID,
			UpstreamName:           row.UpstreamModelName,
			DisplayName:            row.SiteModelDisplayName,
			MatchSource:            row.MatchSource,
			MatchConfidence:        row.MatchConfidence,
			SupportedEndpointTypes: append([]string(nil), row.SupportedEndpointTypes...),
			PricingVariants:        row.PricingVariants,
			PluginMeta:             pluginMetaFromCapabilities(row.SiteModelCapabilities),
		},
		Health: CandidateHealth{
			Status:              row.SiteHealthStatus,
			RecentSuccessRate:   nullableFloat(row.SiteHealthSuccessRate),
			RecentAvgLatencyMS:  nullableInt64(row.SiteHealthAvgLatencyMS),
			ConsecutiveFailures: row.SiteHealthFailures,
			ModelSuccessRate:    nullableFloat(row.ModelSuccessRate),
			ModelAvgLatencyMS:   nullableInt64(row.ModelAvgLatencyMS),
			ModelRequestCount:   row.ModelRequestCount,
		},
		Availability: CandidateAvailability{
			AvailableAPIKeys: availableAPIKeys,
			TotalAPIKeys:     totalAPIKeys,
		},
		Credential: CandidateCredential{
			ID:                     nullableUUIDPointer(row.PreferredCredentialID),
			Name:                   nullStringText(row.PreferredCredentialName),
			RoutingPriority:        row.PreferredCredentialRoutingPriority,
			GroupName:              nullableString(row.PreferredCredentialGroupName),
			CacheDomain:            row.PreferredCredentialCacheDomain,
			UpstreamCostMultiplier: costMultiplier,
		},
		Pricing: CandidatePricing{
			GroupName:              nullableString(row.PricingGroupName),
			Currency:               nullableString(row.PricingCurrency),
			BaseInputValue:         baseInputValue,
			BaseOutputValue:        baseOutputValue,
			BasePerRequestValue:    basePerRequestValue,
			InputValue:             multipliedFloat(baseInputValue, costMultiplier),
			OutputValue:            multipliedFloat(baseOutputValue, costMultiplier),
			ImageRatio:             nullableFloat(row.PricingImageRatio),
			PerRequestValue:        multipliedFloat(basePerRequestValue, costMultiplier),
			BillingType:            nullableString(row.PricingBillingType),
			QuotaType:              nullableInt64(row.PricingQuotaType),
			UpstreamCostMultiplier: costMultiplier,
		},
	}
}

func rankCandidates(candidates []Candidate, query CandidateQuery) []Candidate {
	priceValues := make([]float64, 0)
	for _, item := range candidates {
		if value, ok := candidatePriceValue(item); ok {
			priceValues = append(priceValues, value)
		}
	}

	minPrice := 0.0
	maxPrice := 0.0
	if len(priceValues) > 0 {
		minPrice = priceValues[0]
		maxPrice = priceValues[0]
		for _, value := range priceValues[1:] {
			if value < minPrice {
				minPrice = value
			}
			if value > maxPrice {
				maxPrice = value
			}
		}
	}

	for index := range candidates {
		score, breakdown := scoreCandidate(candidates[index], minPrice, maxPrice)
		candidates[index].Score = score
		if query.Debug {
			candidates[index].ScoreBreakdown = breakdown
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Cooling != candidates[j].Cooling {
			return !candidates[i].Cooling
		}
		if candidates[i].Site.RoutingPriority != candidates[j].Site.RoutingPriority {
			return candidates[i].Site.RoutingPriority > candidates[j].Site.RoutingPriority
		}
		if candidates[i].Score == candidates[j].Score {
			return candidates[i].Site.Name < candidates[j].Site.Name
		}
		return candidates[i].Score > candidates[j].Score
	})

	for index := range candidates {
		candidates[index].Rank = index + 1
	}

	if query.Limit > 0 && len(candidates) > query.Limit {
		candidates = candidates[:query.Limit]
	}

	return candidates
}

func allCooling(items []Candidate) bool {
	for _, item := range items {
		if !item.Cooling {
			return false
		}
	}
	return len(items) > 0
}

func orderByRecovery(items []Candidate) {
	sort.SliceStable(items, func(i, j int) bool { return items[i].RecoverAt.Before(items[j].RecoverAt) })
	for index := range items {
		items[index].Rank = index + 1
	}
}

func leadShares(items []Candidate) map[uuid.UUID]float64 {
	shares := make(map[uuid.UUID]float64, len(items))
	for _, item := range items {
		shares[item.Model.SiteModelID] = 0
	}
	shares[items[0].Model.SiteModelID] = 1
	return shares
}

func truncateCandidates(items []Candidate, limit int) []Candidate {
	if limit > 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}
