package gateway

import (
	"context"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/site"
	"xlyra/server/internal/store"
	"xlyra/server/internal/textpipeline"
)

const routeGroupLogSeatLimit = 10

type routeGroupContextKey struct{}

type routeGroupInfo struct {
	group *store.RouteGroup
	seats []map[string]any
	rule  *routeengine.RuleHit
}

func withRouteGroup(ctx context.Context, group *store.RouteGroup, candidates []routeengine.Candidate) context.Context {
	if group == nil {
		if _, ok := routeGroupFromContext(ctx); !ok {
			return ctx
		}
		return context.WithValue(ctx, routeGroupContextKey{}, routeGroupInfo{})
	}
	seats := make([]map[string]any, 0, min(len(candidates), routeGroupLogSeatLimit))
	for _, candidate := range candidates {
		if len(seats) >= routeGroupLogSeatLimit || candidate.Group == nil {
			break
		}
		seat := map[string]any{
			"member_id":         candidate.Group.MemberID.String(),
			"tier":              candidate.Group.Tier,
			"weight":            candidate.Group.Weight,
			"site":              candidate.Site.Name,
			"upstream_name":     candidate.Model.UpstreamName,
			"model_key":         candidate.Group.CanonicalModel.ModelKey,
			"cooling":           candidate.Cooling,
			"credential_pinned": candidate.Group.PinnedCredentialID != nil,
		}
		mergeSeatFactors(seat, candidate.Group)
		seats = append(seats, seat)
	}
	return context.WithValue(ctx, routeGroupContextKey{}, routeGroupInfo{group: group, seats: seats})
}

func withRouteRule(ctx context.Context, rule *routeengine.RuleHit) context.Context {
	info, ok := routeGroupFromContext(ctx)
	if !ok || rule == nil {
		return ctx
	}
	info.rule = rule
	return context.WithValue(ctx, routeGroupContextKey{}, info)
}

func mergeSeatFactors(payload map[string]any, seat *routeengine.GroupSeat) {
	if seat.Factors != nil {
		payload["factors"] = seat.Factors
		payload["effective_weight"] = seat.EffectiveWeight
	}
}

func routeGroupFromContext(ctx context.Context) (routeGroupInfo, bool) {
	if ctx == nil {
		return routeGroupInfo{}, false
	}
	info, ok := ctx.Value(routeGroupContextKey{}).(routeGroupInfo)
	return info, ok && info.group != nil
}

func mergeRouteGroupMetadata(metadata map[string]any, ctx context.Context, candidate *routeengine.Candidate) {
	info, ok := routeGroupFromContext(ctx)
	if !ok || metadata == nil || (candidate != nil && candidate.Group == nil) {
		return
	}
	payload := map[string]any{
		"id":         info.group.ID.String(),
		"name":       info.group.Name,
		"model_name": info.group.ModelName,
		"strategy":   info.group.Strategy,
		"seats":      info.seats,
	}
	if info.rule != nil {
		payload["rule_id"] = info.rule.ID.String()
	}
	if candidate != nil && candidate.Group != nil {
		payload["member_id"] = candidate.Group.MemberID.String()
		payload["tier"] = candidate.Group.Tier
		mergeSeatFactors(payload, candidate.Group)
	}
	metadata["route_group"] = payload
}

func routeGroupRecordIDs(ctx context.Context, candidate *routeengine.Candidate) (uuid.UUID, uuid.UUID) {
	if candidate != nil && candidate.Group != nil {
		return candidate.Group.GroupID, candidate.Group.MemberID
	}
	if info, ok := routeGroupFromContext(ctx); ok && candidate == nil {
		return info.group.ID, uuid.Nil
	}
	return uuid.Nil, uuid.Nil
}

func isolatedCandidateRequest(request gatewayRequest) gatewayRequest {
	request.Payload = textpipeline.DeepCopyJSONMap(request.Payload)
	return request
}

func routeGroupGatewayConfig(cfg *site.GatewayConfig, candidate routeengine.Candidate) *site.GatewayConfig {
	if candidate.Group == nil || candidate.Group.FirstOutputTimeoutMS == nil {
		return cfg
	}
	result := site.GatewayConfig{}
	if cfg != nil {
		result = *cfg
	}
	timeout := *candidate.Group.FirstOutputTimeoutMS
	result.FirstOutputTimeoutMS = &timeout
	return &result
}

func impersonationModelNames(request gatewayRequest, candidate routeengine.Candidate) []string {
	names := []string{candidate.Model.UpstreamName, candidate.Model.DisplayName}
	if candidate.Group != nil {
		return names
	}
	return append(names, request.RequestedModel, stringFromPayloadModel(request.Payload))
}
