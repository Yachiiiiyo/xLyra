package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"xlyra/server/internal/auth"
	"xlyra/server/internal/catalog"
	"xlyra/server/internal/inflight"
	"xlyra/server/internal/ratelimit"
	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func (h Handler) ChatCompletions(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, chatCompletionsEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) Responses(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, responsesEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) Messages(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, anthropicMessagesEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) ImagesGenerations(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, imagesGenerationsEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) ImagesEdits(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, imagesEditsEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) Embeddings(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, embeddingsEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) AudioSpeech(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, audioSpeechEndpointAdapter{}, openAIProtocolResolver{db: h.db})
}

func (h Handler) TypeSafeSystemOne(w http.ResponseWriter, r *http.Request) {
	h.serveEndpoint(w, r, h.typeSafeSystemOneEndpoint(), openAIProtocolResolver{db: h.db})
}

func (h Handler) GeminiGenerateContent(stream bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.serveEndpoint(w, r, geminiGenerateContentEndpointAdapter{stream: stream}, openAIProtocolResolver{db: h.db})
	}
}

func rateLimitTokenCount(result gatewayAttemptResult) int64 {
	return int64(result.promptTokens) + int64(result.completionTokens) + int64(result.audioOutputTokens)
}

func inflightTokenAmount(result gatewayAttemptResult) inflight.TokenAmount {
	return inflight.TokenAmount{
		Total:  rateLimitTokenCount(result),
		Input:  int64(result.promptTokens),
		Output: int64(result.completionTokens),
		Cached: int64(result.cachedPromptTokens),
	}
}

