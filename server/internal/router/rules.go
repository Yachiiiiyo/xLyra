package router

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

const (
	RuleProtocolChat      = "chat"
	RuleProtocolResponses = "responses"
	RuleProtocolMessages  = "messages"
	RuleProtocolGemini    = "gemini"
)

var ruleProtocols = []string{RuleProtocolChat, RuleProtocolResponses, RuleProtocolMessages, RuleProtocolGemini}

var ruleReasoningEfforts = []string{"auto", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

type RuleConditions struct {
	Protocols        []string `json:"protocols,omitempty"`
	MinInputTokens   *int     `json:"min_input_tokens,omitempty"`
	MaxInputTokens   *int     `json:"max_input_tokens,omitempty"`
	HasImage         *bool    `json:"has_image,omitempty"`
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	TimeStart        string   `json:"time_start,omitempty"`
	TimeEnd          string   `json:"time_end,omitempty"`
}

type RuleFeatures struct {
	Protocol        string
	InputTokens     *int
	HasImage        bool
	ReasoningEffort string
	Now             time.Time
	Location        *time.Location
}

type RuleHit struct {
	ID       uuid.UUID `json:"id"`
	Position int       `json:"position"`
	MemberID uuid.UUID `json:"member_id"`
	scope    string
}

func ParseRuleConditions(raw []byte) (RuleConditions, error) {
	var conditions RuleConditions
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&conditions); err != nil {
		return RuleConditions{}, fmt.Errorf("conditions are invalid: %w", err)
	}
	var err error
	if conditions.Protocols, err = normalizeRuleValues(conditions.Protocols, ruleProtocols); err != nil {
		return RuleConditions{}, fmt.Errorf("unknown protocol %w", err)
	}
	if conditions.ReasoningEfforts, err = normalizeRuleValues(conditions.ReasoningEfforts, ruleReasoningEfforts); err != nil {
		return RuleConditions{}, fmt.Errorf("unknown reasoning effort %w", err)
	}
	minimum, maximum := conditions.MinInputTokens, conditions.MaxInputTokens
	if (minimum != nil && *minimum < 0) || (maximum != nil && *maximum < 0) {
		return RuleConditions{}, errors.New("input token limits must not be negative")
	}
	if minimum != nil && maximum != nil && *minimum > *maximum {
		return RuleConditions{}, errors.New("min_input_tokens must not exceed max_input_tokens")
	}
	if conditions.TimeStart != "" || conditions.TimeEnd != "" {
		start, startOK := ruleMinute(conditions.TimeStart)
		end, endOK := ruleMinute(conditions.TimeEnd)
		if !startOK || !endOK || start == end {
			return RuleConditions{}, errors.New("time_start and time_end must be different HH:MM times")
		}
	}
	if len(conditions.Protocols) == 0 && minimum == nil && maximum == nil && conditions.HasImage == nil && len(conditions.ReasoningEfforts) == 0 && conditions.TimeStart == "" {
		return RuleConditions{}, errors.New("at least one condition is required")
	}
	return conditions, nil
}

func normalizeRuleValues(values []string, known []string) ([]string, error) {
	var result []string
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if !slices.Contains(known, normalized) {
			return nil, fmt.Errorf("%q", value)
		}
		if !slices.Contains(result, normalized) {
			result = append(result, normalized)
		}
	}
	return result, nil
}

func ruleMinute(value string) (int, bool) {
	parsed, err := time.Parse("15:04", value)
	if err != nil || len(value) != len("15:04") {
		return 0, false
	}
	return parsed.Hour()*60 + parsed.Minute(), true
}

func (c RuleConditions) matches(features RuleFeatures) bool {
	if len(c.Protocols) > 0 && !slices.Contains(c.Protocols, features.Protocol) {
		return false
	}
	if c.MinInputTokens != nil && (features.InputTokens == nil || *features.InputTokens < *c.MinInputTokens) {
		return false
	}
	if c.MaxInputTokens != nil && (features.InputTokens == nil || *features.InputTokens > *c.MaxInputTokens) {
		return false
	}
	if c.HasImage != nil && *c.HasImage != features.HasImage {
		return false
	}
	if len(c.ReasoningEfforts) > 0 && !slices.Contains(c.ReasoningEfforts, features.ReasoningEffort) {
		return false
	}
	if c.TimeStart == "" {
		return true
	}
	now := features.Now
	if features.Location != nil {
		now = now.In(features.Location)
	}
	minute := now.Hour()*60 + now.Minute()
	start, _ := ruleMinute(c.TimeStart)
	end, _ := ruleMinute(c.TimeEnd)
	if start < end {
		return minute >= start && minute < end
	}
	return minute >= start || minute < end
}

