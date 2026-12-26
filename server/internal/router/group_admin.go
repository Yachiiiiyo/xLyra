package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/catalog"
	"xlyra/server/internal/store"
)

const (
	RouteGroupErrorInvalid       = "route_group_invalid"
	RouteGroupErrorNameTaken     = "route_group_name_taken"
	RouteGroupErrorAliasConflict = "route_group_alias_conflict"

	routeGroupMaxMembers     = 200
	routeGroupUsageWindow    = 24 * time.Hour
	routeGroupMinFirstOutput = 1000
	routeGroupMaxFirstOutput = 600000
	routeGroupMinAttempts    = 1
	routeGroupMaxAttempts    = 20
	routeGroupMaxTier        = 200
	routeGroupMaxWeight      = 100
	routeGroupMaxRules       = 20

	RouteGroupMemberKindModel      = "model"
	RouteGroupMemberKindSiteModel  = "site_model"
	RouteGroupMemberKindCredential = "credential"
)

type RouteGroupError struct {
	Code    string
	Message string
}

func (e *RouteGroupError) Error() string {
	return e.Message
}

func invalidRouteGroup(format string, args ...any) error {
	return &RouteGroupError{Code: RouteGroupErrorInvalid, Message: fmt.Sprintf(format, args...)}
}

type RouteGroupMemberInput struct {
	ID               uuid.UUID
	Tier             int
	Weight           int
	Enabled          bool
	CanonicalModelID uuid.UUID
	SiteModelID      uuid.UUID
	SiteCredentialID uuid.UUID
}

type RouteGroupRuleInput struct {
	ID          uuid.UUID
	MemberIndex int
	Scope       string
	Enabled     bool
	Conditions  []byte
}

type RouteGroupRuleView struct {
	Rule        store.RouteGroupRule
	MemberIndex int
}

type RouteGroupInput struct {
	Name                 string
	Description          string
	Enabled              bool
	ModelName            string
	Strategy             string
	Access               string
	Affinity             string
	FirstOutputTimeoutMS *int
	MaxAttempts          *int
	Members              []RouteGroupMemberInput
	APIKeyIDs            *[]uuid.UUID
	Rules                *[]RouteGroupRuleInput
}

type RouteGroupMemberView struct {
	Member           store.RouteGroupMember
	Kind             string
	ModelKey         string
	ModelDisplayName string
	SiteID           uuid.UUID
	SiteName         string
	UpstreamName     string
	CredentialName   string
}

type RouteGroupAPIKeyView struct {
	ID         uuid.UUID
	Name       string
	Restricted bool
}

type RouteGroupView struct {
	Group          store.RouteGroup
	Members        []RouteGroupMemberView
	APIKeys        []RouteGroupAPIKeyView
	OverridesModel bool
	Rules          []RouteGroupRuleView
}

type RouteGroupMemberOption struct {
	SiteModelID  uuid.UUID
	SiteID       uuid.UUID
	SiteName     string
	UpstreamName string
	Credentials  []RouteGroupCredentialOption
}

type RouteGroupCredentialOption struct {
	ID   uuid.UUID
	Name string
}

type RouteGroupMemberUsage struct {
	MemberID uuid.UUID
	Requests int64
	Share    float64
}

type RouteGroupUsage struct {
	WindowHours int
	Total       int64
	Members     []RouteGroupMemberUsage
}

func (s *Service) ListRouteGroups(ctx context.Context) ([]RouteGroupView, error) {
	groups, err := store.NewRouteGroupRepository(s.db.DB()).List(ctx)
	if err != nil {
		return nil, err
	}
	return s.routeGroupViews(ctx, groups)
}

func (s *Service) GetRouteGroup(ctx context.Context, id uuid.UUID) (RouteGroupView, error) {
	group, err := store.NewRouteGroupRepository(s.db.DB()).GetByID(ctx, id)
	if err != nil {
		return RouteGroupView{}, err
	}
	views, err := s.routeGroupViews(ctx, []store.RouteGroup{group})
	if err != nil {
		return RouteGroupView{}, err
	}
	return views[0], nil
}

func (s *Service) CreateRouteGroup(ctx context.Context, input RouteGroupInput) (RouteGroupView, error) {
	return s.saveRouteGroup(ctx, uuid.Nil, input)
}