func (h Handler) serveEndpoint(
	w http.ResponseWriter,
	r *http.Request,
	endpoint gatewayEndpointAdapter,
	resolver upstreamProtocolResolver,
) {
	defer inflight.Enter()()

	requestID := middleware.GetReqID(r.Context())
	if requestID == "" {
		requestID = uuid.NewString()
	}
	startedAt := time.Now()

	if h.auth == nil || h.router == nil || h.db == nil {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, uuid.Nil, startedAt, chatFailure{
			status:  http.StatusServiceUnavailable,
			code:    "gateway_unavailable",
			message: "gateway service is not available",
			stage:   "gateway",
		})
		return
	}

	apiKey, ok := auth.APIKeyFromContext(r.Context())
	if !ok {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, uuid.Nil, startedAt, chatFailure{
			status:  http.StatusUnauthorized,
			code:    "unauthorized",
			message: "valid api key is required",
			stage:   "auth",
		})
		return
	}
	r = r.WithContext(WithAPIKeyBillingMultiplier(r.Context(), apiKey.BillingMultiplier))

	request, failure := endpoint.DecodeRequest(r)
	if failure != nil {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, *failure)
		return
	}
	// The gateway pipeline runs once, before mapping and routing, so every
	// retry and failover sends the same transformed payload.
	pipelineCtx, pipelineFailure := h.applyGatewayIngressPipeline(r.Context(), apiKey.ID, &request)
	r = r.WithContext(pipelineCtx)
	if pipelineFailure != nil {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, *pipelineFailure)
		return
	}

	request.OriginalModel = request.RequestedModel
	ctx := withRequestedModel(r.Context(), request.OriginalModel)
	ctx = withReasoningEffort(ctx, reasoningEffortFromPayload(request.Payload))
	ctx = withCredentialSeed(ctx, request)
	r = r.WithContext(ctx)
	originalModel := request.RequestedModel
	mappingRule, hasMapping := h.resolveModelMapping(apiKey, request.RequestedModel)
	softFallbackTarget := ""
	if hasMapping {
		if mappingRule.Mode == store.APIKeyModelRuleModeSoft {
			softFallbackTarget = mappingRule.Target
		} else {
			request.RequestedModel = mappingRule.Target
			ctx = withModelMapping(ctx, originalModel, mappingRule.Target, store.APIKeyModelRuleModeHard)
			r = r.WithContext(ctx)
		}
	}

	imageIntent := codexImageIntentForRequest(request)
	bridge, bridgeSkipReason := bridgeContextForRequest(apiKey, request, imageIntent)
	if bridge != nil {
		defer bridge.Close()
	}
	if h.logger != nil && codexPayloadHasImageGenerationTool(request.Payload) {
		if bridge != nil {
			h.logger.InfoContext(ctx, "image bridge gate open", "scope", "gateway", "request_id", requestID, "bridge_model", bridge.cfg.Model, "max_calls", bridge.cfg.MaxCalls)
		} else {
			h.logger.InfoContext(ctx, "image bridge gate closed", "scope", "gateway", "request_id", requestID, "reason", bridgeSkipReason)
		}
	}

	affinity := h.newRequestAffinity(ctx, apiKey.ID, request, startedAt)
	features := h.ruleFeatures(request, startedAt)
	setup := h.setupRoute(ctx, apiKey.ID, endpoint, request, imageIntent, bridge != nil, affinity, features)
	if setup.failure != nil && softFallbackTarget != "" {
		fallbackCtx := withModelMapping(ctx, originalModel, softFallbackTarget, store.APIKeyModelRuleModeSoft)
		fallbackRequest := request
		fallbackRequest.RequestedModel = softFallbackTarget
		fallbackIntent := codexImageIntentForRequest(fallbackRequest)
		fallbackSetup := h.setupRoute(fallbackCtx, apiKey.ID, endpoint, fallbackRequest, fallbackIntent, bridge != nil, affinity, features)
		ctx = fallbackCtx
		r = r.WithContext(ctx)
		request = fallbackRequest
		imageIntent = fallbackIntent
		setup = fallbackSetup
		softFallbackTarget = ""
		if h.logger != nil {
			h.logger.InfoContext(ctx, "soft model mapping fallback engaged at planning", "scope", "gateway", "request_id", requestID, "original_model", originalModel, "fallback_model", request.RequestedModel, "fallback_ok", setup.failure == nil)
		}
	}
	if setup.failure != nil {
		if setup.noRoute != nil {
			h.writeNoRouteFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, request, *setup.noRoute)
			return
		}
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, *setup.failure)
		return
	}
	access := setup.access
	plan := setup.plan
	ctx = withRoutePick(ctx, plan.Pick)
	ctx = withRouteGroup(ctx, plan.Group, append([]routeengine.Candidate{plan.Selected}, plan.Failover...))
	ctx = withRouteRule(ctx, plan.Rule)
	ctx = withRouteAffinity(ctx, plan.Affinity)
	r = r.WithContext(ctx)

	reservation, limitErr, limitAcquireErr := h.acquireRateLimit(ctx, apiKey.ID, endpoint, request, startedAt)
	if limitAcquireErr != nil {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, chatFailure{
			status:         http.StatusInternalServerError,
			code:           "rate_limit_unavailable",
			message:        "failed to check rate limit",
			requestedModel: request.RequestedModel,
			stream:         request.Stream,
			stage:          "rate_limit",
		})
		return
	}
	if limitErr != nil {
		h.writeRateLimitFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, request, *limitErr)
		return
	}
	if plan.Group == nil {
		ctx = h.withCacheObservation(ctx, apiKey.ID, plan.CanonicalModel.ID, request)
		ctx = h.withCacheShadowAffinity(ctx, apiKey.ID, plan.CanonicalModel.ID, request, plan, resolver)
	}
	r = r.WithContext(ctx)
	actualRateLimitTokens := int64(0)
	if reservation != nil {
		ctx = withRateLimitMetadata(ctx, reservation.Metadata(0))
		settlementCtx := ctx
		defer func() {
			h.settleRateLimit(settlementCtx, reservation, actualRateLimitTokens)
		}()
	}
	var streamSession *downstreamSSESession
	if requestUsesDownstreamSSE(request) {
		streamCtx, cancelStream := context.WithCancel(ctx)
		streamSession = newDownstreamSSESession(streamCtx, w, request.DownstreamPath, cancelStream)
		defer cancelStream()
		defer streamSession.Close()
		ctx = streamCtx
		r = r.WithContext(ctx)
		w = streamSession
	}

	inflight.Start(inflight.Request{
		RequestID:     requestID,
		APIKeyID:      apiKey.ID.String(),
		APIKeyName:    apiKey.Name,
		ModelKey:      plan.CanonicalModel.ModelKey,
		ModelProvider: plan.CanonicalModel.Provider,
		Stream:        request.Stream,
	})
	flowPhase := inflight.PhaseFailed
	defer func() {
		inflight.Finish(requestID, flowPhase)
	}()

	attempts := append([]routeengine.Candidate{plan.Selected}, plan.Failover...)
	failoverDeadline := startedAt.Add(gatewayFailoverBudget(request))

	adoptPlan := func(nextCtx context.Context, next routeSetup) {
		ctx = nextCtx
		access = next.access
		plan = next.plan
		ctx = withRoutePick(ctx, plan.Pick)
		ctx = withRouteGroup(ctx, plan.Group, append([]routeengine.Candidate{plan.Selected}, plan.Failover...))
		ctx = withRouteRule(ctx, plan.Rule)
		ctx = withRouteAffinity(ctx, plan.Affinity)
		if plan.Group == nil {
			ctx = h.withCacheObservation(ctx, apiKey.ID, plan.CanonicalModel.ID, request)
			ctx = h.withCacheShadowAffinity(ctx, apiKey.ID, plan.CanonicalModel.ID, request, plan, resolver)
		}
		r = r.WithContext(ctx)
		attempts = append([]routeengine.Candidate{plan.Selected}, plan.Failover...)
		inflight.SetModel(requestID, plan.CanonicalModel.ModelKey, plan.CanonicalModel.Provider)
	}

	engageSoftFallback := func() bool {
		if softFallbackTarget == "" {
			return false
		}
		target := softFallbackTarget
		softFallbackTarget = ""
		fallbackCtx := withModelMapping(ctx, originalModel, target, store.APIKeyModelRuleModeSoft)
		fallbackRequest := request
		fallbackRequest.RequestedModel = target
		fallbackIntent := codexImageIntentForRequest(fallbackRequest)
		fallbackSetup := h.setupRoute(fallbackCtx, apiKey.ID, endpoint, fallbackRequest, fallbackIntent, bridge != nil, affinity, features)
		if fallbackSetup.failure != nil {
			if h.logger != nil {
				h.logger.InfoContext(ctx, "soft model mapping fallback unavailable", "scope", "gateway", "request_id", requestID, "original_model", originalModel, "fallback_model", target, "reason", fallbackSetup.failure.code)
			}
			return false
		}
		request = fallbackRequest
		imageIntent = fallbackIntent
		adoptPlan(fallbackCtx, fallbackSetup)
		if h.logger != nil {
			h.logger.InfoContext(ctx, "soft model mapping fallback engaged after upstream failures", "scope", "gateway", "request_id", requestID, "original_model", originalModel, "fallback_model", target)
		}
		return true
	}

	var lastFailure *gatewayAttemptResult
	var retainedRateLimitFailure *gatewayAttemptResult
	var skips chatCandidateSkips
	made, replans, firstRound := 0, 0, true
	skipOnReplan := map[uuid.UUID]bool{}
	imageRequest := request.DownstreamPath == gatewayEndpointImagesGenerations || request.DownstreamPath == gatewayEndpointImagesEdits ||
		request.Canonical != nil && request.Canonical.Image != nil
	for {
		skips = chatCandidateSkips{}
		var roundFailure *gatewayAttemptResult
		var failures roundFailures
		var servedSiteModelID uuid.UUID
		retryLead := firstRound
		firstRound = false
		outcome := h.runAttemptLoop(ctx, attemptLoop{
			candidates: attempts,
			deadline:   failoverDeadline,
			made:       made,
			run: func(candidate routeengine.Candidate, index int, number int) candidateRun {
				candidateCtx, candidateRequest := ctx, request
				if candidate.Group != nil {
					canonical := candidate.Group.CanonicalModel
					candidateRequest = isolatedCandidateRequest(request)
					candidateCtx = h.withCacheObservation(ctx, apiKey.ID, canonical.ID, candidateRequest)
					candidateCtx = h.withCacheShadowAffinity(candidateCtx, apiKey.ID, canonical.ID, candidateRequest, planForCanonicalModel(plan, canonical.ID), resolver)
					inflight.SetModel(requestID, canonical.ModelKey, canonical.Provider)
				}
				return h.runChatCandidate(candidateCtx, w, chatCandidateInput{
					requestID:        requestID,
					apiKeyID:         apiKey.ID,
					canonicalModelID: candidate.CanonicalModelID(plan.CanonicalModel.ID),
					request:          candidateRequest,
					imageIntent:      imageIntent,
					reservation:      reservation,
					resolver:         resolver,
					bridge:           bridge,
					failoverDeadline: failoverDeadline,
					attempt:          number,
					hasNext:          index+1 < len(attempts),
				}, candidate, &skips)
			},
			retryDelay: func(candidate routeengine.Candidate, result gatewayAttemptResult, index int) (time.Duration, bool) {
				if !retryLead || index != 0 {
					return 0, false
				}
				return inPlaceRetryDelayFor(candidate, result, imageRequest, failoverDeadline)
			},
			settle: func(candidate routeengine.Candidate, result gatewayAttemptResult, _ int) attemptStep {
				if result.success {
					servedSiteModelID = candidate.Model.SiteModelID
					return attemptAccept
				}
				roundFailure = &result
				retainedRateLimitFailure = retainUpstreamRateLimitFailure(retainedRateLimitFailure, result)
				failures.add(candidate, result, imageRequest)
				if requestRejected(candidate, result) || replayUnsafe(result, imageRequest) {
					skipOnReplan[candidate.Model.SiteModelID] = true
				}
				return attemptNext
			},
		})
		made = outcome.made
		if roundFailure != nil && (lastFailure == nil || roundFailure.errorType != "upstream_credential_unavailable") {
			lastFailure = roundFailure
		}
		if outcome.end == attemptsServed {
			// Settle only the attempt actually served to the client; tokens from
			// failed attempts retried via failover must not be added on top.
			actualRateLimitTokens = rateLimitTokenCount(outcome.result)
			inflight.AddTokens(requestID, inflightTokenAmount(outcome.result))
			responseID := ""
			if request.DownstreamPath == gatewayEndpointResponses {
				if request.Stream && streamSession != nil {
					responseID = streamSession.responseID()
				} else {
					responseID = bufferedResponseID(outcome.result.body)
				}
			}
			affinity.record(ctx, plan.Group, servedSiteModelID, outcome.result, responseID)
			if !request.Stream {
				copyUpstreamResponse(w, outcome.result)
			}
			flowPhase = inflight.PhaseCompleted
			return
		}
		if outcome.end == attemptsCancelled {
			flowPhase = inflight.PhaseCancelled
			return
		}
		if outcome.end == attemptsResponseStarted {
			return
		}
		if outcome.end == attemptsOverBudget {
			if h.logger != nil {
				h.logger.WarnContext(ctx, "gateway failover budget exhausted", "scope", "gateway", "request_id", requestID, "budget", gatewayFailoverBudget(request), "latency_ms", time.Since(startedAt).Milliseconds())
			}
			break
		}

		canFallBack := lastFailure != nil || skips.any()
		if !failures.onlyRateLimits() && canFallBack && engageSoftFallback() {
			lastFailure = nil
			continue
		}
		if failures.waitable && replans < failoverMaxReplans {
			if wait := failures.replanDelay(replans); fitsFailoverBudget(wait, failoverDeadline) {
				if h.logger != nil {
					h.logger.InfoContext(ctx, "waiting before planning the route again", "scope", "gateway", "request_id", requestID, "wait", wait.String(), "round", replans+1)
				}
				if !h.pause(ctx, wait) {
					flowPhase = inflight.PhaseCancelled
					return
				}
				replans++
				next := h.setupRoute(ctx, apiKey.ID, endpoint, request, imageIntent, bridge != nil, affinity, features)
				if next.failure == nil {
					adoptPlan(ctx, next)
					attempts = slices.DeleteFunc(attempts, func(candidate routeengine.Candidate) bool {
						return skipOnReplan[candidate.Model.SiteModelID]
					})
					continue
				}
				if h.logger != nil {
					h.logger.InfoContext(ctx, "no route left after waiting", "scope", "gateway", "request_id", requestID, "reason", next.failure.code)
				}
			}
		}
		if canFallBack && engageSoftFallback() {
			lastFailure = nil
			continue
		}
		break
	}

	lastFailure = preferredFinalGatewayFailure(lastFailure, retainedRateLimitFailure)
	if lastFailure == nil && len(skips.grokIncompatible) > 0 {
		message := "no available upstream route candidate can preserve parameters: " + strings.Join(skips.grokIncompatible, ", ")
		if bridge != nil && bridge.FailAll("upstream_parameter_not_supported", message) {
			return
		}
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, chatFailure{
			status:         http.StatusUnprocessableEntity,
			code:           "upstream_parameter_not_supported",
			message:        message,
			requestedModel: access.ModelKey,
			stream:         request.Stream,
			stage:          "route_plan",
		})
		return
	}
	if bridge != nil && bridge.FailAll("upstream_failed", "all upstream route candidates failed") {
		return
	}

	if lastFailure == nil && skips.protocolResolve != nil && !skips.imageUnsupported {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, chatFailure{
			status:         http.StatusBadGateway,
			code:           "protocol_resolution_failed",
			message:        skips.protocolResolve.Error(),
			requestedModel: access.ModelKey,
			stream:         request.Stream,
			stage:          "protocol_resolve",
		})
		return
	}

	if lastFailure == nil && skips.imageUnsupported {
		h.writeChatFailure(w, r, endpoint.DownstreamPath(), requestID, apiKey.ID, startedAt, chatFailure{
			status:         http.StatusBadRequest,
			code:           "image_generation_not_supported",
			message:        "no available upstream route candidate supports image generation",
			requestedModel: access.ModelKey,
			stream:         request.Stream,
			stage:          "route_plan",
		})
		return
	}
	if lastFailure != nil && upstreamModelUnavailableFailure(*lastFailure) {
		if h.logger != nil {
			h.logger.WarnContext(r.Context(), "all upstream candidates rejected the requested model", "scope", "gateway", "endpoint", endpoint.DownstreamPath(), "request_id", requestID, "status_code", http.StatusBadGateway, "error_code", "upstream_failed", "latency_ms", time.Since(startedAt).Milliseconds())
		}
		h.writeGatewayError(w, r, http.StatusBadGateway, "upstream_failed", "all upstream route candidates failed")
		return
	}
	if lastFailure != nil && len(lastFailure.body) > 0 && lastFailure.statusCode >= 400 {
		writeUpstreamFailure(w, *lastFailure, requestID)
		return
	}

	h.logger.WarnContext(r.Context(), "gateway request failed without upstream response", "scope", "gateway", "endpoint", endpoint.DownstreamPath(), "request_id", requestID, "status_code", http.StatusBadGateway, "error_code", "upstream_failed", "latency_ms", time.Since(startedAt).Milliseconds())
	h.writeGatewayError(w, r, http.StatusBadGateway, "upstream_failed", "all upstream route candidates failed")
}

