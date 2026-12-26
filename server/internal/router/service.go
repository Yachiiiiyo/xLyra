package router

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/catalog"
	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

type Service struct {
	db             *store.Store
	siteTypeFilter func(siteType string) bool
	plannerMode    string
	logger         *slog.Logger
	shadowSlots    chan struct{}
	shadowRuns     sync.WaitGroup
	firstOutput    firstOutputTracker
}

type CandidateQuery struct {
	ModelKey            string
	GroupID             uuid.UUID
	EndpointType        string
	ImageGeneration     bool
	Debug               bool
	AllowedSiteIDs      []uuid.UUID
	AllowedSiteModelIDs []uuid.UUID
	ExcludeSiteIDs      []uuid.UUID
	ExcludeSiteModelIDs []uuid.UUID
	Limit               int
	FailoverLimit       int
	// Spread shuffles equal-priority candidates in Plan (see spreadCandidates).
	// SpreadSeed makes the shuffle stable for one conversation; empty means random.
	Spread     bool
	SpreadSeed string
	Affinity   *AffinityInput
	Features   func() RuleFeatures
}

type CandidateList struct {
	CanonicalModel store.CanonicalModel
	Items          []Candidate
}

type Candidate struct {
	Rank           int
	Score          float64
	Cooling        bool
	CoolingReason  string
	RecoverAt      time.Time `json:"-"`
	Site           CandidateSite
	Model          CandidateModel
	Health         CandidateHealth
	Availability   CandidateAvailability
	Credential     CandidateCredential
	Pricing        CandidatePricing
	ScoreBreakdown map[string]float64
	Group          *GroupSeat
}

type Selection struct {
	CanonicalModel store.CanonicalModel
	Candidate      Candidate
}

type SelectionPlan struct {
	CanonicalModel store.CanonicalModel
	Selected       Candidate
	Failover       []Candidate
	Pick           RoutePick
	Group          *store.RouteGroup
	Affinity       *AffinityResult
	Rule           *RuleHit
}

type CandidateSite struct {
	ID                     uuid.UUID
	Name                   string
	Slug                   string
	SiteType               string
	BaseURL                string
	RoutingPriority        float64
	ResponsesToolPolicy    string
	DisabledResponsesTools []string
	// PluginIDs are the plugins mounted on the site, in hook-search order.
	PluginIDs []string
	// PluginSettings maps a plugin id to the site's setting overrides.
	PluginSettings map[string]map[string]any
}

type CandidateModel struct {
	SiteModelID            uuid.UUID
	UpstreamName           string
	DisplayName            string
	MatchSource            string
	MatchConfidence        int
	SupportedEndpointTypes []string
	PricingVariants        store.JSON
	// PluginMeta is site_models.capabilities.plugin_meta.
	PluginMeta map[string]any
}

type CandidateHealth struct {
	Status              string
	RecentSuccessRate   *float64
	RecentAvgLatencyMS  *int64
	ConsecutiveFailures int
	ModelSuccessRate    *float64
	ModelAvgLatencyMS   *int64
	ModelRequestCount   int
}

type CandidateAvailability struct {
	AvailableAPIKeys int
	TotalAPIKeys     int
}

type CandidateCredential struct {
	ID                     *uuid.UUID
	Name                   string
	RoutingPriority        float64
	GroupName              *string
	CacheDomain            string
	UpstreamCostMultiplier float64
}

type CandidatePricing struct {
	GroupName              *string
	Currency               *string
	BaseInputValue         *float64
	BaseOutputValue        *float64
	BasePerRequestValue    *float64
	InputValue             *float64
	OutputValue            *float64
	ImageRatio             *float64
	PerRequestValue        *float64
	BillingType            *string
	QuotaType              *int64
	UpstreamCostMultiplier float64
}

