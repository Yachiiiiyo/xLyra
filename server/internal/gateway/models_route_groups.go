package gateway

import (
	"context"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"

	"xlyra/server/internal/auth"
	"xlyra/server/internal/catalog"
	"xlyra/server/internal/store"
)

type listedRouteGroups struct {
	groups  []store.RouteGroup
	members map[uuid.UUID][]store.RouteGroupMember
}

func (h Handler) usableRouteGroups(ctx context.Context, apiKey store.APIKey) (listedRouteGroups, error) {
	result := listedRouteGroups{members: map[uuid.UUID][]store.RouteGroupMember{}}
	if h.router == nil {
		return result, nil
	}
	repo := store.NewRouteGroupRepository(h.db.DB())
	groups, err := repo.List(ctx)
	if err != nil {
		return result, err
	}
	restricted := auth.APIKeyRestricted(apiKey)
	needsSelection := slices.ContainsFunc(groups, func(group store.RouteGroup) bool {
		return group.Enabled && !auth.RouteGroupUsable(group, restricted, false)
	})
	var selected []uuid.UUID
	if needsSelection {
		selected, err = repo.GroupIDsForAPIKey(ctx, apiKey.ID)
		if err != nil {
			return result, err
		}
	}
	ids := []uuid.UUID{}
	for _, group := range groups {
		if group.Enabled && auth.RouteGroupUsable(group, restricted, slices.Contains(selected, group.ID)) {
			result.groups = append(result.groups, group)
			ids = append(ids, group.ID)
		}
	}
	members, err := repo.Members(ctx, ids...)
	if err != nil {
		return result, err
	}
	for _, member := range members {
		result.members[member.GroupID] = append(result.members[member.GroupID], member)
	}
	result.groups = slices.DeleteFunc(result.groups, func(group store.RouteGroup) bool {
		return len(result.members[group.ID]) == 0
	})
	return result, nil
}

type routableSiteModel struct {
	model     store.SiteModel
	canonical store.CanonicalModel
	site      store.Site
}

type modelsCatalogView struct {
	siteModels          []routableSiteModel
	apiKeyModels        []store.SiteAPIKeyModel
	credentials         []store.SiteCredential
	states              map[uuid.UUID]store.SiteAPIKeyState
	cooldowns           []store.RouteCooldown
	modelBindingCounts  map[uuid.UUID]int
	pinnedKeyUsableMemo map[store.RouteSeatKey]bool
}

func (v modelsCatalogView) pinnedKeyUsable(item routableSiteModel, credentialID uuid.UUID) bool {
	key := store.RouteSeatKey{SiteModelID: item.model.ID, CredentialID: credentialID}
	if usable, ok := v.pinnedKeyUsableMemo[key]; ok {
		return usable
	}
	index := slices.IndexFunc(v.credentials, func(credential store.SiteCredential) bool { return credential.ID == credentialID })
	usable := false
	if index >= 0 && v.credentials[index].SiteID == item.site.ID {
		credential := v.credentials[index : index+1]
		if v.modelBindingCounts[item.model.ID] == 0 && item.site.SiteType != "newapi" {
			usable = gatewaySiteCredentialCounts(credential, v.states, v.cooldowns)[item.site.ID] > 0
		} else {
			bindings := []store.SiteAPIKeyModel{}
			for _, binding := range v.apiKeyModels {
				if binding.SiteCredentialID == credentialID && binding.SiteModelID.Valid && binding.SiteModelID.UUID == item.model.ID {
					bindings = append(bindings, binding)
				}
			}
			usable = gatewayModelCredentialCounts(bindings, credential, v.states, v.cooldowns)[item.model.ID] > 0
		}
	}
	v.pinnedKeyUsableMemo[key] = usable
	return usable
}

type groupMemberListing struct {
	metadata  map[string]any
	provider  string
	endpoints map[string]struct{}
}

func (v modelsCatalogView) memberListing(member store.RouteGroupMember) (groupMemberListing, map[string]struct{}, bool) {
	var listing groupMemberListing
	siteTypes := map[string]struct{}{}
	var item map[string]any
	for _, seat := range v.siteModels {
		if member.CanonicalModelID.Valid && seat.canonical.ID != member.CanonicalModelID.UUID {
			continue
		}
		if member.SiteModelID.Valid && seat.model.ID != member.SiteModelID.UUID {
			continue
		}
		if member.SiteCredentialID.Valid && !v.pinnedKeyUsable(seat, member.SiteCredentialID.UUID) {
			continue
		}
		if item == nil {
			item = canonicalModelPayload(seat.canonical)
			listing.provider, _ = item["owned_by"].(string)
			listing.endpoints = map[string]struct{}{}
		}
		applyModelCapabilitiesMetadata(item, seat.model.Capabilities)
		for _, endpointType := range gatewayModelEndpointTypes(seat.model) {
			listing.endpoints[endpointType] = struct{}{}
		}
		if siteType := strings.TrimSpace(strings.ToLower(seat.site.SiteType)); siteType != "" {
			siteTypes[siteType] = struct{}{}
		}
	}
	if item == nil {
		return listing, nil, false
	}
	listing.metadata, _ = item["metadata"].(map[string]any)
	return listing, siteTypes, true
}