type chatCandidateInput struct {
	requestID        string
	apiKeyID         uuid.UUID
	canonicalModelID uuid.UUID
	request          gatewayRequest
	imageIntent      codexImageGenerationIntent
	reservation      *ratelimit.Reservation
	resolver         upstreamProtocolResolver
	bridge           *bridgeContext
	failoverDeadline time.Time
	attempt          int
	hasNext          bool
}

type chatCandidateSkips struct {
	imageUnsupported bool
	grokIncompatible []string
	protocolResolve  error
}

func (s chatCandidateSkips) any() bool {
	return s.imageUnsupported || len(s.grokIncompatible) > 0 || s.protocolResolve != nil
}

func (h Handler) runChatCandidate(
	ctx context.Context,
	w http.ResponseWriter,
	input chatCandidateInput,
	candidate routeengine.Candidate,
	skips *chatCandidateSkips,
) candidateRun {
	request := input.request
	bridge := input.bridge
	passed := candidateRun{passed: true}
	forwardBridged := func() candidateRun {
		return candidateRun{result: h.forwardBridgedResponses(ctx, w, input.requestID, input.attempt, input.apiKeyID, input.canonicalModelID, candidate, request, input.reservation, input.resolver, bridge)}
	}

	if isGrokSite(candidate.Site.SiteType) {
		if incompatible := grokIncompatibleRequestParams(request); len(incompatible) > 0 {
			skips.grokIncompatible = appendUniqueStrings(skips.grokIncompatible, incompatible...)
			return passed
		}
	}
	if bridge != nil {
		bridgeProtocol, bridgeResolveErr := input.resolver.Resolve(ctx, request, candidate)
		if grokProtocol, ok := bridgeProtocol.(*grokResponsesProtocolAdapter); bridgeResolveErr == nil && ok {
			if incompatible := grokProtocol.incompatibleRequestParams(request); len(incompatible) > 0 {
				skips.grokIncompatible = appendUniqueStrings(skips.grokIncompatible, incompatible...)
				return passed
			}
		}
		if bridgeResolveErr == nil && candidateRequiresImageBridge(candidate, bridgeProtocol) {
			return forwardBridged()
		}
	}

	attemptRequest, imagePolicyOK := requestForCodexImagePolicy(request, candidate, input.imageIntent)
	if !imagePolicyOK {
		skips.imageUnsupported = true
		return passed
	}
	protocol, resolveErr := input.resolver.Resolve(ctx, attemptRequest, candidate)
	if resolveErr != nil {
		// One candidate that cannot speak the requested protocol must not
		// fail the request while other candidates can still serve it.
		skips.protocolResolve = resolveErr
		if h.logger != nil {
			h.logger.WarnContext(ctx, "gateway candidate skipped: protocol resolution failed", "scope", "gateway", "request_id", input.requestID, "site", candidate.Site.Slug, "error", resolveErr)
		}
		return passed
	}
	if grokProtocol, ok := protocol.(*grokResponsesProtocolAdapter); ok {
		if incompatible := grokProtocol.incompatibleRequestParams(attemptRequest); len(incompatible) > 0 {
			skips.grokIncompatible = appendUniqueStrings(skips.grokIncompatible, incompatible...)
			return passed
		}
	}

	history := &thinkingHistory{}
	forward := func() gatewayAttemptResult {
		forwardCtx := withThinkingHistory(withFirstOutputPlan(withFailoverDeadline(withCredentialProtocolResolver(ctx, input.resolver), input.failoverDeadline), input.hasNext), history)
		return h.forwardGatewayRequest(forwardCtx, w, input.requestID, input.attempt, input.apiKeyID, input.canonicalModelID, candidate, attemptRequest, input.reservation, protocol)
	}
	result := forward()
	if canRetryWithoutThinking(ctx, history, result, input.failoverDeadline) {
		if h.logger != nil {
			h.logger.InfoContext(ctx, "upstream rejected the thinking history, retrying without it", "scope", "gateway", "request_id", input.requestID, "site", candidate.Site.Slug, "model", candidate.Model.UpstreamName, "upstream_status", result.upstreamStatusCode)
		}
		history.strip = true
		result = forward()
	}
	if bridge != nil && result.errorType != "downstream_client_cancelled" && bridgeRescueEligible(result) {
		h.logger.InfoContext(ctx, "image bridge rescue after upstream image rejection", "scope", "gateway", "request_id", input.requestID, "site", candidate.Site.Slug, "upstream_status", result.upstreamStatusCode)
		return forwardBridged()
	}
	return candidateRun{result: result, countAbandon: true}
}