type CooldownInput struct {
	SiteID           uuid.UUID
	SiteModelID      *uuid.UUID
	SiteCredentialID *uuid.UUID
	Scope            string
	Source           string
	Reason           string
	Duration         time.Duration
	Metadata         map[string]any
}

var ErrNoRouteCandidates = errors.New("no route candidates available")

func NewService(db *store.Store) *Service {
	return &Service{db: db, shadowSlots: make(chan struct{}, shadowConcurrency)}
}

// SetSiteTypeFilter installs an optional predicate consulted while building
// route candidates and, through SiteTypeAllowed, downstream model lists.
// A nil filter keeps every site type, which is the historical behavior.
func (s *Service) SetSiteTypeFilter(filter func(siteType string) bool) {
	if s == nil {
		return
	}
	s.siteTypeFilter = filter
}

// SiteTypeAllowed reports whether siteType may be offered to a downstream
// request. A nil service or a nil filter allows every type.
func (s *Service) SiteTypeAllowed(siteType string) bool {
	if s == nil || s.siteTypeFilter == nil {
		return true
	}
	return s.siteTypeFilter(siteType)
}

type routeResult struct {
	CanonicalModel store.CanonicalModel
	planResult
}

func (s *Service) Candidates(ctx context.Context, query CandidateQuery) (CandidateList, error) {
	query.Spread = false
	result, err := s.route(ctx, query)
	if err != nil {
		return CandidateList{}, err
	}
	return CandidateList{CanonicalModel: result.CanonicalModel, Items: result.Items}, nil
}

func (s *Service) route(ctx context.Context, query CandidateQuery) (routeResult, error) {
	if query.GroupID != uuid.Nil {
		return s.groupRoute(ctx, query, false)
	}
	switch s.plannerMode {
	case PlannerLegacy:
		return s.legacyRoute(ctx, query)
	case PlannerShadow:
		result, err := s.legacyRoute(ctx, query)
		if err == nil {
			shadowQuery := query
			shadowQuery.Affinity = nil
			s.shadow(ctx, shadowQuery, result)
		}
		return result, err
	default:
		return s.currentRoute(ctx, query, false)
	}
}

func (s *Service) currentRoute(ctx context.Context, query CandidateQuery, preview bool) (routeResult, error) {
	if query.GroupID != uuid.Nil {
		return s.groupRoute(ctx, query, preview)
	}
	return s.resolveRoute(ctx, query, func(canonicalModel store.CanonicalModel) (planResult, error) {
		rows, cooldowns, err := s.db.RouteCandidates(ctx, canonicalModel.ID)
		if err != nil {
			return planResult{}, err
		}
		return planCandidates(planInput{
			Rows:            rows,
			Cooldowns:       cooldowns,
			Query:           query,
			SiteTypeAllowed: s.SiteTypeAllowed,
			Preview:         preview,
		}), nil
	})
}

func (s *Service) resolveRoute(ctx context.Context, query CandidateQuery, plan func(store.CanonicalModel) (planResult, error)) (routeResult, error) {
	modelKey := strings.TrimSpace(query.ModelKey)
	if modelKey == "" {
		return routeResult{}, fmt.Errorf("model_key is required")
	}

	canonicalCandidates, err := s.resolveCanonicalModels(ctx, modelKey)
	if err != nil {
		return routeResult{}, err
	}

	var firstResult routeResult
	for index, canonicalModel := range canonicalCandidates {
		if index > 0 && len(query.AllowedSiteModelIDs) > 0 {
			break
		}
		planned, err := plan(canonicalModel)
		if err != nil {
			return routeResult{}, err
		}
		result := routeResult{CanonicalModel: canonicalModel, planResult: planned}
		if index == 0 {
			firstResult = result
		}
		if len(result.Items) > 0 {
			return result, nil
		}
	}

	return firstResult, nil
}

func pluginMetaFromCapabilities(raw store.JSON) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var capabilities map[string]any
	if json.Unmarshal(raw, &capabilities) != nil {
		return nil
	}
	meta, _ := capabilities["plugin_meta"].(map[string]any)
	return meta
}

