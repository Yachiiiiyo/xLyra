package router

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func testRule(n, member int, conditions string) store.RouteGroupRule {
	return store.RouteGroupRule{ID: testID(7, n), MemberID: testID(5, member), Position: n, Enabled: true, Conditions: store.JSON(conditions)}
}

func TestParseRuleConditions(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		``, `{}`, `null`, `{"protocols":[]}`, `{"protocols":["images"]}`, `{"reasoning_efforts":["huge"]}`,
		`{"min_input_tokens":-1}`, `{"max_input_tokens":-1}`, `{"min_input_tokens":2,"max_input_tokens":1}`,
		`{"time_start":"10:00"}`, `{"time_end":"10:00"}`, `{"time_start":"10:00","time_end":"10:00"}`,
		`{"time_start":"9:00","time_end":"10:00"}`, `{"time_start":"24:00","time_end":"10:00"}`,
		`{"has_image":true,"weekday":1}`,
	} {
		if _, err := ParseRuleConditions([]byte(raw)); err == nil {
			t.Errorf("%q must be rejected", raw)
		}
	}
	parsed, err := ParseRuleConditions([]byte(`{"protocols":["Chat","chat"],"has_image":false,"min_input_tokens":0}`))
	if err != nil || !slices.Equal(parsed.Protocols, []string{"chat"}) || parsed.HasImage == nil || *parsed.HasImage {
		t.Fatalf("parsed = %#v, %v", parsed, err)
	}
}

func TestRuleConditionMatching(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("test", 8*60*60)
	at := func(hour, minute int) RuleFeatures {
		return RuleFeatures{Now: time.Date(2026, 1, 1, hour, minute, 0, 0, zone).UTC(), Location: zone}
	}
	tokens := func(n int) RuleFeatures { return RuleFeatures{InputTokens: &n} }
	for _, tc := range []struct {
		conditions string
		features   RuleFeatures
		want       bool
	}{
		{`{"protocols":["messages","gemini"]}`, RuleFeatures{Protocol: "gemini"}, true},
		{`{"protocols":["messages"]}`, RuleFeatures{Protocol: "chat"}, false},
		{`{"min_input_tokens":10}`, tokens(10), true},
		{`{"min_input_tokens":10}`, tokens(9), false},
		{`{"max_input_tokens":10}`, tokens(10), true},
		{`{"max_input_tokens":10}`, tokens(11), false},
		{`{"max_input_tokens":10}`, RuleFeatures{}, false},
		{`{"has_image":true}`, RuleFeatures{HasImage: true}, true},
		{`{"has_image":true}`, RuleFeatures{}, false},
		{`{"has_image":false}`, RuleFeatures{}, true},
		{`{"reasoning_efforts":["high"]}`, RuleFeatures{ReasoningEffort: "high"}, true},
		{`{"reasoning_efforts":["high"]}`, RuleFeatures{}, false},
		{`{"time_start":"09:00","time_end":"18:00"}`, at(9, 0), true},
		{`{"time_start":"09:00","time_end":"18:00"}`, at(17, 59), true},
		{`{"time_start":"09:00","time_end":"18:00"}`, at(18, 0), false},
		{`{"time_start":"22:00","time_end":"06:00"}`, at(23, 0), true},
		{`{"time_start":"22:00","time_end":"06:00"}`, at(0, 0), true},
		{`{"time_start":"22:00","time_end":"06:00"}`, at(6, 0), false},
		{`{"time_start":"22:00","time_end":"06:00"}`, at(12, 0), false},
		{`{"protocols":["chat"],"has_image":true}`, RuleFeatures{Protocol: "chat"}, false},
	} {
		conditions, err := ParseRuleConditions([]byte(tc.conditions))
		if err != nil {
			t.Fatalf("%s: %v", tc.conditions, err)
		}
		if got := conditions.matches(tc.features); got != tc.want {
			t.Errorf("%s with %+v = %v", tc.conditions, tc.features, got)
		}
	}
}

func ruleTestData(rules ...store.RouteGroupRule) store.RouteGroupCandidates {
	data := testGroupData("ordered", testMember{sites: sites("a")}, testMember{sites: sites("b")}, testMember{tier: 2, sites: sites("c")})
	data.Rules = rules
	return data
}