func (s *Service) UpdateRouteGroup(ctx context.Context, id uuid.UUID, input RouteGroupInput) (RouteGroupView, error) {
	return s.saveRouteGroup(ctx, id, input)
}

func (s *Service) SetRouteGroupStatus(ctx context.Context, id uuid.UUID, enabled bool) (RouteGroupView, error) {
	err := s.db.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := store.NewRouteGroupRepository(tx)
		group, err := repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		group.Enabled = enabled
		return repo.Update(ctx, &group)
	})
	if err != nil {
		return RouteGroupView{}, err
	}
	return s.GetRouteGroup(ctx, id)
}

func (s *Service) DeleteRouteGroup(ctx context.Context, id uuid.UUID) error {
	repo := store.NewRouteGroupRepository(s.db.DB())
	if _, err := repo.GetByID(ctx, id); err != nil {
		return err
	}
	return repo.Delete(ctx, id)
}

func (s *Service) saveRouteGroup(ctx context.Context, id uuid.UUID, input RouteGroupInput) (RouteGroupView, error) {
	err := s.db.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := store.NewRouteGroupRepository(tx)
		group := store.RouteGroup{}
		var existing []store.RouteGroupMember
		var existingRules []store.RouteGroupRule
		if id != uuid.Nil {
			var err error
			if group, err = repo.GetByID(ctx, id); err != nil {
				return err
			}
			if existing, err = repo.Members(ctx, id); err != nil {
				return err
			}
			if existingRules, err = repo.Rules(ctx, id); err != nil {
				return err
			}
		}
		if err := applyRouteGroupInput(&group, input); err != nil {
			return err
		}
		if err := checkRouteGroupName(ctx, tx, group); err != nil {
			return err
		}
		members, err := checkRouteGroupMembers(ctx, tx, input.Members, existing)
		if err != nil {
			return err
		}
		var rules []store.RouteGroupRule
		if input.Rules != nil {
			if rules, err = checkRouteGroupRules(*input.Rules, len(members), existingRules); err != nil {
				return err
			}
		}
		if input.APIKeyIDs != nil {
			if err := checkRouteGroupAPIKeys(ctx, tx, *input.APIKeyIDs); err != nil {
				return err
			}
		}
		if id == uuid.Nil {
			err = repo.Create(ctx, &group)
		} else {
			err = repo.Update(ctx, &group)
		}
		if err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "duplicate key") {
				return &RouteGroupError{Code: RouteGroupErrorNameTaken, Message: "a route group already uses this model name"}
			}
			return err
		}
		id = group.ID
		memberIDs, err := repo.SaveMembers(ctx, group.ID, members)
		if err != nil {
			return err
		}
		if input.Rules != nil {
			for index := range rules {
				rules[index].MemberID = memberIDs[(*input.Rules)[index].MemberIndex]
			}
		} else {
			saved := slices.Clone(members)
			for index := range saved {
				saved[index].ID, saved[index].GroupID, saved[index].Position = memberIDs[index], group.ID, index
			}
			if rules, err = repo.RetargetRules(ctx, existingRules, existing, saved); err != nil {
				return err
			}
		}
		if len(rules) > 0 || len(existingRules) > 0 {
			if err := repo.SaveRules(ctx, group.ID, rules); err != nil {
				return err
			}
		}
		if input.APIKeyIDs != nil {
			return repo.SetGroupAPIKeys(ctx, group.ID, *input.APIKeyIDs)
		}
		return nil
	})
	if err != nil {
		return RouteGroupView{}, err
	}
	return s.GetRouteGroup(ctx, id)
}

