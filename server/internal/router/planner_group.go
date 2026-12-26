package router

import (
	"context"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

const (
	groupAttemptCap       = 6
	groupAttemptPerMember = 3
	groupReservedModels   = 2
)

type SeatMember struct {
	ID     uuid.UUID `json:"id"`
	Tier   int       `json:"tier"`
	Weight int       `json:"weight"`
}

type GroupSeat struct {
	GroupID               uuid.UUID
	MemberID              uuid.UUID
	Position              int
	Tier                  int
	Weight                int
	CanonicalModel        store.CanonicalModel
	FirstOutputTimeoutMS  *int
	PinnedCredentialID    *uuid.UUID
	ExcludedCredentialIDs []uuid.UUID
	ExpectedShare         float64
	Factors               *SeatFactors `json:"factors,omitempty"`
	EffectiveWeight       float64      `json:"effective_weight,omitempty"`
}

func (c Candidate) CanonicalModelID(fallback uuid.UUID) uuid.UUID {
	if c.Group == nil {
		return fallback
	}
	return c.Group.CanonicalModel.ID
}

func (c Candidate) AllowsCredential(id uuid.UUID) bool {
	if c.Group == nil {
		return true
	}
	if pinned := c.Group.PinnedCredentialID; pinned != nil {
		return *pinned == id
	}
	return !slices.Contains(c.Group.ExcludedCredentialIDs, id)
}

func (c Candidate) RestrictsCredentials() bool {
	return c.Group != nil && (c.Group.PinnedCredentialID != nil || len(c.Group.ExcludedCredentialIDs) > 0)
}

type groupStrategy func(seats []Candidate, options strategyOptions) []Candidate

type strategyOptions struct {
	deterministic bool
	seed          string
	random        func() float64
	now           time.Time
	firstOutput   map[uuid.UUID]time.Duration
	keyUsage      map[uuid.UUID][]store.RouteKeyUsage
}

type groupPlanInput struct {
	Data            store.RouteGroupCandidates
	Query           CandidateQuery
	SiteTypeAllowed func(siteType string) bool
	Random          func() float64
	Preview         bool
	Strategy        groupStrategy
	Logger          *slog.Logger
	Now             time.Time
	FirstOutput     map[uuid.UUID]time.Duration
	Features        *RuleFeatures
}

type seatPartition struct {
	cooling bool
	tier    int
}

func (s *Service) groupRoute(ctx context.Context, query CandidateQuery, preview bool) (routeResult, error) {
	data, err := s.db.RouteGroupCandidates(ctx, query.GroupID)
	if err != nil {
		return routeResult{}, err
	}
	now := time.Now()
	var firstOutput map[uuid.UUID]time.Duration
	if data.Group.Strategy == store.RouteGroupStrategyFastest || data.Group.Strategy == store.RouteGroupStrategySmart {
		firstOutput = s.firstOutput.medians(now)
	}
	var features *RuleFeatures
	if query.Features != nil && slices.ContainsFunc(data.Rules, func(rule store.RouteGroupRule) bool { return rule.Enabled }) {
		value := query.Features()
		features = &value
	}
	planned := planGroupCandidates(groupPlanInput{
		Features:        features,
		Now:             now,
		FirstOutput:     firstOutput,
		Data:            data,
		Query:           query,
		SiteTypeAllowed: s.SiteTypeAllowed,
		Preview:         preview,
		Logger:          s.logger,
	})
	result := routeResult{planResult: planned}
	if len(planned.Items) > 0 {
		result.CanonicalModel = planned.Items[0].Group.CanonicalModel
	}
	return result, nil
}

func (s *Service) GroupSiteModelIDs(ctx context.Context, groupID uuid.UUID) ([]uuid.UUID, error) {
	data, err := s.db.RouteGroupCandidates(ctx, groupID)
	if err != nil {
		return nil, err
	}
	ids := []uuid.UUID{}
	for _, member := range data.Members {
		if !member.Enabled {
			continue
		}
		for _, row := range data.Rows[member.CanonicalModelID.UUID] {
			if !member.SiteModelID.Valid || member.SiteModelID.UUID == row.SiteModelID {
				ids = append(ids, row.SiteModelID)
			}
		}
	}
	return ids, nil
}

func planGroupCandidates(input groupPlanInput) planResult {
	query := input.Query
	data := input.Data
	group := data.Group
	result := planResult{Pick: RoutePick{Mode: RoutePickPriority, TierSize: 1}, Group: &group}

	seats, excluded := groupSeats(input)
	result.Excluded = excluded
	rankQuery := query
	rankQuery.Limit = 0
	seats = rankCandidates(seats, rankQuery)
	if allCooling(seats) {
		result.Items = coolingSeats(seats, data, query.Limit, input.Preview)
		applyAffinity(&result, group.Affinity, query.Affinity, result.Items, nil)
		return result
	}

	random := input.Random
	if random == nil {
		random = rand.Float64
	}
	options := strategyOptions{
		deterministic: !query.Spread || (input.Preview && query.SpreadSeed == ""),
		seed:          query.SpreadSeed,
		random:        random,
		now:           input.Now,
		firstOutput:   input.FirstOutput,
		keyUsage:      data.KeyUsage,
	}

	byMember := map[uuid.UUID][]Candidate{}
	for _, seat := range seats {
		byMember[seat.Group.MemberID] = append(byMember[seat.Group.MemberID], seat)
	}
	partitions := map[seatPartition][]Candidate{}
	keys := []seatPartition{}
	for _, member := range data.Members {
		items := byMember[member.ID]
		switch {
		case !query.Spread:
		case options.deterministic:
			items, _ = shareOrder(items, expectedShares(items))
		default:
			items, _ = spreadCandidates(items, query.SpreadSeed, random)
		}
		for _, item := range items {
			key := seatPartition{cooling: item.Cooling, tier: item.Group.Tier}
			if _, ok := partitions[key]; !ok {
				keys = append(keys, key)
			}
			partitions[key] = append(partitions[key], item)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].cooling != keys[j].cooling {
			return !keys[i].cooling
		}
		return keys[i].tier < keys[j].tier
	})

	strategy := input.Strategy
	if strategy == nil {
		strategy = strategyByName(group.Strategy)
	}
	ordered := make([]Candidate, 0, len(seats))
	for _, key := range keys {
		ordered = append(ordered, applyStrategy(strategy, partitions[key], options, group, input.Logger)...)
	}
	hit := matchRouteRule(data.Rules, input.Features)
	target := ruleTarget{}
	if hit != nil {
		target = ruleTargetOf(*hit, data.Members)
		var usable bool
		if ordered, usable = leadWithTarget(ordered, target); !usable {
			hit = nil
		}
	}
	ordered = dedupeSeats(ordered, data)
	var applied *ruleTarget
	if hit != nil {
		if prefix := targetPrefix(ordered, target); len(prefix) > 0 {
			result.Rule, applied = hit, &target
			result.Pick = pickRuleTarget(ordered, prefix, target, group.Strategy, query, input.Preview)
		}
	}
	if len(ordered) > 0 && applied == nil {
		if input.Preview {
			assignExpectedShares(ordered, group.Strategy)
		}
		result.Pick = groupPick(ordered, group.Strategy, query)
	}
	ordered = capSeatsPerMember(reserveFallbackModels(ordered))
	for index := range ordered {
		ordered[index].Rank = index + 1
	}
	result.Items = ordered
	applyAffinity(&result, group.Affinity, query.Affinity, ordered, applied)
	result.Items = truncateCandidates(result.Items, query.Limit)
	return result
}

