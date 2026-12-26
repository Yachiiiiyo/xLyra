package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type RouteSeatKey struct {
	SiteModelID  uuid.UUID
	CredentialID uuid.UUID
}

type RouteKeyUsage struct {
	CredentialID uuid.UUID
	Usage        JSON
}

type RouteGroupCandidates struct {
	Group     RouteGroup
	Members   []RouteGroupMember
	Rules     []RouteGroupRule
	Models    map[uuid.UUID]CanonicalModel
	Rows      map[uuid.UUID][]RouteCandidateRow
	Pins      map[RouteSeatKey]RouteCandidateRow
	Keys      map[uuid.UUID][]uuid.UUID
	KeyUsage  map[uuid.UUID][]RouteKeyUsage
	Cooldowns []RouteCooldown
}

type routeGroupStatic struct {
	group   RouteGroup
	members []RouteGroupMember
	rules   []RouteGroupRule
}

func (r RouteCandidateRepository) loadGroup(ctx context.Context, groupID uuid.UUID) (routeGroupStatic, error) {
	var data routeGroupStatic
	repo := NewRouteGroupRepository(r.db)
	group, err := repo.GetByID(ctx, groupID)
	if err != nil {
		return data, err
	}
	members, err := repo.Members(ctx, groupID)
	if err != nil {
		return data, err
	}
	siteModelIDs := make([]uuid.UUID, 0, len(members))
	for _, member := range members {
		if member.SiteModelID.Valid {
			siteModelIDs = append(siteModelIDs, member.SiteModelID.UUID)
		}
	}
	if len(siteModelIDs) > 0 {
		var siteModels []SiteModel
		if err := r.db.WithContext(ctx).Where(uuidIn("id", siteModelIDs)).Find(&siteModels).Error; err != nil {
			return data, fmt.Errorf("list route group site models: %w", err)
		}
		canonicalBySiteModel := map[uuid.UUID]uuid.NullUUID{}
		for _, model := range siteModels {
			canonicalBySiteModel[model.ID] = model.CanonicalID
		}
		for index, member := range members {
			if member.SiteModelID.Valid {
				members[index].CanonicalModelID = canonicalBySiteModel[member.SiteModelID.UUID]
			}
		}
	}
	if data.rules, err = repo.Rules(ctx, groupID); err != nil {
		return data, err
	}
	data.group = group
	data.members = members
	return data, nil
}

func (s *Store) RouteGroupCandidates(ctx context.Context, groupID uuid.UUID) (RouteGroupCandidates, error) {
	repo := NewRouteCandidateRepository(s.db)
	var group routeGroupStatic
	var err error
	if s.routes == nil {
		group, err = repo.loadGroup(ctx, groupID)
	} else {
		group, err = loadSnapshot(ctx, s.routes, groupID, repo.loadGroup)
	}
	if err != nil {
		return RouteGroupCandidates{}, err
	}

	result := RouteGroupCandidates{
		Group:    group.group,
		Members:  slices.Clone(group.members),
		Rules:    slices.Clone(group.rules),
		Models:   map[uuid.UUID]CanonicalModel{},
		Rows:     map[uuid.UUID][]RouteCandidateRow{},
		Pins:     map[RouteSeatKey]RouteCandidateRow{},
		Keys:     map[uuid.UUID][]uuid.UUID{},
		KeyUsage: map[uuid.UUID][]RouteKeyUsage{},
	}
	statics := []routeStatic{}
	merged := routeStatic{}
	loaded := map[uuid.UUID]bool{}
	for _, member := range group.members {
		canonicalID := member.CanonicalModelID.UUID
		if !member.Enabled || !member.CanonicalModelID.Valid || loaded[canonicalID] {
			continue
		}
		loaded[canonicalID] = true
		var static routeStatic
		if s.routes == nil {
			static, err = repo.loadStatic(ctx, canonicalID)
		} else {
			static, err = loadSnapshot(ctx, s.routes, canonicalID, repo.loadStatic)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return RouteGroupCandidates{}, err
		}
		statics = append(statics, static)
		merged.siteModels = append(merged.siteModels, static.siteModels...)
	}

	dynamic, err := repo.loadDynamic(ctx, merged)
	if err != nil {
		return RouteGroupCandidates{}, err
	}
	result.Cooldowns = dynamic.cooldowns

	pinned := map[uuid.UUID]bool{}
	for _, member := range group.members {
		if member.Enabled && member.SiteModelID.Valid && member.SiteCredentialID.Valid {
			pinned[member.SiteModelID.UUID] = true
		}
	}
	now := time.Now()
	for _, static := range statics {
		rows, err := buildRouteCandidateRows(static, dynamic, now)
		if err != nil {
			return RouteGroupCandidates{}, err
		}
		result.Models[static.canonical.ID] = static.canonical
		result.Rows[static.canonical.ID] = rows
		for _, row := range rows {
			if group.group.Strategy == RouteGroupStrategySmart {
				for _, key := range usableRouteKeys(row, static, dynamic, now) {
					result.KeyUsage[row.SiteModelID] = append(result.KeyUsage[row.SiteModelID], RouteKeyUsage{CredentialID: key.Credential.ID, Usage: key.State.Usage})
				}
			}
			if pinned[row.SiteModelID] {
				addRouteSeatPins(&result, row, static, dynamic, now)
			}
		}
	}
	return result, nil
}

