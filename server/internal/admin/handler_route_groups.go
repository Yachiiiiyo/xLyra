package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

type routeGroupMemberRequest struct {
	ID               *string `json:"id"`
	Tier             int     `json:"tier"`
	Weight           int     `json:"weight"`
	Enabled          *bool   `json:"enabled"`
	CanonicalModelID *string `json:"canonical_model_id"`
	SiteModelID      *string `json:"site_model_id"`
	SiteCredentialID *string `json:"site_credential_id"`
}

type routeGroupRuleRequest struct {
	ID          *string         `json:"id"`
	MemberIndex *int            `json:"member_index"`
	Scope       string          `json:"scope"`
	Enabled     *bool           `json:"enabled"`
	Conditions  json.RawMessage `json:"conditions"`
}

type routeGroupRequest struct {
	Name                 string                    `json:"name"`
	Description          string                    `json:"description"`
	Enabled              *bool                     `json:"enabled"`
	ModelName            string                    `json:"model_name"`
	Strategy             string                    `json:"strategy"`
	Access               string                    `json:"access"`
	Affinity             string                    `json:"affinity"`
	FirstOutputTimeoutMS *int                      `json:"first_output_timeout_ms"`
	MaxAttempts          *int                      `json:"max_attempts"`
	Members              []routeGroupMemberRequest `json:"members"`
	APIKeyIDs            *[]string                 `json:"api_key_ids"`
	Rules                *[]routeGroupRuleRequest  `json:"rules"`
}

func (h Handler) ListRouteGroups(w http.ResponseWriter, r *http.Request) {
	if !h.routeGroupsAvailable(w, r) {
		return
	}
	views, err := h.router.ListRouteGroups(r.Context())
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "route_group_list_failed", "failed to list route groups")
		return
	}
	items := make([]map[string]any, 0, len(views))
	for _, view := range views {
		items = append(items, routeGroupPayload(view))
	}
	h.writeItems(w, http.StatusOK, items, map[string]any{"count": len(items)})
}

func (h Handler) GetRouteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := h.routeGroupID(w, r)
	if !ok {
		return
	}
	view, err := h.router.GetRouteGroup(r.Context(), id)
	if err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_get_failed")
		return
	}
	h.writePayload(w, http.StatusOK, routeGroupPayload(view))
}

func (h Handler) CreateRouteGroup(w http.ResponseWriter, r *http.Request) {
	if !h.routeGroupsAvailable(w, r) {
		return
	}
	input, ok := h.routeGroupInput(w, r)
	if !ok {
		return
	}
	view, err := h.router.CreateRouteGroup(r.Context(), input)
	if err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_create_failed")
		return
	}
	h.invalidateGatewayModelsCache()
	h.writePayload(w, http.StatusCreated, routeGroupPayload(view))
}

func (h Handler) UpdateRouteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := h.routeGroupID(w, r)
	if !ok {
		return
	}
	input, ok := h.routeGroupInput(w, r)
	if !ok {
		return
	}
	view, err := h.router.UpdateRouteGroup(r.Context(), id, input)
	if err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_update_failed")
		return
	}
	h.invalidateGatewayModelsCache()
	h.writePayload(w, http.StatusOK, routeGroupPayload(view))
}

func (h Handler) UpdateRouteGroupStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := h.routeGroupID(w, r)
	if !ok {
		return
	}
	var payload struct {
		Enabled *bool `json:"enabled"`
	}
	if !h.decodeJSON(w, r, &payload) {
		return
	}
	if payload.Enabled == nil {
		h.writeError(w, r, http.StatusBadRequest, routeengine.RouteGroupErrorInvalid, "enabled is required")
		return
	}
	view, err := h.router.SetRouteGroupStatus(r.Context(), id, *payload.Enabled)
	if err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_update_failed")
		return
	}
	h.invalidateGatewayModelsCache()
	h.writePayload(w, http.StatusOK, routeGroupPayload(view))
}

func (h Handler) DeleteRouteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := h.routeGroupID(w, r)
	if !ok {
		return
	}
	if err := h.router.DeleteRouteGroup(r.Context(), id); err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_delete_failed")
		return
	}
	h.invalidateGatewayModelsCache()
	w.WriteHeader(http.StatusNoContent)
}