func upstreamModelUnavailableFailure(result gatewayAttemptResult) bool {
	if result.upstreamStatusCode == http.StatusNotFound || result.statusCode == http.StatusNotFound {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(result.upstreamErrorCode))
	message := strings.ToLower(strings.TrimSpace(result.errorMessage))
	return strings.Contains(code, "model_not_found") || strings.Contains(code, "model-not-found") ||
		(strings.Contains(message, "model") && strings.Contains(message, "not found"))
}

func retainUpstreamRateLimitFailure(retained *gatewayAttemptResult, result gatewayAttemptResult) *gatewayAttemptResult {
	if result.upstreamStatusCode != http.StatusTooManyRequests && result.statusCode != http.StatusTooManyRequests {
		return retained
	}
	copied := result
	return &copied
}

func preferredFinalGatewayFailure(lastFailure *gatewayAttemptResult, retainedRateLimitFailure *gatewayAttemptResult) *gatewayAttemptResult {
	if retainedRateLimitFailure != nil && (lastFailure == nil || lastFailure.errorType == "upstream_credential_unavailable") {
		return retainedRateLimitFailure
	}
	return lastFailure
}

func planForCanonicalModel(plan routeengine.SelectionPlan, canonicalModelID uuid.UUID) routeengine.SelectionPlan {
	result := routeengine.SelectionPlan{Pick: plan.Pick}
	for _, candidate := range append([]routeengine.Candidate{plan.Selected}, plan.Failover...) {
		if candidate.CanonicalModelID(uuid.Nil) != canonicalModelID {
			continue
		}
		if result.Selected.Group == nil {
			result.CanonicalModel = candidate.Group.CanonicalModel
			result.Selected = candidate
			continue
		}
		result.Failover = append(result.Failover, candidate)
	}
	return result
}