func applyRouteGroupInput(group *store.RouteGroup, input RouteGroupInput) error {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return invalidRouteGroup("name is required")
	}
	modelName := catalog.NormalizeModelKey(input.ModelName)
	if modelName == "" {
		return invalidRouteGroup("model_name is required")
	}
	strategy := strings.TrimSpace(input.Strategy)
	switch strategy {
	case "":
		strategy = store.RouteGroupStrategyWeighted
	case store.RouteGroupStrategyOrdered, store.RouteGroupStrategyWeighted, store.RouteGroupStrategyCheapest, store.RouteGroupStrategyFastest, store.RouteGroupStrategySmart:
	default:
		return invalidRouteGroup("strategy must be ordered, weighted, cheapest, fastest or smart")
	}
	access := strings.TrimSpace(input.Access)
	switch access {
	case "":
		access = store.RouteGroupAccessAll
	case store.RouteGroupAccessAll, store.RouteGroupAccessSelected:
	default:
		return invalidRouteGroup("access must be all or selected")
	}
	affinity := strings.TrimSpace(input.Affinity)
	switch affinity {
	case "":
		affinity = group.AffinityMode()
	case store.RouteGroupAffinityAuto, store.RouteGroupAffinitySession, store.RouteGroupAffinityOff:
	default:
		return invalidRouteGroup("affinity must be auto, session or off")
	}
	if timeout := input.FirstOutputTimeoutMS; timeout != nil && (*timeout < routeGroupMinFirstOutput || *timeout > routeGroupMaxFirstOutput) {
		return invalidRouteGroup("first_output_timeout_ms must be between %d and %d", routeGroupMinFirstOutput, routeGroupMaxFirstOutput)
	}
	maxAttempts := group.AttemptLimit()
	if input.MaxAttempts != nil {
		maxAttempts = *input.MaxAttempts
		if maxAttempts < routeGroupMinAttempts || maxAttempts > routeGroupMaxAttempts {
			return invalidRouteGroup("max_attempts must be between %d and %d", routeGroupMinAttempts, routeGroupMaxAttempts)
		}
	}
	group.Name = name
	group.Description = strings.TrimSpace(input.Description)
	group.Enabled = input.Enabled
	group.ModelName = modelName
	group.Strategy = strategy
	group.Access = access
	group.Affinity = affinity
	group.FirstOutputTimeoutMS = input.FirstOutputTimeoutMS
	group.MaxAttempts = maxAttempts
	return nil
}

func checkRouteGroupRules(inputs []RouteGroupRuleInput, members int, existing []store.RouteGroupRule) ([]store.RouteGroupRule, error) {
	if len(inputs) > routeGroupMaxRules {
		return nil, invalidRouteGroup("a route group allows at most %d rules", routeGroupMaxRules)
	}
	known := map[uuid.UUID]store.RouteGroupRule{}
	for _, rule := range existing {
		known[rule.ID] = rule
	}
	result := make([]store.RouteGroupRule, 0, len(inputs))
	for index, input := range inputs {
		position := index + 1
		rule := store.RouteGroupRule{Enabled: input.Enabled}
		if input.ID != uuid.Nil {
			previous, ok := known[input.ID]
			if !ok {
				return nil, invalidRouteGroup("rule %d: id does not belong to this group or is repeated", position)
			}
			delete(known, input.ID)
			rule.ID, rule.CreatedAt = previous.ID, previous.CreatedAt
		}
		if input.MemberIndex < 0 || input.MemberIndex >= members {
			return nil, invalidRouteGroup("rule %d: member_index is out of range", position)
		}
		switch strings.TrimSpace(input.Scope) {
		case "", store.RouteGroupRuleScopeMember:
			rule.Scope = store.RouteGroupRuleScopeMember
		case store.RouteGroupRuleScopeModel:
			rule.Scope = store.RouteGroupRuleScopeModel
		default:
			return nil, invalidRouteGroup("rule %d: scope must be member or model", position)
		}
		conditions, err := ParseRuleConditions(input.Conditions)
		if err != nil {
			return nil, invalidRouteGroup("rule %d: %s", position, err.Error())
		}
		encoded, err := json.Marshal(conditions)
		if err != nil {
			return nil, err
		}
		rule.Conditions = store.JSON(encoded)
		result = append(result, rule)
	}
	return result, nil
}