func coolingSeats(seats []Candidate, data store.RouteGroupCandidates, limit int, preview bool) []Candidate {
	configured := make([]Candidate, 0, len(seats))
	for _, member := range data.Members {
		for _, seat := range seats {
			if seat.Group.MemberID == member.ID {
				configured = append(configured, seat)
			}
		}
	}
	orderByRecovery(configured)
	ordered := capSeatsPerMember(dedupeSeats(configured, data))
	for index := range ordered {
		ordered[index].Rank = index + 1
	}
	if preview && len(ordered) > 0 {
		ordered[0].Group.ExpectedShare = 1
	}
	return truncateCandidates(ordered, limit)
}

func groupSeats(input groupPlanInput) ([]Candidate, []ExcludedCandidate) {
	query := input.Query
	data := input.Data
	cooldownState := indexCooldowns(data.Cooldowns)
	sets := planSets{
		allowedSites:   uuidSet(query.AllowedSiteIDs),
		allowedModels:  uuidSet(query.AllowedSiteModelIDs),
		excludedSites:  uuidSet(query.ExcludeSiteIDs),
		excludedModels: uuidSet(query.ExcludeSiteModelIDs),
	}
	seats := []Candidate{}
	excluded := []ExcludedCandidate{}
	for _, member := range data.Members {
		if !member.Enabled || !member.CanonicalModelID.Valid {
			continue
		}
		canonical := data.Models[member.CanonicalModelID.UUID]
		for _, row := range data.Rows[member.CanonicalModelID.UUID] {
			if member.SiteModelID.Valid && member.SiteModelID.UUID != row.SiteModelID {
				continue
			}
			available, total := routeKeyCounts(row)
			var pinned *uuid.UUID
			if member.SiteCredentialID.Valid {
				id := member.SiteCredentialID.UUID
				pinned = &id
				pin, ok := data.Pins[store.RouteSeatKey{SiteModelID: row.SiteModelID, CredentialID: id}]
				if ok {
					row = pin
					available, total = 1, 1
				} else {
					available = 0
				}
			}
			if reason := rowExclusion(row, available, input.SiteTypeAllowed, query, cooldownState, sets); reason != "" {
				item := excludedCandidate(row, reason)
				item.Member = &SeatMember{ID: member.ID, Tier: member.Tier, Weight: max(member.Weight, 1)}
				excluded = append(excluded, item)
				continue
			}
			candidate := newCandidate(row, cooldownState, available, total)
			candidate.Group = &GroupSeat{
				GroupID:              data.Group.ID,
				MemberID:             member.ID,
				Position:             member.Position,
				Tier:                 member.Tier,
				Weight:               max(member.Weight, 1),
				CanonicalModel:       canonical,
				FirstOutputTimeoutMS: data.Group.FirstOutputTimeoutMS,
				PinnedCredentialID:   pinned,
			}
			seats = append(seats, candidate)
		}
	}
	return seats, excluded
}