func TestGroupPlanRules(t *testing.T) {
	t.Parallel()
	chat := &RuleFeatures{Protocol: "chat"}
	match := `{"protocols":["chat"]}`
	disabled := testRule(0, 2, match)
	disabled.Enabled = false
	for _, tc := range []struct {
		name     string
		features *RuleFeatures
		rules    []store.RouteGroupRule
		want     []string
		rule     uuid.UUID
	}{
		{"no features", nil, []store.RouteGroupRule{testRule(0, 2, match)}, []string{"a", "b", "c"}, uuid.Nil},
		{"leads across tiers", chat, []store.RouteGroupRule{testRule(0, 2, match)}, []string{"c", "a", "b"}, testID(7, 0)},
		{"first match wins", chat, []store.RouteGroupRule{testRule(0, 1, match), testRule(1, 2, match)}, []string{"b", "a", "c"}, testID(7, 0)},
		{"disabled is skipped", chat, []store.RouteGroupRule{disabled, testRule(1, 1, match)}, []string{"b", "a", "c"}, testID(7, 1)},
		{"unparsable is skipped", chat, []store.RouteGroupRule{testRule(0, 2, `{"unknown":1}`), testRule(1, 1, match)}, []string{"b", "a", "c"}, testID(7, 1)},
		{"missing member stops matching", chat, []store.RouteGroupRule{testRule(0, 9, match), testRule(1, 1, match)}, []string{"a", "b", "c"}, uuid.Nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := planGroupCandidates(groupPlanInput{Data: ruleTestData(tc.rules...), Features: tc.features, Preview: true})
			if got := seatNames(result.Items); !slices.Equal(got, tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
			if tc.rule == uuid.Nil {
				if result.Rule != nil || result.Pick.Mode == RoutePickRule {
					t.Fatalf("rule = %#v, pick = %#v", result.Rule, result.Pick)
				}
				return
			}
			if result.Rule == nil || result.Rule.ID != tc.rule || result.Pick.Mode != RoutePickRule || result.Pick.TierSize != 1 {
				t.Fatalf("rule = %#v, pick = %#v", result.Rule, result.Pick)
			}
			for index, item := range result.Items {
				want := 0.0
				if index == 0 {
					want = 1
				}
				if item.Group.ExpectedShare != want {
					t.Fatalf("share %d = %v", index, item.Group.ExpectedShare)
				}
			}
		})
	}
}

func TestGroupPlanRuleIgnoresCoolingSeats(t *testing.T) {
	t.Parallel()
	cooling := []testSeatSite{{name: "c", cooling: true}}
	for _, tc := range []struct {
		data store.RouteGroupCandidates
		want []string
	}{
		{testGroupData("ordered", testMember{sites: sites("a")}, testMember{sites: cooling}), []string{"a", "c"}},
		{testGroupData("ordered", testMember{sites: []testSeatSite{{name: "a", cooling: true}}}, testMember{sites: cooling}), []string{"a", "c"}},
	} {
		tc.data.Rules = []store.RouteGroupRule{testRule(0, 1, `{"has_image":false}`)}
		result := planGroupCandidates(groupPlanInput{Data: tc.data, Features: &RuleFeatures{}})
		if got := seatNames(result.Items); !slices.Equal(got, tc.want) || result.Rule != nil {
			t.Fatalf("order = %v, rule = %#v", got, result.Rule)
		}
	}
}

func TestGroupPlanRuleKeepsMemberCap(t *testing.T) {
	t.Parallel()
	data := testGroupData("ordered", testMember{sites: sites("a")}, testMember{sites: sites("b1", "b2", "b3", "b4", "b5")})
	data.Rules = []store.RouteGroupRule{testRule(0, 1, `{"has_image":false}`)}
	result := planGroupCandidates(groupPlanInput{Data: data, Features: &RuleFeatures{}, Preview: true})
	names := seatNames(result.Items)
	if len(names) != 6 || names[3] != "a" || result.Rule == nil {
		t.Fatalf("order = %v", names)
	}
	total := 0.0
	for _, item := range result.Items {
		if item.Group.ExpectedShare > 0 && item.Group.MemberID != testID(5, 1) {
			t.Fatalf("share outside the rule member: %v", names)
		}
		total += item.Group.ExpectedShare
	}
	if total < 0.999 || total > 1.001 {
		t.Fatalf("total share = %v", total)
	}
}

