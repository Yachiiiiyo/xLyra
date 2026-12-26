package router

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

const (
	factorFull    = 1.0
	factorHalf    = 0.5
	factorQuarter = 0.25
	factorBoost   = 1.5

	quotaLowRemaining   = 0.1
	quotaSpareRemaining = 0.5
	quotaSpareWindow    = 24 * time.Hour
)

type SeatFactors struct {
	Health        float64 `json:"health"`
	Speed         float64 `json:"speed"`
	Price         float64 `json:"price"`
	Quota         float64 `json:"quota"`
	FirstOutputMS *int64  `json:"first_output_ms"`
}

func (f SeatFactors) product() float64 {
	return f.Health * f.Speed * f.Price * f.Quota
}

func speedFactors(seats []Candidate, firstOutput map[uuid.UUID]time.Duration) []SeatFactors {
	fastest := time.Duration(0)
	for _, seat := range seats {
		if value, ok := firstOutput[seat.Model.SiteModelID]; ok && (fastest == 0 || value < fastest) {
			fastest = value
		}
	}
	result := make([]SeatFactors, len(seats))
	for index, seat := range seats {
		result[index] = SeatFactors{Health: spreadWeight(seat), Speed: factorFull, Price: factorFull, Quota: factorFull}
		value, ok := firstOutput[seat.Model.SiteModelID]
		if !ok {
			continue
		}
		milliseconds := value.Milliseconds()
		result[index].FirstOutputMS = &milliseconds
		switch {
		case float64(value) > 3*float64(fastest):
			result[index].Speed = factorQuarter
		case float64(value) > 1.5*float64(fastest):
			result[index].Speed = factorHalf
		}
	}
	return result
}

func applyPriceFactors(seats []Candidate, factors []SeatFactors) {
	lowest := map[priceClass]float64{}
	for _, seat := range seats {
		value, priced := candidatePriceValue(seat)
		if !priced {
			continue
		}
		class := classOfPrice(seat)
		if current, ok := lowest[class]; !ok || value < current {
			lowest[class] = value
		}
	}
	for index, seat := range seats {
		value, priced := candidatePriceValue(seat)
		if !priced {
			continue
		}
		low := lowest[classOfPrice(seat)]
		switch {
		case value <= low:
		case value > 3*low:
			factors[index].Price = factorQuarter
		case value > 1.5*low:
			factors[index].Price = factorHalf
		}
	}
}

func quotaFactor(seat Candidate, keys []store.RouteKeyUsage, now time.Time) float64 {
	best := 0.0
	for _, key := range keys {
		if !seat.AllowsCredential(key.CredentialID) {
			continue
		}
		best = math.Max(best, keyQuotaFactor(sitepkg.QuotaWindowsFromUsage(key.Usage), now))
	}
	if best == 0 {
		return factorFull
	}
	return best
}

func keyQuotaFactor(windows []sitepkg.QuotaWindow, now time.Time) float64 {
	factor := factorFull
	for _, window := range windows {
		if !window.ResetAt.IsZero() && !window.ResetAt.After(now) {
			continue
		}
		if window.Remaining < quotaLowRemaining {
			return factorQuarter
		}
		if window.Length >= quotaSpareWindow && window.Remaining >= quotaSpareRemaining && !window.ResetAt.IsZero() && window.ResetAt.Sub(now) <= quotaSpareWindow {
			factor = factorBoost
		}
	}
	return factor
}

func annotateSeats(seats []Candidate, factors []SeatFactors, weight func(SeatFactors) float64) {
	best := map[uuid.UUID]float64{}
	for index, seat := range seats {
		best[seat.Group.MemberID] = math.Max(best[seat.Group.MemberID], weight(factors[index]))
	}
	for index := range seats {
		group := *seats[index].Group
		group.Factors = &factors[index]
		group.EffectiveWeight = float64(group.Weight) * best[group.MemberID]
		seats[index].Group = &group
	}
}

func fastestStrategy(seats []Candidate, options strategyOptions) []Candidate {
	factors := speedFactors(seats, options.firstOutput)
	result := make([]Candidate, 0, len(seats))
	for _, speed := range []float64{factorFull, factorHalf, factorQuarter} {
		band := []Candidate{}
		bandFactors := []SeatFactors{}
		for index, seat := range seats {
			if factors[index].Speed == speed {
				band = append(band, seat)
				bandFactors = append(bandFactors, factors[index])
			}
		}
		if len(band) == 0 {
			continue
		}
		annotateSeats(band, bandFactors, func(f SeatFactors) float64 { return f.Health })
		result = append(result, weightedStrategy(band, options)...)
	}
	return result
}

func smartStrategy(seats []Candidate, options strategyOptions) []Candidate {
	factors := speedFactors(seats, options.firstOutput)
	applyPriceFactors(seats, factors)
	for index, seat := range seats {
		factors[index].Quota = quotaFactor(seat, options.keyUsage[seat.Model.SiteModelID], options.now)
	}
	annotateSeats(seats, factors, SeatFactors.product)

	order, weights := memberWeightsBy(seats, seatWeight)
	orderMembers(order, weights, options)
	result := make([]Candidate, 0, len(seats))
	for _, id := range order {
		member := slices.DeleteFunc(slices.Clone(seats), func(seat Candidate) bool { return seat.Group.MemberID != id })
		keys := make(map[seatIdentity]float64, len(member))
		for _, seat := range member {
			if options.deterministic {
				keys[identityOf(seat)] = -seatWeight(seat)
			} else {
				keys[identityOf(seat)] = -math.Log(spreadUniform(options.seed, seat, options.random)) / seatWeight(seat)
			}
		}
		sort.SliceStable(member, func(i, j int) bool {
			if member[i].Site.RoutingPriority != member[j].Site.RoutingPriority {
				return member[i].Site.RoutingPriority > member[j].Site.RoutingPriority
			}
			return keys[identityOf(member[i])] < keys[identityOf(member[j])]
		})
		result = append(result, member...)
	}
	return result
}

func seatWeight(seat Candidate) float64 {
	if seat.Group != nil && seat.Group.Factors != nil {
		return seat.Group.Factors.product()
	}
	return spreadWeight(seat)
}

func shareWeight(strategy string) func(Candidate) float64 {
	if strategy == store.RouteGroupStrategySmart {
		return seatWeight
	}
	return spreadWeight
}

func contenders(partition []Candidate, strategy string) []int {
	result := []int{}
	for index, seat := range partition {
		lead := partition[0].Group.Factors
		if strategy == store.RouteGroupStrategyFastest && lead != nil && seat.Group.Factors != nil && seat.Group.Factors.Speed != lead.Speed {
			continue
		}
		result = append(result, index)
	}
	return result
}