func checkRouteGroupName(ctx context.Context, tx *gorm.DB, group store.RouteGroup) error {
	other, found, err := store.NewRouteGroupRepository(tx).FindByModelName(ctx, group.ModelName)
	if err != nil {
		return err
	}
	if found && other.ID != group.ID {
		return &RouteGroupError{Code: RouteGroupErrorNameTaken, Message: "a route group already uses this model name"}
	}
	canonicalModels := store.NewCanonicalModelRepository(tx)
	_, err = canonicalModels.GetByKey(ctx, group.ModelName)
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	_, _, err = canonicalModels.GetAliasWithModel(ctx, group.ModelName)
	if err == nil {
		return &RouteGroupError{Code: RouteGroupErrorAliasConflict, Message: "the model name is already an alias of a model"}
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return nil
}

func checkRouteGroupMembers(ctx context.Context, tx *gorm.DB, inputs []RouteGroupMemberInput, existing []store.RouteGroupMember) ([]store.RouteGroupMember, error) {
	if len(inputs) == 0 || len(inputs) > routeGroupMaxMembers {
		return nil, invalidRouteGroup("a route group needs between 1 and %d members", routeGroupMaxMembers)
	}
	known := map[uuid.UUID]bool{}
	for _, member := range existing {
		known[member.ID] = true
	}
	targets := map[[3]uuid.UUID]bool{}
	result := make([]store.RouteGroupMember, 0, len(inputs))
	for index, input := range inputs {
		position := index + 1
		if input.ID != uuid.Nil {
			if !known[input.ID] {
				return nil, invalidRouteGroup("member %d: id does not belong to this group or is repeated", position)
			}
			delete(known, input.ID)
		}
		if input.Tier < 1 || input.Tier > routeGroupMaxTier {
			return nil, invalidRouteGroup("member %d: tier must be between 1 and %d", position, routeGroupMaxTier)
		}
		if input.Weight < 1 || input.Weight > routeGroupMaxWeight {
			return nil, invalidRouteGroup("member %d: weight must be between 1 and %d", position, routeGroupMaxWeight)
		}
		if (input.CanonicalModelID == uuid.Nil) == (input.SiteModelID == uuid.Nil) {
			return nil, invalidRouteGroup("member %d: exactly one of canonical_model_id and site_model_id is required", position)
		}
		if input.SiteCredentialID != uuid.Nil && input.SiteModelID == uuid.Nil {
			return nil, invalidRouteGroup("member %d: site_credential_id needs site_model_id", position)
		}
		target := [3]uuid.UUID{input.CanonicalModelID, input.SiteModelID, input.SiteCredentialID}
		if targets[target] {
			return nil, invalidRouteGroup("member %d: the same target is already a member", position)
		}
		targets[target] = true
		if err := checkRouteGroupTarget(ctx, tx, input); err != nil {
			var groupErr *RouteGroupError
			if errors.As(err, &groupErr) {
				return nil, invalidRouteGroup("member %d: %s", position, groupErr.Message)
			}
			return nil, err
		}
		result = append(result, store.RouteGroupMember{
			ID:               input.ID,
			Tier:             input.Tier,
			Weight:           input.Weight,
			Enabled:          input.Enabled,
			CanonicalModelID: uuid.NullUUID{UUID: input.CanonicalModelID, Valid: input.CanonicalModelID != uuid.Nil},
			SiteModelID:      uuid.NullUUID{UUID: input.SiteModelID, Valid: input.SiteModelID != uuid.Nil},
			SiteCredentialID: uuid.NullUUID{UUID: input.SiteCredentialID, Valid: input.SiteCredentialID != uuid.Nil},
		})
	}
	return result, nil
}

func checkRouteGroupTarget(ctx context.Context, tx *gorm.DB, input RouteGroupMemberInput) error {
	if input.CanonicalModelID != uuid.Nil {
		if _, err := store.NewCanonicalModelRepository(tx).GetByID(ctx, input.CanonicalModelID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return invalidRouteGroup("model was not found")
			}
			return err
		}
		return nil
	}
	model, err := store.NewSiteModelRepository(tx).GetByID(ctx, input.SiteModelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalidRouteGroup("site model was not found")
		}
		return err
	}
	if !model.CanonicalID.Valid {
		return invalidRouteGroup("site model is not matched to a model")
	}
	site, err := store.NewSiteRepository(tx).GetByID(ctx, model.SiteID)
	if err != nil || store.SiteDeleted(site) {
		return invalidRouteGroup("site was not found")
	}
	if input.SiteCredentialID == uuid.Nil {
		return nil
	}
	data, err := loadRouteGroupKeys(ctx, tx, []uuid.UUID{model.ID}, []uuid.UUID{site.ID})
	if err != nil {
		return err
	}
	bound := data.boundCredentials(model, site)
	if !slices.ContainsFunc(bound, func(credential store.SiteCredential) bool { return credential.ID == input.SiteCredentialID }) {
		return invalidRouteGroup("credential is not bound to the site model")
	}
	return nil
}