func strategyByName(name string) groupStrategy {
	switch name {
	case store.RouteGroupStrategyOrdered:
		return orderedStrategy
	case store.RouteGroupStrategyCheapest:
		return cheapestStrategy
	case store.RouteGroupStrategyFastest:
		return fastestStrategy
	case store.RouteGroupStrategySmart:
		return smartStrategy
	default:
		return weightedStrategy
	}
}

type seatIdentity struct {
	member    uuid.UUID
	siteModel uuid.UUID
}

func identityOf(item Candidate) seatIdentity {
	if item.Group == nil {
		return seatIdentity{siteModel: item.Model.SiteModelID}
	}
	return seatIdentity{member: item.Group.MemberID, siteModel: item.Model.SiteModelID}
}

func applyStrategy(strategy groupStrategy, seats []Candidate, options strategyOptions, group store.RouteGroup, logger *slog.Logger) (result []Candidate) {
	warn := func(message string, args ...any) {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn(message, append([]any{"scope", "router", "route_group", group.ID.String(), "strategy", group.Strategy}, args...)...)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			warn("route group strategy panicked; using configured order", "panic", recovered)
			result = seats
		}
	}()
	result = strategy(append([]Candidate(nil), seats...), options)
	if !permutationOf(seats, result) {
		warn("route group strategy changed the candidate set; using configured order")
		return seats
	}
	return result
}