func (h Handler) ListRouteGroupMemberOptions(w http.ResponseWriter, r *http.Request) {
	if !h.routeGroupsAvailable(w, r) {
		return
	}
	canonicalModelID, err := uuid.Parse(strings.TrimSpace(r.URL.Query().Get("canonical_model_id")))
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, routeengine.RouteGroupErrorInvalid, "canonical_model_id must be a valid uuid")
		return
	}
	options, err := h.router.RouteGroupMemberOptions(r.Context(), canonicalModelID)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "route_group_options_failed", "failed to list member options")
		return
	}
	items := make([]map[string]any, 0, len(options))
	for _, option := range options {
		credentials := make([]map[string]any, 0, len(option.Credentials))
		for _, credential := range option.Credentials {
			credentials = append(credentials, map[string]any{"id": credential.ID.String(), "name": credential.Name})
		}
		items = append(items, map[string]any{
			"site_model_id": option.SiteModelID.String(),
			"site_id":       option.SiteID.String(),
			"site_name":     option.SiteName,
			"upstream_name": option.UpstreamName,
			"credentials":   credentials,
		})
	}
	h.writeItems(w, http.StatusOK, items, map[string]any{"count": len(items)})
}

func (h Handler) GetRouteGroupUsage(w http.ResponseWriter, r *http.Request) {
	id, ok := h.routeGroupID(w, r)
	if !ok {
		return
	}
	usage, err := h.router.RouteGroupUsage(r.Context(), id)
	if err != nil {
		h.writeRouteGroupError(w, r, err, "route_group_usage_failed")
		return
	}
	members := make([]map[string]any, 0, len(usage.Members))
	for _, member := range usage.Members {
		members = append(members, map[string]any{"member_id": member.MemberID.String(), "requests": member.Requests, "share": member.Share})
	}
	h.writePayload(w, http.StatusOK, map[string]any{"window_hours": usage.WindowHours, "total": usage.Total, "members": members})
}

func (h Handler) routeGroupsAvailable(w http.ResponseWriter, r *http.Request) bool {
	if h.router == nil {
		h.writeError(w, r, http.StatusServiceUnavailable, "router_service_unavailable", "router service is not available")
		return false
	}
	return true
}

func (h Handler) routeGroupID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	if !h.routeGroupsAvailable(w, r) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "routeGroupID"))
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, "invalid_route_group_id", "route group id must be a valid uuid")
		return uuid.Nil, false
	}
	return id, true
}

func (h Handler) writeRouteGroupError(w http.ResponseWriter, r *http.Request, err error, fallback string) {
	var groupErr *routeengine.RouteGroupError
	switch {
	case errors.As(err, &groupErr):
		status := http.StatusBadRequest
		if groupErr.Code != routeengine.RouteGroupErrorInvalid {
			status = http.StatusConflict
		}
		h.writeError(w, r, status, groupErr.Code, groupErr.Message)
	case errors.Is(err, store.ErrRouteGroupNotFound):
		h.writeError(w, r, http.StatusNotFound, "route_group_not_found", "route group was not found")
	default:
		h.logWarn("route group request failed", "error_code", fallback, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, fallback, "route group request failed")
	}
}