func checkRouteGroupAPIKeys(ctx context.Context, tx *gorm.DB, ids []uuid.UUID) error {
	repo := store.NewAPIKeyRepository(tx)
	for _, id := range ids {
		apiKey, err := repo.GetByID(ctx, id)
		if err != nil || apiKey.KeyKind == store.APIKeyKindAgentInternal {
			return invalidRouteGroup("api key %s was not found", id)
		}
	}
	return nil
}

type routeGroupKeys struct {
	bindings    []store.SiteAPIKeyModel
	credentials []store.SiteCredential
	states      map[uuid.UUID]store.SiteAPIKeyState
}

func loadRouteGroupKeys(ctx context.Context, db *gorm.DB, siteModelIDs []uuid.UUID, siteIDs []uuid.UUID) (routeGroupKeys, error) {
	data := routeGroupKeys{states: map[uuid.UUID]store.SiteAPIKeyState{}}
	if len(siteModelIDs) == 0 {
		return data, nil
	}
	if err := db.WithContext(ctx).Where(map[string]any{"site_model_id": siteModelIDs}).Find(&data.bindings).Error; err != nil {
		return data, fmt.Errorf("load route group keys: %w", err)
	}
	if err := db.WithContext(ctx).Where(map[string]any{"site_id": siteIDs}).Find(&data.credentials).Error; err != nil {
		return data, fmt.Errorf("load route group keys: %w", err)
	}
	var states []store.SiteAPIKeyState
	if err := db.WithContext(ctx).Where(map[string]any{"site_id": siteIDs}).Find(&states).Error; err != nil {
		return data, fmt.Errorf("load route group keys: %w", err)
	}
	for _, state := range states {
		data.states[state.SiteCredentialID] = state
	}
	return data, nil
}

func (k routeGroupKeys) boundCredentials(model store.SiteModel, site store.Site) []store.SiteCredential {
	bound := map[uuid.UUID]bool{}
	for _, binding := range k.bindings {
		if binding.SiteModelID.Valid && binding.SiteModelID.UUID == model.ID {
			bound[binding.SiteCredentialID] = true
		}
	}
	siteWide := len(bound) == 0 && site.SiteType != "newapi"
	result := []store.SiteCredential{}
	for _, credential := range k.credentials {
		if credential.SiteID != site.ID {
			continue
		}
		if (bound[credential.ID] && store.IsModelBoundCredentialType(credential.CredentialType)) || (siteWide && store.IsAPIKeyCredentialType(credential.CredentialType)) {
			result = append(result, credential)
		}
	}
	return result
}

func (k routeGroupKeys) name(credential store.SiteCredential) string {
	return store.SiteCredentialDisplayName(credential, k.states[credential.ID])
}

type routeGroupTargets struct {
	canonical  map[uuid.UUID]store.CanonicalModel
	siteModels map[uuid.UUID]store.SiteModel
	sites      map[uuid.UUID]store.Site
	keys       routeGroupKeys
}

func (s *Service) loadRouteGroupTargets(ctx context.Context, members []store.RouteGroupMember) (routeGroupTargets, error) {
	targets := routeGroupTargets{
		canonical:  map[uuid.UUID]store.CanonicalModel{},
		siteModels: map[uuid.UUID]store.SiteModel{},
		sites:      map[uuid.UUID]store.Site{},
	}
	db := s.db.DB()
	siteModelIDs := []uuid.UUID{}
	for _, member := range members {
		if member.SiteModelID.Valid {
			siteModelIDs = append(siteModelIDs, member.SiteModelID.UUID)
		}
	}
	siteIDs := []uuid.UUID{}
	if len(siteModelIDs) > 0 {
		var siteModels []store.SiteModel
		if err := db.WithContext(ctx).Where(map[string]any{"id": siteModelIDs}).Find(&siteModels).Error; err != nil {
			return targets, fmt.Errorf("load route group members: %w", err)
		}
		for _, model := range siteModels {
			targets.siteModels[model.ID] = model
			siteIDs = append(siteIDs, model.SiteID)
		}
		var sites []store.Site
		if err := db.WithContext(ctx).Where(map[string]any{"id": siteIDs}).Find(&sites).Error; err != nil {
			return targets, fmt.Errorf("load route group members: %w", err)
		}
		for _, site := range sites {
			targets.sites[site.ID] = site
		}
	}
	canonicalIDs := []uuid.UUID{}
	for _, member := range members {
		if member.CanonicalModelID.Valid {
			canonicalIDs = append(canonicalIDs, member.CanonicalModelID.UUID)
		} else if id := targets.siteModels[member.SiteModelID.UUID].CanonicalID; id.Valid {
			canonicalIDs = append(canonicalIDs, id.UUID)
		}
	}
	if len(canonicalIDs) > 0 {
		var models []store.CanonicalModel
		if err := db.WithContext(ctx).Where(map[string]any{"id": canonicalIDs}).Find(&models).Error; err != nil {
			return targets, fmt.Errorf("load route group members: %w", err)
		}
		for _, model := range models {
			targets.canonical[model.ID] = model
		}
	}
	keys, err := loadRouteGroupKeys(ctx, db, siteModelIDs, siteIDs)
	if err != nil {
		return targets, err
	}
	targets.keys = keys
	return targets, nil
}