func routeCandidateSupportsEndpoint(row store.RouteCandidateRow, endpointType string) bool {
	endpointType = strings.TrimSpace(strings.ToLower(endpointType))
	if endpointType == "" {
		return true
	}
	if endpointType == "gemini-image" {
		for _, item := range row.SupportedEndpointTypes {
			supported := strings.TrimSpace(strings.ToLower(item))
			if supported == "google-gemini" || supported == "openai-image" {
				return true
			}
		}
		return false
	}
	if isMiMoV25TTSRouteModel(row.UpstreamModelName) {
		return endpointType == "openai" || endpointType == "openai-audio-speech"
	}
	for _, item := range row.SupportedEndpointTypes {
		if endpointTypeSameFamily(endpointType, strings.TrimSpace(strings.ToLower(item))) {
			return true
		}
	}
	return false
}

func isMiMoV25TTSRouteModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "mimo-v2.5-tts", "mimo-v2.5-tts-voicedesign", "mimo-v2.5-tts-voiceclone":
		return true
	default:
		return false
	}
}

func endpointTypeSameFamily(a, b string) bool {
	return endpointTypeFamily(a) != "" && endpointTypeFamily(a) == endpointTypeFamily(b)
}

func endpointTypeFamily(endpointType string) string {
	switch endpointType {
	case "openai", "openai-response", "anthropic-messages", "google-gemini":
		return "text"
	case "openai-image":
		return "image"
	case "openai-embedding":
		return "embedding"
	case "openai-audio-speech":
		return "audio-speech"
	case "systemone", "typesafe-systemone":
		return "systemone"
	default:
		return ""
	}
}

func siteGatewayConfig(meta store.JSON) *sitepkg.GatewayConfig {
	return sitepkg.GatewayConfigFromSiteMeta(meta)
}

func siteResponsesToolPolicy(meta store.JSON) string {
	cfg := sitepkg.GatewayConfigFromSiteMeta(meta)
	if cfg == nil {
		return sitepkg.ResponsesToolPolicyPassthrough
	}
	return sitepkg.NormalizeResponsesToolPolicy(cfg.ResponsesToolPolicy)
}

func siteDisabledResponsesTools(meta store.JSON) []string {
	cfg := sitepkg.GatewayConfigFromSiteMeta(meta)
	if cfg == nil {
		return nil
	}
	return sitepkg.NormalizeDisabledResponsesTools(cfg.DisabledResponsesTools)
}

func (s *Service) Select(ctx context.Context, query CandidateQuery) (Selection, error) {
	result, err := s.Candidates(ctx, query)
	if err != nil {
		return Selection{}, err
	}
	if len(result.Items) == 0 {
		return Selection{}, ErrNoRouteCandidates
	}

	return Selection{
		CanonicalModel: result.CanonicalModel,
		Candidate:      result.Items[0],
	}, nil
}

func (s *Service) Plan(ctx context.Context, query CandidateQuery) (SelectionPlan, error) {
	result, err := s.route(ctx, query)
	if err != nil {
		return SelectionPlan{}, err
	}
	return selectionPlan(result, query.FailoverLimit)
}

func selectionPlan(result routeResult, failoverLimit int) (SelectionPlan, error) {
	if len(result.Items) == 0 {
		return SelectionPlan{}, ErrNoRouteCandidates
	}

	if failoverLimit <= 0 {
		failoverLimit = 3
		if result.Group != nil {
			failoverLimit = result.Group.AttemptLimit() - 1
		}
	}

	failoverCapacity := failoverLimit
	if available := len(result.Items) - 1; failoverCapacity > available {
		failoverCapacity = available
	}
	failover := make([]Candidate, 0, failoverCapacity)
	for _, item := range result.Items[1:] {
		if len(failover) >= failoverLimit {
			break
		}
		failover = append(failover, item)
	}

	return SelectionPlan{
		CanonicalModel: result.CanonicalModel,
		Selected:       result.Items[0],
		Failover:       failover,
		Pick:           result.Pick,
		Group:          result.Group,
		Affinity:       result.Affinity,
		Rule:           result.Rule,
	}, nil
}