func TestGroupPlanRuleAndAffinity(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	record := func(site int) *AffinityRecord {
		return &AffinityRecord{SiteModelID: testID(4, site), UpdatedAt: now, CachedTokens: 2048}
	}
	for _, tc := range []struct {
		name     string
		response *AffinityRecord
		session  *AffinityRecord
		tool     bool
		first    string
		reason   string
		pick     string
	}{
		{name: "response beats rule", response: record(1), first: "a", reason: AffinityReasonResponse, pick: RoutePickAffinity},
		{name: "tool turn beats rule", session: record(1), tool: true, first: "a", reason: AffinityReasonToolCall, pick: RoutePickAffinity},
		{name: "session outside the rule is dropped", session: record(1), first: "b", reason: AffinityReasonRule, pick: RoutePickRule},
		{name: "session inside the rule member is kept", session: record(3), first: "b2", reason: AffinityReasonSession, pick: RoutePickAffinity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := testGroupData("ordered", testMember{sites: sites("a")}, testMember{sites: sites("b", "b2")})
			data.Group.Affinity = store.RouteGroupAffinitySession
			data.Rules = []store.RouteGroupRule{testRule(0, 1, `{"has_image":false}`)}
			query := CandidateQuery{Affinity: &AffinityInput{Response: tc.response, Session: tc.session, ToolTurn: tc.tool, Now: now}}
			result := planGroupCandidates(groupPlanInput{Data: data, Features: &RuleFeatures{}, Query: query})
			if result.Affinity == nil || result.Affinity.Reason != tc.reason || result.Pick.Mode != tc.pick || result.Items[0].Site.Name != tc.first {
				t.Fatalf("affinity = %#v, pick = %#v, order = %v", result.Affinity, result.Pick, seatNames(result.Items))
			}
		})
	}
}

func TestSampleRuleFeatures(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("test", -3*60*60)
	features, err := SampleRuleFeatures(RuleSample{Protocol: "chat", Time: "23:30"}, zone)
	if err != nil || features.Now.In(zone).Hour() != 23 || features.Now.Minute() != 30 {
		t.Fatalf("features = %#v, %v", features, err)
	}
	negative := -1
	for _, sample := range []RuleSample{{Protocol: "images"}, {Time: "7pm"}, {InputTokens: &negative}} {
		if _, err := SampleRuleFeatures(sample, zone); err == nil {
			t.Fatalf("sample %#v must be rejected", sample)
		}
	}
}

type ruleStore struct {
	group   store.RouteGroup
	members []store.RouteGroupMember
	rules   []store.RouteGroupRule
	models  []store.CanonicalModel
}