func permutationOf(input []Candidate, output []Candidate) bool {
	if len(input) != len(output) {
		return false
	}
	remaining := map[seatIdentity]int{}
	for _, item := range input {
		remaining[identityOf(item)]++
	}
	for _, item := range output {
		key := identityOf(item)
		if item.Group == nil || remaining[key] == 0 {
			return false
		}
		remaining[key]--
	}
	return true
}

func orderedStrategy(seats []Candidate, _ strategyOptions) []Candidate {
	return seats
}

func memberWeights(seats []Candidate) ([]uuid.UUID, map[uuid.UUID]float64) {
	return memberWeightsBy(seats, spreadWeight)
}

func memberWeightsBy(seats []Candidate, weight func(Candidate) float64) ([]uuid.UUID, map[uuid.UUID]float64) {
	order := []uuid.UUID{}
	best := map[uuid.UUID]float64{}
	configured := map[uuid.UUID]int{}
	for _, seat := range seats {
		id := seat.Group.MemberID
		if _, ok := best[id]; !ok {
			order = append(order, id)
		}
		best[id] = math.Max(best[id], weight(seat))
		configured[id] = seat.Group.Weight
	}
	for id := range best {
		best[id] *= float64(configured[id])
	}
	return order, best
}

func orderMembers(order []uuid.UUID, weights map[uuid.UUID]float64, options strategyOptions) {
	if options.deterministic {
		sort.SliceStable(order, func(i, j int) bool { return weights[order[i]] > weights[order[j]] })
		return
	}
	keys := map[uuid.UUID]float64{}
	for _, id := range order {
		keys[id] = -math.Log(SeededUniform(options.seed, id, options.random)) / weights[id]
	}
	sort.SliceStable(order, func(i, j int) bool { return keys[order[i]] < keys[order[j]] })
}

func weightedStrategy(seats []Candidate, options strategyOptions) []Candidate {
	order, weights := memberWeights(seats)
	orderMembers(order, weights, options)
	result := make([]Candidate, 0, len(seats))
	for _, id := range order {
		for _, seat := range seats {
			if seat.Group.MemberID == id {
				result = append(result, seat)
			}
		}
	}
	return result
}

type priceClass struct {
	perRequest bool
	currency   string
}

func classOfPrice(item Candidate) priceClass {
	currency := ""
	if item.Pricing.Currency != nil {
		currency = strings.ToUpper(strings.TrimSpace(*item.Pricing.Currency))
	}
	if currency == "" {
		currency = "USD"
	}
	return priceClass{perRequest: item.Pricing.PerRequestValue != nil, currency: currency}
}

func cheapestStrategy(seats []Candidate, _ strategyOptions) []Candidate {
	currencies := map[string]int{}
	for _, seat := range seats {
		if _, priced := candidatePriceValue(seat); !priced {
			continue
		}
		currency := classOfPrice(seat).currency
		if _, ok := currencies[currency]; !ok {
			currencies[currency] = len(currencies)
		}
	}
	sort.SliceStable(seats, func(i, j int) bool {
		left, leftPriced := candidatePriceValue(seats[i])
		right, rightPriced := candidatePriceValue(seats[j])
		if leftPriced != rightPriced {
			return leftPriced
		}
		if !leftPriced {
			return false
		}
		a, b := classOfPrice(seats[i]), classOfPrice(seats[j])
		if a.perRequest != b.perRequest {
			return b.perRequest
		}
		if a.currency != b.currency {
			return currencies[a.currency] < currencies[b.currency]
		}
		return left < right
	})
	return seats
}