func (s *Service) ActiveCooldowns(ctx context.Context) ([]store.RouteCooldown, error) {
	return store.NewRouteCooldownRepository(s.db.DB()).ListActive(ctx, time.Now())
}

func (s *Service) Overview(ctx context.Context, since time.Time) ([]store.RouteOverviewRow, error) {
	return store.NewRouteInsightRepository(s.db.DB()).ListOverview(ctx, since)
}

func (s *Service) ActivateCooldown(ctx context.Context, input CooldownInput) (store.RouteCooldown, error) {
	scope := strings.TrimSpace(input.Scope)
	if scope == "" {
		if input.SiteModelID != nil {
			scope = "model"
		} else {
			scope = "site"
		}
	}

	source := strings.TrimSpace(input.Source)
	if source == "" {
		source = "manual"
	}

	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		reason = "cooldown"
	}

	duration := input.Duration
	if duration <= 0 {
		duration = 5 * time.Minute
	}

	var siteModelID any
	if input.SiteModelID != nil {
		siteModelID = *input.SiteModelID
	}
	var siteCredentialID any
	if input.SiteCredentialID != nil {
		siteCredentialID = *input.SiteCredentialID
	}

	metadata, _ := json.Marshal(input.Metadata)
	return store.NewRouteCooldownRepository(s.db.DB()).Activate(ctx, store.ActivateRouteCooldownParams{
		SiteID:           input.SiteID,
		SiteModelID:      siteModelID,
		SiteCredentialID: siteCredentialID,
		Scope:            scope,
		Source:           source,
		Reason:           reason,
		ActiveUntil:      time.Now().Add(duration),
		Metadata:         metadata,
	})
}

func (s *Service) ClearCooldown(ctx context.Context, siteID uuid.UUID, siteModelID *uuid.UUID, siteCredentialID *uuid.UUID, source string) error {
	var modelValue any
	if siteModelID != nil {
		modelValue = *siteModelID
	}
	var credentialValue any
	if siteCredentialID != nil {
		credentialValue = *siteCredentialID
	}
	return store.NewRouteCooldownRepository(s.db.DB()).ClearActive(ctx, siteID, modelValue, credentialValue, source)
}

func (s *Service) resolveCanonicalModel(ctx context.Context, modelKey string) (store.CanonicalModel, error) {
	return catalog.ResolveCanonicalModel(ctx, store.NewCanonicalModelRepository(s.db.DB()), modelKey)
}

func (s *Service) resolveCanonicalModels(ctx context.Context, modelKey string) ([]store.CanonicalModel, error) {
	return catalog.ResolveCanonicalModelCandidates(ctx, store.NewCanonicalModelRepository(s.db.DB()), modelKey)
}

var scoreComponents = []string{"site_health", "site_success_rate", "site_latency", "model_success_rate", "model_latency", "api_key_capacity", "price"}

func scoreCandidate(item Candidate, minPrice float64, maxPrice float64) (float64, map[string]float64) {
	breakdown := map[string]float64{
		"site_health":        healthScore(item.Health.Status),
		"site_success_rate":  successRateScore(item.Health.RecentSuccessRate, 10),
		"site_latency":       latencyScore(item.Health.RecentAvgLatencyMS, 5),
		"model_success_rate": successRateScore(item.Health.ModelSuccessRate, 30),
		"model_latency":      latencyScore(item.Health.ModelAvgLatencyMS, 15),
		"api_key_capacity":   float64(min(item.Availability.AvailableAPIKeys, 5)) * 3,
		"price":              priceScore(item, minPrice, maxPrice),
	}

	total := 0.0
	for _, name := range scoreComponents {
		total += breakdown[name]
	}

	return total, breakdown
}