func matchRouteRule(rules []store.RouteGroupRule, features *RuleFeatures) *RuleHit {
	if features == nil {
		return nil
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		conditions, err := ParseRuleConditions(rule.Conditions)
		if err != nil || !conditions.matches(*features) {
			continue
		}
		return &RuleHit{ID: rule.ID, Position: rule.Position, MemberID: rule.MemberID, scope: rule.Scope}
	}
	return nil
}

type ruleTarget struct {
	member uuid.UUID
	model  uuid.UUID
}

func ruleTargetOf(hit RuleHit, members []store.RouteGroupMember) ruleTarget {
	if hit.scope == store.RouteGroupRuleScopeModel {
		for _, member := range members {
			if member.ID == hit.MemberID && member.CanonicalModelID.Valid {
				return ruleTarget{model: member.CanonicalModelID.UUID}
			}
		}
	}
	return ruleTarget{member: hit.MemberID}
}

func (t ruleTarget) covers(seat Candidate) bool {
	if t.model != uuid.Nil {
		return seat.Group.CanonicalModel.ID == t.model
	}
	return seat.Group.MemberID == t.member
}

func leadWithTarget(seats []Candidate, target ruleTarget) ([]Candidate, bool) {
	lead := make([]Candidate, 0, len(seats))
	rest := make([]Candidate, 0, len(seats))
	for _, seat := range seats {
		if target.covers(seat) && !seat.Cooling {
			lead = append(lead, seat)
		} else {
			rest = append(rest, seat)
		}
	}
	return append(lead, rest...), len(lead) > 0
}

func targetPrefix(seats []Candidate, target ruleTarget) []Candidate {
	end := 0
	for end < len(seats) && target.covers(seats[end]) && !seats[end].Cooling {
		end++
	}
	return seats[:end]
}

func ruleLeaders(prefix []Candidate, strategy string) []int {
	if len(prefix) == 0 {
		return nil
	}
	band := []Candidate{}
	indexes := contenders(prefix, strategy)
	for _, index := range indexes {
		band = append(band, prefix[index])
	}
	result := []int{}
	for _, index := range leadingSeats(band, strategy) {
		result = append(result, indexes[index])
	}
	return result
}

func clearShares(seats []Candidate) {
	for index := range seats {
		group := *seats[index].Group
		group.ExpectedShare = 0
		seats[index].Group = &group
	}
}

func assignRuleShares(seats []Candidate, leaders []int, strategy string) {
	clearShares(seats)
	distributeShare(seats, leaders, 1, shareWeight(strategy))
}

type RuleSample struct {
	Protocol        string
	InputTokens     *int
	HasImage        bool
	ReasoningEffort string
	Time            string
}

func SampleRuleFeatures(sample RuleSample, location *time.Location) (RuleFeatures, error) {
	if location == nil {
		location = time.Local
	}
	features := RuleFeatures{
		Protocol:        strings.ToLower(strings.TrimSpace(sample.Protocol)),
		InputTokens:     sample.InputTokens,
		HasImage:        sample.HasImage,
		ReasoningEffort: strings.ToLower(strings.TrimSpace(sample.ReasoningEffort)),
		Now:             time.Now().In(location),
		Location:        location,
	}
	if features.Protocol != "" && !slices.Contains(ruleProtocols, features.Protocol) {
		return RuleFeatures{}, fmt.Errorf("unknown protocol %q", sample.Protocol)
	}
	if features.InputTokens != nil && *features.InputTokens < 0 {
		return RuleFeatures{}, errors.New("input_tokens must not be negative")
	}
	if value := strings.TrimSpace(sample.Time); value != "" {
		minute, ok := ruleMinute(value)
		if !ok {
			return RuleFeatures{}, errors.New("time must be HH:MM")
		}
		year, month, day := features.Now.Date()
		features.Now = time.Date(year, month, day, minute/60, minute%60, 0, 0, location)
	}
	return features, nil
}
