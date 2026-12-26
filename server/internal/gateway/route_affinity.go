package gateway

import (
	"container/list"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
)

const (
	routeAffinitySessionTTL   = 24 * time.Hour
	routeAffinityResponseTTL  = 72 * time.Hour
	routeAffinityCacheSize    = 10000
	routeAffinityQueueSize    = 1024
	routeAffinityReadTimeout  = 2 * time.Second
	routeAffinityWriteTimeout = 5 * time.Second
	routeAffinityDrainTimeout = 5 * time.Second
)

type routeAffinityStore struct {
	db       *store.Store
	logger   *slog.Logger
	mu       sync.Mutex
	capacity int
	entries  map[string]*list.Element
	recent   *list.List
	queue    chan store.RouteAffinity
}

func newRouteAffinityStore(db *store.Store, logger *slog.Logger) *routeAffinityStore {
	return &routeAffinityStore{
		db:       db,
		logger:   logger,
		capacity: routeAffinityCacheSize,
		entries:  map[string]*list.Element{},
		recent:   list.New(),
		queue:    make(chan store.RouteAffinity, routeAffinityQueueSize),
	}
}

func (s *routeAffinityStore) get(ctx context.Context, identity string, now time.Time) (store.RouteAffinity, bool) {
	if s == nil || identity == "" {
		return store.RouteAffinity{}, false
	}
	if item, ok := s.cached(identity, now); ok {
		return item, true
	}
	if s.db == nil {
		return store.RouteAffinity{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, routeAffinityReadTimeout)
	defer cancel()
	item, found, err := store.NewRouteAffinityRepository(s.db.DB()).Find(readCtx, identity, now)
	if err != nil {
		s.warn(ctx, "route affinity lookup failed", "error", err)
		return store.RouteAffinity{}, false
	}
	if !found || item.Identity != identity || !item.ExpiresAt.After(now) {
		return store.RouteAffinity{}, false
	}
	return s.remember(item, false), true
}

func (s *routeAffinityStore) put(ctx context.Context, item store.RouteAffinity) {
	if s == nil || item.Identity == "" || item.SiteModelID == uuid.Nil {
		return
	}
	s.remember(item, true)
	select {
	case s.queue <- item:
	default:
		s.warn(ctx, "route affinity write queue full, dropping write")
	}
}

func (s *routeAffinityStore) cached(identity string, now time.Time) (store.RouteAffinity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[identity]
	if !ok {
		return store.RouteAffinity{}, false
	}
	item := element.Value.(store.RouteAffinity)
	if !item.ExpiresAt.After(now) {
		s.recent.Remove(element)
		delete(s.entries, identity)
		return store.RouteAffinity{}, false
	}
	s.recent.MoveToFront(element)
	return item, true
}

func (s *routeAffinityStore) remember(item store.RouteAffinity, replace bool) store.RouteAffinity {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element, ok := s.entries[item.Identity]; ok {
		s.recent.MoveToFront(element)
		if !replace {
			return element.Value.(store.RouteAffinity)
		}
		element.Value = item
		return item
	}
	s.entries[item.Identity] = s.recent.PushFront(item)
	for s.recent.Len() > s.capacity {
		oldest := s.recent.Back()
		s.recent.Remove(oldest)
		delete(s.entries, oldest.Value.(store.RouteAffinity).Identity)
	}
	return item
}

func (s *routeAffinityStore) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeAffinityDrainTimeout)
			defer cancel()
			s.flush(drainCtx)
			return
		case item := <-s.queue:
			s.write(context.WithoutCancel(ctx), item)
		}
	}
}

func (s *routeAffinityStore) flush(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case item := <-s.queue:
			s.write(ctx, item)
		default:
			return
		}
	}
}

func (s *routeAffinityStore) write(ctx context.Context, item store.RouteAffinity) {
	if s.db == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, routeAffinityWriteTimeout)
	defer cancel()
	if err := store.NewRouteAffinityRepository(s.db.DB()).Upsert(writeCtx, item); err != nil {
		s.warn(ctx, "route affinity write failed", "error", err)
	}
}