func dedupeSeats(seats []Candidate, data store.RouteGroupCandidates) []Candidate {
	whole := map[uuid.UUID]bool{}
	taken := map[store.RouteSeatKey]bool{}
	result := make([]Candidate, 0, len(seats))
	for _, seat := range seats {
		siteModelID := seat.Model.SiteModelID
		if whole[siteModelID] {
			continue
		}
		if pinned := seat.Group.PinnedCredentialID; pinned != nil {
			key := store.RouteSeatKey{SiteModelID: siteModelID, CredentialID: *pinned}
			if !taken[key] {
				taken[key] = true
				result = append(result, seat)
			}
			continue
		}
		whole[siteModelID] = true
		var covered, remaining []uuid.UUID
		for _, id := range data.Keys[siteModelID] {
			if taken[store.RouteSeatKey{SiteModelID: siteModelID, CredentialID: id}] {
				covered = append(covered, id)
			} else {
				remaining = append(remaining, id)
			}
		}
		if len(covered) > 0 {
			if len(remaining) == 0 {
				continue
			}
			row, ok := data.Pins[store.RouteSeatKey{SiteModelID: siteModelID, CredentialID: remaining[0]}]
			if !ok {
				continue
			}
			replacement := newCandidate(row, indexCooldowns(data.Cooldowns), len(remaining), len(remaining))
			replacement.Score = seat.Score
			replacement.ScoreBreakdown = seat.ScoreBreakdown
			group := *seat.Group
			group.ExcludedCredentialIDs = covered
			replacement.Group = &group
			seat = replacement
		}
		result = append(result, seat)
	}
	return result
}

func leadingSeats(partition []Candidate, strategy string) []int {
	first := partition[0]
	leaders := []int{}
	for index, seat := range partition {
		if seat.Group.MemberID != first.Group.MemberID || seat.Site.RoutingPriority != first.Site.RoutingPriority {
			continue
		}
		if strategy == store.RouteGroupStrategyCheapest {
			price, priced := candidatePriceValue(seat)
			firstPrice, firstPriced := candidatePriceValue(first)
			if priced != firstPriced || price != firstPrice || classOfPrice(seat) != classOfPrice(first) {
				continue
			}
		}
		leaders = append(leaders, index)
	}
	return leaders
}

func partitionEnd(seats []Candidate, start int) int {
	end := start + 1
	for end < len(seats) && seats[end].Cooling == seats[start].Cooling && seats[end].Group.Tier == seats[start].Group.Tier {
		end++
	}
	return end
}

func distributeShare(partition []Candidate, indexes []int, share float64, weight func(Candidate) float64) {
	total := 0.0
	for _, index := range indexes {
		total += weight(partition[index])
	}
	for _, index := range indexes {
		partition[index].Group.ExpectedShare = share * weight(partition[index]) / total
	}
}

func assignExpectedShares(seats []Candidate, strategy string) {
	for index := range seats {
		group := *seats[index].Group
		group.ExpectedShare = 0
		seats[index].Group = &group
	}
	weight := shareWeight(strategy)
	for start := 0; start < len(seats); {
		end := partitionEnd(seats, start)
		partition := seats[start:end]
		start = end
		if strategy == store.RouteGroupStrategyOrdered || strategy == store.RouteGroupStrategyCheapest {
			distributeShare(partition, leadingSeats(partition, strategy), 1, weight)
			continue
		}
		lead := contenders(partition, strategy)
		leadSeats := make([]Candidate, len(lead))
		for position, index := range lead {
			leadSeats[position] = partition[index]
		}
		order, weights := memberWeightsBy(leadSeats, weight)
		total := 0.0
		for _, id := range order {
			total += weights[id]
		}
		for _, id := range order {
			top := 0.0
			for _, seat := range leadSeats {
				if seat.Group.MemberID == id {
					top = math.Max(top, seat.Site.RoutingPriority)
				}
			}
			indexes := []int{}
			for _, index := range lead {
				if partition[index].Group.MemberID == id && partition[index].Site.RoutingPriority == top {
					indexes = append(indexes, index)
				}
			}
			distributeShare(partition, indexes, weights[id]/total, weight)
		}
	}
}