type cooldownIndex struct {
	sites                 map[uuid.UUID]store.RouteCooldown
	models                map[uuid.UUID]store.RouteCooldown
	transientModels       map[uuid.UUID]store.RouteCooldown
	transientSites        map[uuid.UUID]store.RouteCooldown
	siteCredentialCounts  map[uuid.UUID]int
	modelCredentialCounts map[uuid.UUID]int
}

func indexCooldowns(items []store.RouteCooldown) cooldownIndex {
	index := cooldownIndex{
		sites:                 make(map[uuid.UUID]store.RouteCooldown),
		models:                make(map[uuid.UUID]store.RouteCooldown),
		transientModels:       make(map[uuid.UUID]store.RouteCooldown),
		transientSites:        make(map[uuid.UUID]store.RouteCooldown),
		siteCredentialCounts:  make(map[uuid.UUID]int),
		modelCredentialCounts: make(map[uuid.UUID]int),
	}
	for _, item := range items {
		if item.SiteCredentialID.Valid {
			if item.SiteModelID.Valid {
				index.modelCredentialCounts[item.SiteModelID.UUID]++
			} else {
				index.siteCredentialCounts[item.SiteID]++
			}
			continue
		}
		if item.SiteModelID.Valid {
			if store.TransientRouteCooldown(item) {
				index.transientModels[item.SiteModelID.UUID] = item
			} else {
				index.models[item.SiteModelID.UUID] = item
			}
			continue
		}
		if store.TransientRouteCooldown(item) {
			index.transientSites[item.SiteID] = item
			continue
		}
		index.sites[item.SiteID] = item
	}

	return index
}

func uuidSet(items []uuid.UUID) map[uuid.UUID]struct{} {
	if len(items) == 0 {
		return nil
	}

	result := make(map[uuid.UUID]struct{}, len(items))
	for _, item := range items {
		result[item] = struct{}{}
	}
	return result
}

func healthScore(status string) float64 {
	switch status {
	case "healthy":
		return 40
	case "degraded":
		return 22
	case "unknown":
		return 12
	default:
		return 0
	}
}

func successRateScore(rate *float64, maxScore float64) float64 {
	if rate == nil {
		return 0
	}
	return *rate * maxScore
}

func latencyScore(latency *int64, maxScore float64) float64 {
	if latency == nil {
		return 0
	}
	switch {
	case *latency <= 500:
		return maxScore
	case *latency <= 1500:
		return maxScore * 0.6
	case *latency <= 3000:
		return maxScore * 0.25
	default:
		return 0
	}
}

func priceScore(item Candidate, minPrice float64, maxPrice float64) float64 {
	value, ok := candidatePriceValue(item)
	if !ok {
		return 2
	}
	if maxPrice <= minPrice {
		return 10
	}
	return 10 * ((maxPrice - value) / (maxPrice - minPrice))
}

func candidatePriceValue(item Candidate) (float64, bool) {
	value := 0.0
	found := false
	if item.Pricing.PerRequestValue != nil {
		return *item.Pricing.PerRequestValue, true
	}
	if item.Pricing.InputValue != nil {
		value += *item.Pricing.InputValue
		found = true
	}
	if item.Pricing.OutputValue != nil {
		value += *item.Pricing.OutputValue
		found = true
	}
	return value, found
}

func nullableFloat(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	result := value.Float64
	return &result
}

func nullStringText(value sql.NullString) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

func nullableUUIDPointer(value uuid.NullUUID) *uuid.UUID {
	if !value.Valid {
		return nil
	}
	result := value.UUID
	return &result
}

func multipliedFloat(value *float64, multiplier float64) *float64 {
	if value == nil {
		return nil
	}
	result := *value * multiplier
	return &result
}

func nullableInt64(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	result := value.Int64
	return &result
}

func nullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