func (v modelsCatalogView) routeGroupPayload(group store.RouteGroup, members []store.RouteGroupMember) (map[string]any, bool) {
	listings := []groupMemberListing{}
	siteTypes := map[string]struct{}{}
	for _, member := range members {
		if !member.Enabled {
			continue
		}
		listing, types, ok := v.memberListing(member)
		if !ok {
			continue
		}
		listings = append(listings, listing)
		for siteType := range types {
			siteTypes[siteType] = struct{}{}
		}
	}
	if len(listings) == 0 {
		return nil, false
	}
	first := listings[0]
	metadata := map[string]any{
		"route_group_id": group.ID.String(),
		"display_name":   defaultString(group.Name, group.ModelName),
		"category":       first.metadata["category"],
	}
	owner := first.provider
	endpoints := map[string]struct{}{}
	for endpointType := range first.endpoints {
		endpoints[endpointType] = struct{}{}
	}
	methods, hasMethods := metadataStrings(first.metadata["supported_generation_methods"])
	effort := first.metadata["reasoning_effort"]
	for _, listing := range listings {
		if listing.provider != owner {
			owner = "xlyra"
		}
		if listing.metadata["category"] != metadata["category"] {
			metadata["category"] = "chat"
		}
		if !sameMetadataValue(listing.metadata["reasoning_effort"], effort) {
			effort = nil
		}
		for endpointType := range endpoints {
			if _, ok := listing.endpoints[endpointType]; !ok {
				delete(endpoints, endpointType)
			}
		}
		other, ok := metadataStrings(listing.metadata["supported_generation_methods"])
		hasMethods = hasMethods && ok
		methods = slices.DeleteFunc(methods, func(method string) bool { return !slices.Contains(other, method) })
		for _, key := range []string{"input_token_limit", "output_token_limit"} {
			value, ok := metadataNumber(listing.metadata[key])
			if !ok {
				continue
			}
			if current, exists := metadataNumber(metadata[key]); !exists || value < current {
				metadata[key] = listing.metadata[key]
			}
		}
	}
	if effort != nil {
		metadata["reasoning_effort"] = effort
	}
	if hasMethods {
		metadata["supported_generation_methods"] = methods
	}
	item := map[string]any{
		"id":       group.ModelName,
		"object":   "model",
		"created":  group.CreatedAt.Unix(),
		"owned_by": owner,
		"metadata": metadata,
	}
	applyModelEndpointTypes(item, endpoints)
	applyModelSiteTypes(item, siteTypes)
	return item, true
}

func applyRouteGroupModels(data []map[string]any, itemsByModelKey map[string]map[string]any, groups listedRouteGroups, view modelsCatalogView) []map[string]any {
	if len(groups.groups) == 0 {
		return data
	}
	names := map[string]bool{}
	for _, group := range groups.groups {
		names[group.ModelName] = true
	}
	for modelKey := range itemsByModelKey {
		if names[catalog.NormalizeModelKey(modelKey)] {
			delete(itemsByModelKey, modelKey)
		}
	}
	data = slices.DeleteFunc(data, func(item map[string]any) bool {
		id, _ := item["id"].(string)
		return names[catalog.NormalizeModelKey(id)]
	})
	added := []map[string]any{}
	for _, group := range groups.groups {
		item, ok := view.routeGroupPayload(group, groups.members[group.ID])
		if !ok {
			continue
		}
		itemsByModelKey[group.ModelName] = item
		added = append(added, item)
	}
	sort.SliceStable(added, func(i, j int) bool {
		left, _ := added[i]["id"].(string)
		right, _ := added[j]["id"].(string)
		return left < right
	})
	return append(data, added...)
}

func metadataStrings(value any) ([]string, bool) {
	switch items := value.(type) {
	case []string:
		return slices.Clone(items), true
	case []any:
		result := make([]string, 0, len(items))
		for _, item := range items {
			if text, ok := item.(string); ok {
				result = append(result, text)
			}
		}
		return result, true
	default:
		return nil, false
	}
}

func metadataNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case int32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, true
	default:
		return 0, false
	}
}

func sameMetadataValue(left any, right any) bool {
	return reflect.DeepEqual(left, right)
}