func addRouteSeatPins(result *RouteGroupCandidates, row RouteCandidateRow, static routeStatic, dynamic routeDynamic, now time.Time) {
	keys := usableRouteKeys(row, static, dynamic, now)
	for _, key := range keys {
		pin := row
		pin.ModelAPIKeyCount, pin.ModelAvailableKeyCount, pin.SiteCredentialCount = 1, 1, 1
		pin.PricingGroupName.Valid, pin.PricingCurrency.Valid, pin.PricingBillingType.Valid = false, false, false
		pin.PricingInputValue.Valid, pin.PricingOutputValue.Valid, pin.PricingImageRatio.Valid = false, false, false
		pin.PricingPerRequestValue.Valid, pin.PricingQuotaType.Valid = false, false
		pin.PricingGroupName.String, pin.PricingCurrency.String, pin.PricingBillingType.String = "", "", ""
		setPreferredRouteCredential(&pin, key)
		fillRoutePricing(&pin, static.pricings)
		result.Pins[RouteSeatKey{SiteModelID: row.SiteModelID, CredentialID: key.Credential.ID}] = pin
		result.Keys[row.SiteModelID] = append(result.Keys[row.SiteModelID], key.Credential.ID)
	}
}

func usableRouteKeys(row RouteCandidateRow, static routeStatic, dynamic routeDynamic, now time.Time) []GatewayCredential {
	credentials := map[uuid.UUID]SiteCredential{}
	for _, credential := range static.credentials {
		credentials[credential.ID] = credential
	}
	states := map[uuid.UUID]SiteAPIKeyState{}
	for _, state := range dynamic.keyStates {
		states[state.SiteCredentialID] = state
	}
	bound := false
	items := map[uuid.UUID]GatewayCredential{}
	for _, binding := range static.apiKeyModels {
		if !binding.SiteModelID.Valid || binding.SiteModelID.UUID != row.SiteModelID {
			continue
		}
		bound = true
		credential, ok := credentials[binding.SiteCredentialID]
		if !ok || credential.SiteID != row.SiteID || !IsModelBoundCredentialType(credential.CredentialType) || !binding.Available || !binding.Enabled {
			continue
		}
		if len(row.SupportedEndpointTypes) > 0 && len(binding.EffectiveEndpointTypes(row.SupportedEndpointTypes)) == 0 {
			continue
		}
		state := states[credential.ID]
		if credentialUsable(credential) && credentialStateUsableForCredentialAt(credential, state, now) && !credentialCooling(dynamic.cooldowns, row.SiteID, row.SiteModelID, credential.ID) {
			items[credential.ID] = GatewayCredential{Credential: credential, State: state, GroupName: state.GroupName, ModelUpdatedAt: binding.UpdatedAt}
		}
	}
	if !bound && row.SiteType != "newapi" {
		for _, credential := range static.credentials {
			state := states[credential.ID]
			if credential.SiteID != row.SiteID || !IsAPIKeyCredentialType(credential.CredentialType) || !credentialUsable(credential) || !credentialStateUsableForCredentialAt(credential, state, now) || credentialCooling(dynamic.cooldowns, row.SiteID, row.SiteModelID, credential.ID) {
				continue
			}
			items[credential.ID] = GatewayCredential{Credential: credential, State: state, GroupName: state.GroupName}
		}
	}
	result := make([]GatewayCredential, 0, len(items))
	for _, item := range items {
		result = append(result, item)
	}
	SortGatewayCredentials(result)
	return result
}