func (t routeGroupTargets) view(member store.RouteGroupMember) RouteGroupMemberView {
	view := RouteGroupMemberView{Member: member, Kind: RouteGroupMemberKindModel}
	canonicalID := member.CanonicalModelID.UUID
	if member.SiteModelID.Valid {
		view.Kind = RouteGroupMemberKindSiteModel
		model := t.siteModels[member.SiteModelID.UUID]
		canonicalID = model.CanonicalID.UUID
		view.UpstreamName = model.UpstreamName
		view.SiteID = model.SiteID
		view.SiteName = t.sites[model.SiteID].Name
	}
	if member.SiteCredentialID.Valid {
		view.Kind = RouteGroupMemberKindCredential
		for _, credential := range t.keys.credentials {
			if credential.ID == member.SiteCredentialID.UUID {
				view.CredentialName = t.keys.name(credential)
			}
		}
	}
	canonical := t.canonical[canonicalID]
	view.ModelKey = canonical.ModelKey
	view.ModelDisplayName = canonical.DisplayName
	return view
}

func (s *Service) routeGroupViews(ctx context.Context, groups []store.RouteGroup) ([]RouteGroupView, error) {
	if len(groups) == 0 {
		return []RouteGroupView{}, nil
	}
	repo := store.NewRouteGroupRepository(s.db.DB())
	ids := make([]uuid.UUID, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	members, err := repo.Members(ctx, ids...)
	if err != nil {
		return nil, err
	}
	rules, err := repo.Rules(ctx, ids...)
	if err != nil {
		return nil, err
	}
	targets, err := s.loadRouteGroupTargets(ctx, members)
	if err != nil {
		return nil, err
	}
	permissions, err := repo.Permissions(ctx)
	if err != nil {
		return nil, err
	}
	apiKeys := map[uuid.UUID]store.APIKey{}
	if len(permissions) > 0 {
		keyIDs := make([]uuid.UUID, 0, len(permissions))
		for _, permission := range permissions {
			keyIDs = append(keyIDs, permission.APIKeyID)
		}
		var items []store.APIKey
		if err := s.db.DB().WithContext(ctx).Where(map[string]any{"id": keyIDs}).Find(&items).Error; err != nil {
			return nil, fmt.Errorf("list route group api keys: %w", err)
		}
		for _, item := range items {
			apiKeys[item.ID] = item
		}
	}
	canonicalModels := store.NewCanonicalModelRepository(s.db.DB())
	result := make([]RouteGroupView, 0, len(groups))
	for _, group := range groups {
		view := RouteGroupView{Group: group, Members: []RouteGroupMemberView{}, APIKeys: []RouteGroupAPIKeyView{}, Rules: []RouteGroupRuleView{}}
		for _, member := range members {
			if member.GroupID == group.ID {
				view.Members = append(view.Members, targets.view(member))
			}
		}
		for _, rule := range rules {
			index := slices.IndexFunc(view.Members, func(item RouteGroupMemberView) bool { return item.Member.ID == rule.MemberID })
			if rule.GroupID == group.ID && index >= 0 {
				view.Rules = append(view.Rules, RouteGroupRuleView{Rule: rule, MemberIndex: index})
			}
		}
		for _, permission := range permissions {
			apiKey, ok := apiKeys[permission.APIKeyID]
			if permission.RouteGroupID != group.ID || !ok || apiKey.KeyKind == store.APIKeyKindAgentInternal {
				continue
			}
			view.APIKeys = append(view.APIKeys, RouteGroupAPIKeyView{
				ID:         apiKey.ID,
				Name:       apiKey.Name,
				Restricted: apiKey.SitePolicy == "allow_list" || apiKey.ModelPolicy == "allow_list",
			})
		}
		slices.SortFunc(view.APIKeys, func(a, b RouteGroupAPIKeyView) int {
			if order := strings.Compare(a.Name, b.Name); order != 0 {
				return order
			}
			return slices.Compare(a.ID[:], b.ID[:])
		})
		model, err := canonicalModels.GetByKey(ctx, group.ModelName)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		view.OverridesModel = err == nil && model.Status == "active"
		result = append(result, view)
	}
	return result, nil
}

func (s *Service) RouteGroupMemberOptions(ctx context.Context, canonicalModelID uuid.UUID) ([]RouteGroupMemberOption, error) {
	db := s.db.DB()
	models, err := store.NewSiteModelRepository(db).ListByCanonical(ctx, canonicalModelID)
	if err != nil {
		return nil, err
	}
	result := []RouteGroupMemberOption{}
	if len(models) == 0 {
		return result, nil
	}
	siteModelIDs := make([]uuid.UUID, 0, len(models))
	siteIDs := make([]uuid.UUID, 0, len(models))
	for _, model := range models {
		siteModelIDs = append(siteModelIDs, model.ID)
		siteIDs = append(siteIDs, model.SiteID)
	}
	var sites []store.Site
	if err := db.WithContext(ctx).Where(map[string]any{"id": siteIDs}).Find(&sites).Error; err != nil {
		return nil, fmt.Errorf("list route group member options: %w", err)
	}
	sitesByID := map[uuid.UUID]store.Site{}
	for _, site := range sites {
		sitesByID[site.ID] = site
	}
	keys, err := loadRouteGroupKeys(ctx, db, siteModelIDs, siteIDs)
	if err != nil {
		return nil, err
	}
	for _, model := range models {
		site, ok := sitesByID[model.SiteID]
		if !ok || store.SiteDeleted(site) || model.Status != "active" {
			continue
		}
		option := RouteGroupMemberOption{SiteModelID: model.ID, SiteID: site.ID, SiteName: site.Name, UpstreamName: model.UpstreamName, Credentials: []RouteGroupCredentialOption{}}
		for _, credential := range keys.boundCredentials(model, site) {
			option.Credentials = append(option.Credentials, RouteGroupCredentialOption{ID: credential.ID, Name: keys.name(credential)})
		}
		slices.SortFunc(option.Credentials, func(a, b RouteGroupCredentialOption) int {
			if order := strings.Compare(a.Name, b.Name); order != 0 {
				return order
			}
			return slices.Compare(a.ID[:], b.ID[:])
		})
		result = append(result, option)
	}
	slices.SortFunc(result, func(a, b RouteGroupMemberOption) int {
		if order := strings.Compare(a.SiteName, b.SiteName); order != 0 {
			return order
		}
		return strings.Compare(a.UpstreamName, b.UpstreamName)
	})
	return result, nil
}

func (s *Service) RouteGroupUsage(ctx context.Context, groupID uuid.UUID) (RouteGroupUsage, error) {
	repo := store.NewRouteGroupRepository(s.db.DB())
	if _, err := repo.GetByID(ctx, groupID); err != nil {
		return RouteGroupUsage{}, err
	}
	members, err := repo.Members(ctx, groupID)
	if err != nil {
		return RouteGroupUsage{}, err
	}
	since := time.Now().Add(-routeGroupUsageWindow)
	total, err := repo.SuccessfulRequests(ctx, groupID, uuid.Nil, since)
	if err != nil {
		return RouteGroupUsage{}, err
	}
	usage := RouteGroupUsage{WindowHours: int(routeGroupUsageWindow / time.Hour), Total: total, Members: []RouteGroupMemberUsage{}}
	for _, member := range members {
		item := RouteGroupMemberUsage{MemberID: member.ID}
		if total > 0 {
			item.Requests, err = repo.SuccessfulRequests(ctx, groupID, member.ID, since)
			if err != nil {
				return RouteGroupUsage{}, err
			}
			item.Share = float64(item.Requests) / float64(total)
		}
		usage.Members = append(usage.Members, item)
	}
	return usage, nil
}