func (s *routeAffinityStore) warn(ctx context.Context, message string, args ...any) {
	if s.logger != nil {
		s.logger.WarnContext(ctx, message, append([]any{"scope", "gateway"}, args...)...)
	}
}

func (h Handler) RunRouteAffinityWriter(ctx context.Context) {
	if h.affinities != nil {
		h.affinities.run(ctx)
	}
}

type requestAffinity struct {
	store            *routeAffinityStore
	key              []byte
	apiKeyID         uuid.UUID
	source           string
	previousResponse string
	toolTurn         bool
	now              time.Time
	responseLoaded   bool
	response         *routeengine.AffinityRecord
	sessions         map[uuid.UUID]*routeengine.AffinityRecord
}

func (h Handler) newRequestAffinity(ctx context.Context, apiKeyID uuid.UUID, request gatewayRequest, now time.Time) *requestAffinity {
	if h.affinities == nil || len(h.cacheObservationKey) == 0 || apiKeyID == uuid.Nil || request.Diagnostic {
		return nil
	}
	previous := strings.TrimSpace(anyString(request.Payload["previous_response_id"]))
	if metadata, ok := responsesWebSocketMetadataFromContext(ctx); ok && previous == "" {
		previous = metadata.PreviousResponseID
	}
	return &requestAffinity{
		store:            h.affinities,
		key:              h.cacheObservationKey,
		apiKeyID:         apiKeyID,
		source:           routeAffinitySessionSource(request),
		previousResponse: previous,
		toolTurn:         routeAffinityToolTurn(request),
		now:              now,
		sessions:         map[uuid.UUID]*routeengine.AffinityRecord{},
	}
}

func routeAffinitySessionSource(request gatewayRequest) string {
	if hint := gatewaySessionHeaderHint(request); hint != "" {
		return "header:" + hint
	}
	if key := strings.TrimSpace(anyString(request.Payload["prompt_cache_key"])); key != "" {
		return "cache-key:" + key
	}
	if strings.TrimSpace(anyString(request.Payload["previous_response_id"])) != "" {
		return ""
	}
	return lineageAffinitySeed(request)
}

func routeAffinityToolTurn(request gatewayRequest) bool {
	if request.Canonical == nil {
		return false
	}
	for _, message := range slices.Backward(request.Canonical.Messages) {
		if message.Type == "function_call_output" {
			return true
		}
		if message.Role == "assistant" || message.Type == "function_call" {
			return false
		}
	}
	return false
}

func (a *requestAffinity) sessionIdentity(groupID uuid.UUID) string {
	if a.source == "" {
		return ""
	}
	return cacheObservationHMAC(a.key, "route-affinity-session", a.apiKeyID.String(), groupID.String(), a.source)
}

func (a *requestAffinity) responseIdentity(responseID string) string {
	if responseID == "" {
		return ""
	}
	return cacheObservationHMAC(a.key, "route-affinity-response", a.apiKeyID.String(), responseID)
}

func (a *requestAffinity) load(ctx context.Context, identity string) *routeengine.AffinityRecord {
	item, ok := a.store.get(ctx, identity, a.now)
	if !ok {
		return nil
	}
	return &routeengine.AffinityRecord{
		SiteModelID:  item.SiteModelID,
		CredentialID: item.SiteCredentialID.UUID,
		CachedTokens: item.CachedTokens,
		UpdatedAt:    item.UpdatedAt,
	}
}

func (a *requestAffinity) input(ctx context.Context, group *store.RouteGroup) *routeengine.AffinityInput {
	if a == nil || (group == nil && a.previousResponse == "") {
		return nil
	}
	if !a.responseLoaded {
		a.responseLoaded = true
		a.response = a.load(ctx, a.responseIdentity(a.previousResponse))
	}
	input := &routeengine.AffinityInput{Response: a.response, Now: a.now}
	if group == nil || group.AffinityMode() == store.RouteGroupAffinityOff {
		return input
	}
	session, loaded := a.sessions[group.ID]
	if !loaded {
		session = a.load(ctx, a.sessionIdentity(group.ID))
		a.sessions[group.ID] = session
	}
	input.Session = session
	input.ToolTurn = a.toolTurn
	return input
}

