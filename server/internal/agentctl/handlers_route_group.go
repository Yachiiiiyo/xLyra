package agentctl

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"xlyra/server/internal/catalog"
	routeengine "xlyra/server/internal/router"
)

func (e *Engine) resolveRouteGroup(ctx context.Context, value string) (routeengine.RouteGroupView, *callError) {
	views, err := e.Deps().Router.ListRouteGroups(ctx)
	if err != nil {
		return routeengine.RouteGroupView{}, newCallError(http.StatusInternalServerError, ErrCodeInternal, err.Error())
	}
	id, _ := uuid.Parse(value)
	name := catalog.NormalizeModelKey(value)
	for _, view := range views {
		if view.Group.ID == id || view.Group.ModelName == name {
			return view, nil
		}
	}
	return routeengine.RouteGroupView{}, newCallError(http.StatusNotFound, ErrCodeNotFound, "route group not found").withField("group")
}

func (e *Engine) handleRouteGroups(ctx context.Context, action string, req CallRequest) (callResult, *callError) {
	if action == "groups" {
		views, err := e.Deps().Router.ListRouteGroups(ctx)
		if err != nil {
			return callResult{}, newCallError(http.StatusInternalServerError, ErrCodeInternal, err.Error())
		}
		items := make([]map[string]any, 0, len(views))
		for _, view := range views {
			items = append(items, ctlRouteGroup(view))
		}
		return callResult{Data: map[string]any{"items": items, "count": len(items)}}, nil
	}
	value := strings.TrimSpace(req.Target)
	if value == "" {
		value = strings.TrimSpace(stringParam(req.Params, "group"))
	}
	if value == "" {
		return callResult{}, newCallError(http.StatusBadRequest, ErrCodeInvalidArgument, "group is required").withField("group")
	}
	view, ce := e.resolveRouteGroup(ctx, value)
	if ce != nil {
		return callResult{}, ce
	}
	return callResult{Data: ctlRouteGroup(view)}, nil
}

func (e *Engine) routeGroupQueryID(ctx context.Context, req CallRequest) (uuid.UUID, *callError) {
	value := strings.TrimSpace(stringParam(req.Params, "group"))
	if value == "" {
		return uuid.Nil, nil
	}
	view, ce := e.resolveRouteGroup(ctx, value)
	if ce != nil {
		return uuid.Nil, ce
	}
	return view.Group.ID, nil
}

func ctlRouteGroup(view routeengine.RouteGroupView) map[string]any {
	members := make([]map[string]any, 0, len(view.Members))
	for _, item := range view.Members {
		members = append(members, map[string]any{
			"id":                item.Member.ID.String(),
			"tier":              item.Member.Tier,
			"weight":            item.Member.Weight,
			"enabled":           item.Member.Enabled,
			"kind":              item.Kind,
			"model_key":         item.ModelKey,
			"site_name":         item.SiteName,
			"upstream_name":     item.UpstreamName,
			"credential_pinned": item.Member.SiteCredentialID.Valid,
		})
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
			"conditions":   json.RawMessage(item.Rule.Conditions),
		})
	}
	return map[string]any{
		"rules":                   rules,
		"id":                      view.Group.ID.String(),
		"name":                    view.Group.Name,
		"model_name":              view.Group.ModelName,
		"enabled":                 view.Group.Enabled,
		"strategy":                view.Group.Strategy,
		"access":                  view.Group.Access,
		"affinity":                view.Group.AffinityMode(),
		"first_output_timeout_ms": view.Group.FirstOutputTimeoutMS,
		"max_attempts":            view.Group.AttemptLimit(),
		"overrides_model":         view.OverridesModel,
		"members":                 members,
	}
}