func groupPick(seats []Candidate, strategy string, query CandidateQuery) RoutePick {
	partition := seats[:partitionEnd(seats, 0)]
	if strategy == store.RouteGroupStrategyFastest {
		band := []Candidate{}
		for _, index := range contenders(partition, strategy) {
			band = append(band, partition[index])
		}
		partition = band
	}
	size := len(leadingSeats(partition, strategy))
	if strategy != store.RouteGroupStrategyOrdered && strategy != store.RouteGroupStrategyCheapest {
		if order, _ := memberWeights(partition); len(order) > 1 {
			size = len(order)
		}
	}
	pick := RoutePick{Mode: RoutePickPriority, TierSize: 1}
	if size > 1 && query.Spread {
		pick = RoutePick{Mode: RoutePickRandom, TierSize: size}
		if query.SpreadSeed != "" {
			pick.Mode = RoutePickSticky
		}
	}
	return pick
}

func pickRuleTarget(ordered []Candidate, prefix []Candidate, target ruleTarget, strategy string, query CandidateQuery, preview bool) RoutePick {
	if target.model == uuid.Nil {
		leaders := ruleLeaders(prefix, strategy)
		if preview {
			assignRuleShares(ordered, leaders, strategy)
		}
		return RoutePick{Mode: RoutePickRule, TierSize: len(leaders)}
	}
	lead := prefix[:partitionEnd(prefix, 0)]
	if preview {
		clearShares(ordered)
		assignExpectedShares(lead, strategy)
	}
	return RoutePick{Mode: RoutePickRule, TierSize: groupPick(lead, strategy, query).TierSize}
}

func reserveFallbackModels(seats []Candidate) []Candidate {
	warm := 0
	for warm < len(seats) && !seats[warm].Cooling {
		warm++
	}
	runs := [][]Candidate{}
	seen := map[uuid.UUID]bool{}
	tiers := map[int]uuid.UUID{}
	for _, seat := range seats[:warm] {
		model := seat.Group.CanonicalModel.ID
		if owner, ok := tiers[seat.Group.Tier]; ok && owner != model {
			return seats
		}
		tiers[seat.Group.Tier] = model
	}
	for start := 0; start < warm; {
		model := seats[start].Group.CanonicalModel.ID
		if seen[model] {
			return seats
		}
		seen[model] = true
		end := start + 1
		for end < warm && seats[end].Group.CanonicalModel.ID == model {
			end++
		}
		runs = append(runs, seats[start:end])
		start = end
	}
	if len(runs) < 2 || warm <= groupAttemptCap {
		return seats
	}
	result := make([]Candidate, 0, len(seats))
	surplus := []Candidate{}
	left := groupAttemptCap
	for index, run := range runs {
		reserved := min(groupReservedModels, len(runs)-index-1)
		quota := min(len(run), max(min(left, 1), left-reserved))
		left -= quota
		result = append(result, run[:quota]...)
		surplus = append(surplus, run[quota:]...)
	}
	return append(append(result, surplus...), seats[warm:]...)
}

func capSeatsPerMember(seats []Candidate) []Candidate {
	counts := map[uuid.UUID]int{}
	result := make([]Candidate, 0, len(seats))
	surplus := []Candidate{}
	for index, seat := range seats {
		if index > 0 && seat.Cooling && !seats[index-1].Cooling {
			result = append(result, surplus...)
			surplus = surplus[:0]
		}
		if counts[seat.Group.MemberID] >= groupAttemptPerMember {
			surplus = append(surplus, seat)
			continue
		}
		counts[seat.Group.MemberID]++
		result = append(result, seat)
	}
	return append(result, surplus...)
}