func (a *requestAffinity) record(ctx context.Context, group *store.RouteGroup, siteModelID uuid.UUID, result gatewayAttemptResult, responseID string) {
	if a == nil || !result.success || result.diagnostic {
		return
	}
	now := time.Now()
	item := store.RouteAffinity{
		SiteModelID:      siteModelID,
		SiteCredentialID: uuid.NullUUID{UUID: result.credentialID, Valid: result.credentialID != uuid.Nil},
		CachedTokens:     result.cachedPromptTokens + max(result.cacheWriteTokens, result.cacheCreationInputTokens),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if group != nil && group.AffinityMode() != store.RouteGroupAffinityOff {
		item.Identity, item.ExpiresAt = a.sessionIdentity(group.ID), now.Add(routeAffinitySessionTTL)
		a.store.put(ctx, item)
	}
	item.Identity, item.ExpiresAt = a.responseIdentity(responseID), now.Add(routeAffinityResponseTTL)
	a.store.put(ctx, item)
}

func bufferedResponseID(body []byte) string {
	var payload struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.ID)
}

type routeAffinityContextKey struct{}

func withRouteAffinity(ctx context.Context, result *routeengine.AffinityResult) context.Context {
	if result == nil {
		if _, ok := routeAffinityFromContext(ctx); !ok {
			return ctx
		}
	}
	return context.WithValue(ctx, routeAffinityContextKey{}, result)
}

func routeAffinityFromContext(ctx context.Context) (routeengine.AffinityResult, bool) {
	if ctx == nil {
		return routeengine.AffinityResult{}, false
	}
	result, _ := ctx.Value(routeAffinityContextKey{}).(*routeengine.AffinityResult)
	if result == nil {
		return routeengine.AffinityResult{}, false
	}
	return *result, true
}

func mergeRouteAffinityMetadata(metadata map[string]any, ctx context.Context) {
	result, ok := routeAffinityFromContext(ctx)
	if !ok || metadata == nil {
		return
	}
	if internal, _ := bridgeRecordingFromContext(ctx); internal {
		return
	}
	metadata["route_affinity"] = map[string]any{"applied": result.Applied, "reason": result.Reason}
}

func affinityCredentialFor(ctx context.Context, candidate routeengine.Candidate) (routeengine.AffinityResult, bool) {
	result, ok := routeAffinityFromContext(ctx)
	if !ok || !result.Applied || result.CredentialID == uuid.Nil || result.SiteModelID != candidate.Model.SiteModelID {
		return routeengine.AffinityResult{}, false
	}
	return result, true
}

func preferAffinityCredential(ctx context.Context, candidate routeengine.Candidate, credentials []store.GatewayCredential) []store.GatewayCredential {
	affinity, ok := affinityCredentialFor(ctx, candidate)
	if !ok {
		return credentials
	}
	index := slices.IndexFunc(credentials, func(item store.GatewayCredential) bool { return item.Credential.ID == affinity.CredentialID })
	if index <= 0 {
		return credentials
	}
	preferred := credentials[index]
	if !affinity.Forced && !store.IsAPIKeyCredentialType(preferred.Credential.CredentialType) && pooledCredentialSite(candidate.Site.SiteType) {
		return credentials
	}
	ordered := append(make([]store.GatewayCredential, 0, len(credentials)), preferred)
	ordered = append(ordered, credentials[:index]...)
	return append(ordered, credentials[index+1:]...)
}

func pooledCredentialSite(siteType string) bool {
	if isGrokSite(siteType) {
		return true
	}
	item, ok := sitepkg.LookupPluginSiteType(siteType)
	return ok && item.Enabled && item.Pool != nil
}

func grokAffinityPool(ctx context.Context, candidate routeengine.Candidate, candidates []grokCredentialCandidate) []grokCredentialCandidate {
	affinity, ok := affinityCredentialFor(ctx, candidate)
	if !ok || !affinity.Forced {
		return candidates
	}
	for _, item := range candidates {
		if item.Credential.Credential.ID == affinity.CredentialID {
			return []grokCredentialCandidate{item}
		}
	}
	return candidates
}