func newRuleStoreService(t *testing.T, data *ruleStore) *Service {
	t.Helper()
	db := routerTransactionPostgresGorm(t)
	db.DisableNestedTransaction = true
	mentions := func(tx *gorm.DB, id uuid.UUID) bool {
		return slices.ContainsFunc(tx.Statement.Vars, func(value any) bool { return fmt.Sprint(value) == id.String() })
	}
	if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		tx.Statement.Build("WHERE")
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.RouteGroup:
			if data.group.ID != uuid.Nil {
				*dest = []store.RouteGroup{data.group}
			}
		case *[]store.RouteGroupMember:
			*dest = slices.Clone(data.members)
		case *[]store.RouteGroupRule:
			*dest = slices.Clone(data.rules)
		case *store.CanonicalModel:
			for _, model := range data.models {
				if mentions(tx, model.ID) {
					*dest = model
					return
				}
			}
			_ = tx.AddError(gorm.ErrRecordNotFound)
		case *store.CanonicalModelAlias:
			_ = tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.CanonicalModel:
			*dest = slices.Clone(data.models)
		}
	}); err != nil {
		t.Fatal(err)
	}
	write := func(tx *gorm.DB) {
		tx.RowsAffected = 1
		switch item := tx.Statement.Dest.(type) {
		case *store.RouteGroup:
			if item.ID == uuid.Nil {
				item.ID = uuid.New()
			}
			data.group = *item
		case *store.RouteGroupMember:
			if index := slices.IndexFunc(data.members, func(member store.RouteGroupMember) bool { return member.ID == item.ID }); index >= 0 {
				data.members[index] = *item
			} else {
				data.members = append(data.members, *item)
			}
		case *store.RouteGroupRule:
			data.rules = append(data.rules, *item)
		}
	}
	if err := db.Callback().Create().Replace("gorm:create", write); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Update().Replace("gorm:update", write); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Delete().Replace("gorm:delete", func(tx *gorm.DB) {
		tx.Statement.Build("WHERE")
		switch tx.Statement.Dest.(type) {
		case *store.RouteGroupRule:
			data.rules = slices.DeleteFunc(data.rules, func(rule store.RouteGroupRule) bool { return mentions(tx, rule.GroupID) || mentions(tx, rule.MemberID) })
		case *store.RouteGroupMember:
			data.members = slices.DeleteFunc(data.members, func(member store.RouteGroupMember) bool { return mentions(tx, member.ID) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	return NewService(routerStoreBackedByGorm(t, db))
}

func TestSaveRouteGroupRules(t *testing.T) {
	t.Parallel()
	data := &ruleStore{}
	for index := range 3 {
		data.models = append(data.models, store.CanonicalModel{ID: testID(2, index), ModelKey: "m-" + strconv.Itoa(index), Status: "active"})
	}
	service := newRuleStoreService(t, data)
	member := func(model int) RouteGroupMemberInput {
		item := RouteGroupMemberInput{Tier: 1, Weight: 1, Enabled: true, CanonicalModelID: data.models[model].ID}
		for _, existing := range data.members {
			if existing.CanonicalModelID.UUID == item.CanonicalModelID {
				item.ID = existing.ID
			}
		}
		return item
	}
	rule := func(index int) RouteGroupRuleInput {
		return RouteGroupRuleInput{MemberIndex: index, Enabled: true, Conditions: []byte(`{"has_image":true}`)}
	}
	save := func(id uuid.UUID, rules *[]RouteGroupRuleInput, members ...RouteGroupMemberInput) (RouteGroupView, error) {
		input := RouteGroupInput{Name: "team", ModelName: "team-model", Enabled: true, Members: members, Rules: rules}
		if id == uuid.Nil {
			return service.CreateRouteGroup(context.Background(), input)
		}
		return service.UpdateRouteGroup(context.Background(), id, input)
	}

	view, err := save(uuid.Nil, &[]RouteGroupRuleInput{rule(1), rule(0)}, member(0), member(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Rules) != 2 || view.Rules[0].MemberIndex != 1 || view.Rules[1].MemberIndex != 0 || view.Rules[0].Rule.MemberID != data.members[1].ID {
		t.Fatalf("created rules = %#v", view.Rules)
	}
	id, kept := view.Group.ID, view.Rules[0].Rule.ID

	view, err = save(id, nil, member(1), member(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Rules) != 1 || view.Rules[0].Rule.ID != kept || view.Rules[0].Rule.Position != 0 || view.Rules[0].Rule.MemberID != view.Members[view.Rules[0].MemberIndex].Member.ID || len(data.rules) != 1 {
		t.Fatalf("preserved rules = %#v, stored = %#v", view.Rules, data.rules)
	}

	for _, invalid := range [][]RouteGroupRuleInput{
		{rule(2)},
		{rule(-1)},
		{{MemberIndex: 0, Conditions: []byte(`{}`)}},
		{{ID: uuid.New(), MemberIndex: 0, Conditions: []byte(`{"has_image":true}`)}},
		slices.Repeat([]RouteGroupRuleInput{rule(0)}, routeGroupMaxRules+1),
	} {
		_, err := save(id, &invalid, member(1), member(2))
		assertRouteGroupErrorCode(t, err, RouteGroupErrorInvalid)
	}

	view, err = save(id, &[]RouteGroupRuleInput{}, member(1), member(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Rules) != 0 || len(data.rules) != 0 {
		t.Fatalf("cleared rules = %#v", data.rules)
	}
}