func (h Handler) resolveModelMapping(apiKey store.APIKey, requestedModel string) (store.APIKeyModelRule, bool) {
	rule, ok := matchModelRule(apiKey.ModelRules(), requestedModel)
	if !ok {
		return store.APIKeyModelRule{}, false
	}
	if catalog.NormalizeModelKey(rule.Target) == catalog.NormalizeModelKey(requestedModel) {
		return store.APIKeyModelRule{}, false
	}
	return rule, true
}

type routeSetup struct {
	access  auth.APIKeyRouteAccess
	plan    routeengine.SelectionPlan
	failure *chatFailure
	noRoute *routeAccessForNoRoute
}

func (h Handler) setupRoute(
	ctx context.Context,
	apiKeyID uuid.UUID,
	endpoint gatewayEndpointAdapter,
	request gatewayRequest,
	imageIntent codexImageGenerationIntent,
	bridged bool,
	affinity *requestAffinity,
	features func() routeengine.RuleFeatures,
) routeSetup {
	access, err := h.auth.ResolveAPIKeyRouteAccess(ctx, apiKeyID, request.RequestedModel)
	if err != nil {
		if errors.Is(err, auth.ErrModelNotAllowed) {
			return routeSetup{failure: &chatFailure{
				status:         http.StatusForbidden,
				code:           "model_not_allowed",
				message:        "api key is not allowed to access this model",
				requestedModel: request.RequestedModel,
				stream:         request.Stream,
				stage:          "authz",
			}}
		}
		if errors.Is(err, auth.ErrSiteNotAllowed) {
			return routeSetup{failure: &chatFailure{
				status:         http.StatusForbidden,
				code:           "site_not_allowed",
				message:        "api key is not allowed to access any site",
				requestedModel: request.RequestedModel,
				stream:         request.Stream,
				stage:          "authz",
			}}
		}
		return routeSetup{failure: &chatFailure{
			status:         http.StatusBadRequest,
			code:           "invalid_model",
			message:        err.Error(),
			requestedModel: request.RequestedModel,
			stream:         request.Stream,
			stage:          "authz",
		}}
	}

	endpointType := endpoint.RouteEndpointType()
	if request.Canonical != nil && request.Canonical.Image != nil {
		endpointType = "gemini-image"
	}
	groupID, failoverLimit := uuid.Nil, 3
	if access.RouteGroup != nil {
		groupID, failoverLimit = access.RouteGroup.ID, 0
	}
	plan, err := h.router.Plan(ctx, routeengine.CandidateQuery{
		ModelKey:            access.ModelKey,
		GroupID:             groupID,
		EndpointType:        endpointType,
		ImageGeneration:     imageIntent == codexImageIntentExplicit && !bridged,
		AllowedSiteIDs:      access.AllowedSiteIDs,
		AllowedSiteModelIDs: access.AllowedSiteModelIDs,
		FailoverLimit:       failoverLimit,
		Spread:              true,
		SpreadSeed:          routeAffinitySeed(request),
		Affinity:            affinity.input(ctx, access.RouteGroup),
		Features:            features,
	})
	if err != nil {
		if errors.Is(err, routeengine.ErrNoRouteCandidates) {
			if imageIntent == codexImageIntentExplicit {
				return routeSetup{failure: &chatFailure{
					status:         http.StatusBadRequest,
					code:           "image_generation_not_supported",
					message:        "no available upstream route candidate supports image generation",
					requestedModel: access.ModelKey,
					stream:         request.Stream,
					stage:          "route_plan",
				}}
			}
			allowedSiteModelIDs := access.AllowedSiteModelIDs
			if access.RouteGroup != nil {
				if ids, idsErr := h.router.GroupSiteModelIDs(ctx, groupID); idsErr == nil {
					allowedSiteModelIDs = ids
				}
			}
			return routeSetup{
				failure: &chatFailure{
					status:         http.StatusServiceUnavailable,
					code:           "no_route_candidates",
					message:        "no available upstream route candidates",
					requestedModel: access.ModelKey,
					stream:         request.Stream,
					stage:          "route_plan",
				},
				noRoute: &routeAccessForNoRoute{
					ModelKey:            access.ModelKey,
					AllowedSiteIDs:      access.AllowedSiteIDs,
					AllowedSiteModelIDs: allowedSiteModelIDs,
					Group:               access.RouteGroup,
				},
			}
		}
		return routeSetup{failure: &chatFailure{
			status:         http.StatusBadGateway,
			code:           "route_selection_failed",
			message:        err.Error(),
			requestedModel: access.ModelKey,
			stream:         request.Stream,
			stage:          "route_plan",
		}}
	}

	return routeSetup{access: access, plan: plan}
}