func (h Handler) routeGroupInput(w http.ResponseWriter, r *http.Request) (routeengine.RouteGroupInput, bool) {
	var payload routeGroupRequest
	if !h.decodeJSON(w, r, &payload) {
		return routeengine.RouteGroupInput{}, false
	}
	valid := true
	parse := func(value *string) uuid.UUID {
		if value == nil || strings.TrimSpace(*value) == "" {
			return uuid.Nil
		}
		id, err := uuid.Parse(strings.TrimSpace(*value))
		if err != nil {
			valid = false
		}
		return id
	}
	input := routeengine.RouteGroupInput{
		Name:                 payload.Name,
		Description:          payload.Description,
		Enabled:              payload.Enabled == nil || *payload.Enabled,
		ModelName:            payload.ModelName,
		Strategy:             payload.Strategy,
		Access:               payload.Access,
		Affinity:             payload.Affinity,
		FirstOutputTimeoutMS: payload.FirstOutputTimeoutMS,
		MaxAttempts:          payload.MaxAttempts,
	}
	for _, member := range payload.Members {
		input.Members = append(input.Members, routeengine.RouteGroupMemberInput{
			ID:               parse(member.ID),
			Tier:             member.Tier,
			Weight:           member.Weight,
			Enabled:          member.Enabled == nil || *member.Enabled,
			CanonicalModelID: parse(member.CanonicalModelID),
			SiteModelID:      parse(member.SiteModelID),
			SiteCredentialID: parse(member.SiteCredentialID),
		})
	}
	if payload.APIKeyIDs != nil {
		ids := []uuid.UUID{}
		for _, value := range *payload.APIKeyIDs {
			ids = append(ids, parse(&value))
		}
		input.APIKeyIDs = &ids
	}
	if payload.Rules != nil {
		rules := []routeengine.RouteGroupRuleInput{}
		for _, rule := range *payload.Rules {
			index := -1
			if rule.MemberIndex != nil {
				index = *rule.MemberIndex
			}
			rules = append(rules, routeengine.RouteGroupRuleInput{
				ID:          parse(rule.ID),
				MemberIndex: index,
				Scope:       rule.Scope,
				Enabled:     rule.Enabled == nil || *rule.Enabled,
				Conditions:  rule.Conditions,
			})
		}
		input.Rules = &rules
	}
	if !valid {
		h.writeError(w, r, http.StatusBadRequest, routeengine.RouteGroupErrorInvalid, "ids must be valid uuids")
		return routeengine.RouteGroupInput{}, false
	}
	return input, true
}

func routeGroupPayload(view routeengine.RouteGroupView) map[string]any {
	members := make([]map[string]any, 0, len(view.Members))
	for _, item := range view.Members {
		var siteID any
		if item.SiteID != uuid.Nil {
			siteID = item.SiteID.String()
		}
		members = append(members, map[string]any{
			"id":                 item.Member.ID.String(),
			"tier":               item.Member.Tier,
			"weight":             item.Member.Weight,
			"enabled":            item.Member.Enabled,
			"canonical_model_id": nullUUIDValue(item.Member.CanonicalModelID),
			"site_model_id":      nullUUIDValue(item.Member.SiteModelID),
			"site_credential_id": nullUUIDValue(item.Member.SiteCredentialID),
			"kind":               item.Kind,
			"model_key":          item.ModelKey,
			"model_display_name": item.ModelDisplayName,
			"site_id":            siteID,
			"site_name":          item.SiteName,
			"upstream_name":      item.UpstreamName,
			"credential_name":    item.CredentialName,
		})
	}
	apiKeys := make([]map[string]any, 0, len(view.APIKeys))
	for _, apiKey := range view.APIKeys {
		apiKeys = append(apiKeys, map[string]any{"id": apiKey.ID.String(), "name": apiKey.Name, "restricted": apiKey.Restricted})
	}
	rules := make([]map[string]any, 0, len(view.Rules))
	for _, item := range view.Rules {
		rules = append(rules, map[string]any{
			"id":           item.Rule.ID.String(),
			"member_id":    item.Rule.MemberID.String(),
			"member_index": item.MemberIndex,
			"scope":        item.Rule.Scope,
			"position":     item.Rule.Position,
			"enabled":      item.Rule.Enabled,
			"conditions":   jsonRaw(item.Rule.Conditions),
		})
	}
	group := view.Group
	return map[string]any{
		"id":                      group.ID.String(),
		"name":                    group.Name,
		"description":             group.Description,
		"enabled":                 group.Enabled,
		"model_name":              group.ModelName,
		"strategy":                group.Strategy,
		"access":                  group.Access,
		"affinity":                group.AffinityMode(),
		"first_output_timeout_ms": group.FirstOutputTimeoutMS,
		"max_attempts":            group.AttemptLimit(),
		"overrides_model":         view.OverridesModel,
		"created_at":              timeString(group.CreatedAt),
		"updated_at":              timeString(group.UpdatedAt),
		"members":                 members,
		"rules":                   rules,
		"api_keys":                apiKeys,
	}
}
