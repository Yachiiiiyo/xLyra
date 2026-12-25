package gateway

import (
	"context"
	"math/rand"
	"sort"
	"strings"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

type credentialSeedKey struct{}

type credentialSeed struct {
	value  string
	spread bool
}

func withCredentialSeed(ctx context.Context, request gatewayRequest) context.Context {
	return context.WithValue(ctx, credentialSeedKey{}, credentialSeedFor(request))
}

func withoutCredentialSeed(ctx context.Context) context.Context {
	return context.WithValue(ctx, credentialSeedKey{}, credentialSeed{})
}

func credentialSeedFor(request gatewayRequest) credentialSeed {
	if session := gatewaySessionHeaderHint(request); session != "" {
		return credentialSeed{value: "session:" + session, spread: true}
	}
	if key := strings.TrimSpace(anyString(request.Payload["prompt_cache_key"])); key != "" {
		return credentialSeed{value: "cache-key:" + key, spread: true}
	}
	if request.DownstreamPath == gatewayEndpointResponses {
		return credentialSeed{}
	}
	return credentialSeed{value: lineageAffinitySeed(request), spread: true}
}

func spreadCredentials(ctx context.Context, credentials []store.GatewayCredential) []store.GatewayCredential {
	seed, _ := ctx.Value(credentialSeedKey{}).(credentialSeed)
	if !seed.spread || len(credentials) < 2 {
		return credentials
	}
	ordered := append([]store.GatewayCredential(nil), credentials...)
	keys := make(map[uuid.UUID]float64, len(ordered))
	for _, item := range ordered {
		keys[item.Credential.ID] = routeengine.SeededUniform(seed.value, item.Credential.ID, rand.Float64)
	}
	for start := 0; start < len(ordered); {
		end := start + 1
		for end < len(ordered) && sameCredentialFooting(ordered[start], ordered[end]) {
			end++
		}
		tier := ordered[start:end]
		sort.SliceStable(tier, func(i, j int) bool { return keys[tier[i].Credential.ID] < keys[tier[j].Credential.ID] })
		start = end
	}
	return ordered
}

func sameCredentialFooting(a, b store.GatewayCredential) bool {
	return store.SiteCredentialRoutingPriority(a.Credential) == store.SiteCredentialRoutingPriority(b.Credential) &&
		store.GatewayCredentialQuotaAvailable(a.State) == store.GatewayCredentialQuotaAvailable(b.State)
}
