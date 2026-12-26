package router

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

const (
	AffinityReasonResponse    = "response"
	AffinityReasonOff         = "off"
	AffinityReasonNoRecord    = "no_record"
	AffinityReasonUnavailable = "unavailable"
	AffinityReasonCooling     = "cooling"
	AffinityReasonToolCall    = "tool_call"
	AffinityReasonSession     = "session"
	AffinityReasonCacheWarm   = "cache_warm"
	AffinityReasonNewTurn     = "new_turn"
	AffinityReasonRule        = "rule"

	affinityWarmTokens = 1024
	affinityWarmWindow = 5 * time.Minute
)

type AffinityRecord struct {
	SiteModelID  uuid.UUID
	CredentialID uuid.UUID
	CachedTokens int
	UpdatedAt    time.Time
}

type AffinityInput struct {
	Response *AffinityRecord
	Session  *AffinityRecord
	ToolTurn bool
	Now      time.Time
}

type AffinityResult struct {
	Applied      bool
	Reason       string
	Forced       bool
	SiteModelID  uuid.UUID
	CredentialID uuid.UUID
}

func decideAffinity(mode string, input AffinityInput, seats []Candidate) (AffinityResult, int) {
	if record := input.Response; record != nil {
		if index := affinitySeat(seats, *record); index >= 0 && !seats[index].Cooling {
			return appliedAffinity(AffinityReasonResponse, true, *record), index
		}
	}
	if mode == store.RouteGroupAffinityOff {
		return AffinityResult{Reason: AffinityReasonOff}, -1
	}
	record := input.Session
	if record == nil {
		return AffinityResult{Reason: AffinityReasonNoRecord}, -1
	}
	index := affinitySeat(seats, *record)
	switch {
	case index < 0:
		return AffinityResult{Reason: AffinityReasonUnavailable}, -1
	case seats[index].Cooling:
		return AffinityResult{Reason: AffinityReasonCooling}, -1
	case input.ToolTurn:
		return appliedAffinity(AffinityReasonToolCall, true, *record), index
	case mode == store.RouteGroupAffinitySession:
		return appliedAffinity(AffinityReasonSession, false, *record), index
	case record.CachedTokens >= affinityWarmTokens && input.Now.Sub(record.UpdatedAt) <= affinityWarmWindow:
		return appliedAffinity(AffinityReasonCacheWarm, false, *record), index
	}
	return AffinityResult{Reason: AffinityReasonNewTurn}, -1
}

func appliedAffinity(reason string, forced bool, record AffinityRecord) AffinityResult {
	return AffinityResult{Applied: true, Reason: reason, Forced: forced, SiteModelID: record.SiteModelID, CredentialID: record.CredentialID}
}

func affinitySeat(seats []Candidate, record AffinityRecord) int {
	found := -1
	for index, seat := range seats {
		if seat.Model.SiteModelID != record.SiteModelID || (record.CredentialID != uuid.Nil && !seat.AllowsCredential(record.CredentialID)) {
			continue
		}
		if !seat.Cooling {
			return index
		}
		if found < 0 {
			found = index
		}
	}
	return found
}

func applyAffinity(result *planResult, mode string, input *AffinityInput, seats []Candidate, ruleMember uuid.UUID) {
	if input == nil {
		return
	}
	decision, index := decideAffinity(mode, *input, seats)
	if decision.Applied && !decision.Forced && ruleMember != uuid.Nil && seats[index].Group.MemberID != ruleMember {
		decision = AffinityResult{Reason: AffinityReasonRule}
	}
	result.Affinity = &decision
	if !decision.Applied {
		return
	}
	lead := seats[index]
	identity := identityOf(lead)
	rest := slices.DeleteFunc(slices.Clone(result.Items), func(item Candidate) bool { return identityOf(item) == identity })
	result.Items = append([]Candidate{lead}, rest...)
	for position := range result.Items {
		result.Items[position].Rank = position + 1
	}
	result.Pick.Mode = RoutePickAffinity
}
