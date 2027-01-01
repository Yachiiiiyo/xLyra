package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/adapter"
	"xlyra/server/internal/inflight"
	"xlyra/server/internal/ratelimit"
	routeengine "xlyra/server/internal/router"
	sitepkg "xlyra/server/internal/site"
	"xlyra/server/internal/store"
	"xlyra/server/internal/upstream"
)

type gatewayAttemptResult struct {
	upstreamResponseModel      string
	attempt                    int
	statusCode                 int
	upstreamStatusCode         int
	contentType                string
	body                       []byte
	failureResponse            any
	success                    bool
	errorType                  string
	errorMessage               string
	latencyMS                  int64
	upstreamLatencyMS          int64
	upstreamConnectionReused   bool
	upstreamConnectionObserved bool
	firstByteLatencyMS         int64
	upstreamSentAt             time.Time
	firstOutputDuration        time.Duration
	promptTokens               int
	completionTokens           int
	cachedPromptTokens         int
	cacheWriteTokens           int
	cacheCreationInputTokens   int
	cacheCreation5mInputTokens int
	cacheCreation1hInputTokens int
	cacheWriteCost             *float64
	imageCount                 int
	audioOutputTokens          int
	webSearchRequests          int
	estimatedCost              *float64
	baseEstimatedCost          *float64
	currency                   string
	pricingGroup               string
	pricing                    selectedPricing
	serviceTier                string
	billingMode                string
	costMultiplier             float64
	multiplierReason           string
	stream                     bool
	streamCompleted            bool
	streamReceivedDone         bool
	streamEndReason            string
	responseStarted            bool
	preOutputEventsBuffered    int
	preOutputFailureDeferred   bool
	preOutputCommitEventType   string
	downstreamPath             string
	upstreamPath               string
	upstreamProtocol           string
	upstreamURL                string
	upstreamErrorCode          string
	streamErrorDetail          string
	credentialID               uuid.UUID
	cacheDomain                string
	credentialName             string
	credentialMasked           string
	credentialMeta             store.JSON
	credentialPriority         float64
	credentialCostMultiplier   float64
	apiKeyBillingMultiplier    float64
	credentialAttempt          int
	credentialTotal            int
	cooldownReason             string
	cooldownScope              string
	cooldownDuration           time.Duration
	cooldownDefaulted          bool
	cooldownMetadata           map[string]any
	retryAfterSeconds          int64
	rateLimit                  *ratelimit.Reservation
	diagnostic                 bool
	requestLogID               uuid.UUID
	credentialDecision         credentialFailoverDecision
	credentialDecisionSet      bool
	upstreamFailure            upstream.Failure
	cooldownSettled            bool
}

type credentialProtocolResolverContextKey struct{}

// gatewayEndpointAttemptKey carries the zero-based gateway retry of one
// credential. The plugin account resolver reads it to pick the next declared
// gateway. It is not a credential failover index.
type gatewayEndpointAttemptKey struct{}

func withCredentialProtocolResolver(ctx context.Context, resolver upstreamProtocolResolver) context.Context {
	return context.WithValue(ctx, credentialProtocolResolverContextKey{}, resolver)
}

func credentialProtocolResolverFromContext(ctx context.Context) upstreamProtocolResolver {
	resolver, _ := ctx.Value(credentialProtocolResolverContextKey{}).(upstreamProtocolResolver)
	return resolver
}

func (h Handler) forwardGatewayRequest(
	ctx context.Context,
	w http.ResponseWriter,
	requestID string,
	attempt int,
	apiKeyID uuid.UUID,
	canonicalModelID uuid.UUID,
	candidate routeengine.Candidate,
	request gatewayRequest,
	rateLimit *ratelimit.Reservation,
	protocol gatewayProtocolAdapter,
) gatewayAttemptResult {
	ctx = withRequestedModel(ctx, nonEmptyString(request.OriginalModel, request.RequestedModel))
	inflight.RouteRequest(requestID, inflight.Route{
		SiteID:   candidate.Site.ID.String(),
		SiteName: candidate.Site.Name,
		SiteType: candidate.Site.SiteType,
		Attempt:  attempt,
	})
	credentials, err := h.gatewayCredentials(ctx, candidate)
	var grokCandidates []grokCredentialCandidate
	if err == nil && isGrokSite(candidate.Site.SiteType) {
		states, stateErr := store.NewSiteAPIKeyStateRepository(h.db.DB()).ListBySite(ctx, candidate.Site.ID)
		if stateErr != nil {
			err = stateErr
		} else {
			grokCandidates = grokCredentialCandidates(credentials, states)
			if len(grokCandidates) == 0 {
				err = gorm.ErrRecordNotFound
			} else {
				credentials = make([]store.GatewayCredential, 0, len(grokCandidates))
				for _, item := range grokCandidates {
					credentials = append(credentials, item.Credential)
				}
			}
		}
	}
	if err == nil {
		credentials, err = h.preparePluginAccountCredentials(ctx, candidate, credentials)
	}
	if err == nil {
		credentials = preferAffinityCredential(ctx, candidate, credentials)
	}
	if err != nil {
		startedAt := time.Now()
		result := gatewayAttemptResult{
			attempt:                 attempt,
			currency:                "USD",
			stream:                  request.Stream,
			downstreamPath:          request.DownstreamPath,
			upstreamPath:            request.DownstreamPath,
			upstreamProtocol:        protocol.ProtocolName(),
			rateLimit:               rateLimit,
			diagnostic:              request.Diagnostic,
			apiKeyBillingMultiplier: apiKeyBillingMultiplierFromContext(ctx),
		}
		result.statusCode = http.StatusBadGateway
		result.errorType = "upstream_credential_unavailable"
		result.errorMessage = err.Error()
		result.cooldownSettled = candidate.RestrictsCredentials()
		result.latencyMS = time.Since(startedAt).Milliseconds()
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, nil)
		return result
	}

	if len(credentials) > maxCredentialAttemptsPerSite {
		credentials = credentials[:maxCredentialAttemptsPerSite]
	}

	var lastResult gatewayAttemptResult
	var heldForbidden []gatewayAttemptResult
	credentialAccepted := false
	defer func() {
		if len(heldForbidden) > 1 && !credentialAccepted {
			return
		}
		for _, held := range heldForbidden {
			h.cooldownAfterFailure(ctx, candidate, held)
		}
	}()
	everyCredentialForbidden := func(result gatewayAttemptResult, decision credentialFailoverDecision) bool {
		if len(heldForbidden) == 0 || decision.ShouldTryNextCredential || !forbiddenCredentialFailure(candidate, result) {
			return false
		}
		heldForbidden = nil
		if h.logger != nil {
			h.logger.InfoContext(ctx, "no credential was allowed, treating the request as rejected", "scope", "gateway", "request_id", requestID, "site_id", candidate.Site.ID, "model", candidate.Model.UpstreamName)
		}
		return true
	}
	coolBeforeNextCredential := func(result gatewayAttemptResult) gatewayAttemptResult {
		if request.Diagnostic || result.statusCode == http.StatusNotFound || failureVerdictFor(candidate, result).Scope == verdictScopeSiteModel {
			return result
		}
		if forbiddenCredentialFailure(candidate, result) {
			heldForbidden = append(heldForbidden, result)
		} else {
			h.cooldownAfterFailure(ctx, candidate, result)
		}
		result.cooldownSettled = true
		return result
	}
credentialLoop:
	for credentialIndex, selectedCredential := range credentials {
		if credentialIndex > 0 && (ctx.Err() != nil || failoverBudgetExhausted(ctx)) {
			// Walking a long key list must not outlive the request's failover
			// budget; hand the last failure back so the caller can decide.
			break
		}
		var releaseCredentialSelection func()
		if isGrokSite(candidate.Site.SiteType) {
			selector := h.credentialSelector
			if selector == nil {
				selector = newCredentialWindowSelector(time.Minute)
			}
			pool := grokCandidates
			if credentialIndex == 0 {
				pool = grokAffinityPool(ctx, candidate, grokCandidates)
			}
			selected, release, ok := selector.selectCredential(pool)
			if !ok {
				break
			}
			selectedCredential = selected.Credential
			releaseCredentialSelection = release
			for index := range grokCandidates {
				if grokCandidates[index].Credential.Credential.ID == selectedCredential.Credential.ID {
					grokCandidates = append(grokCandidates[:index], grokCandidates[index+1:]...)
					break
				}
			}
			defer releaseCredentialSelection()
		}
		if resolver := credentialProtocolResolverFromContext(ctx); resolver != nil && len(selectedCredential.SupportedEndpointTypes) > 0 {
			keyCandidate := candidate
			keyCandidate.Model.SupportedEndpointTypes = append([]string(nil), selectedCredential.SupportedEndpointTypes...)
			resolved, resolveErr := resolver.Resolve(ctx, request, keyCandidate)
			if resolveErr != nil {
				continue
			}
			protocol = resolved
		}
		if len(selectedCredential.SupportedEndpointTypes) > 0 && !credentialSupportsAdapter(selectedCredential.SupportedEndpointTypes, protocol) {
			continue
		}
		// gatewayAttempt walks a region's declared gateways for this one
		// credential. The first pass always runs. A later pass runs only when the
		// previous pass failed on the connection, timed out, or got a 5xx, and the
		// resolver reported more than one gateway. Credential failover is unchanged.
		credentialCtx := ctx
		for gatewayAttempt := 0; ; gatewayAttempt++ {
			ctx := credentialCtx
			if gatewayAttempt > 0 {
				ctx = context.WithValue(credentialCtx, gatewayEndpointAttemptKey{}, gatewayAttempt)
			}
			startedAt := time.Now()
			result := gatewayAttemptResult{
				attempt:                  attempt,
				currency:                 "USD",
				stream:                   request.Stream,
				downstreamPath:           request.DownstreamPath,
				upstreamProtocol:         protocol.ProtocolName(),
				credentialID:             selectedCredential.Credential.ID,
				cacheDomain:              store.SiteCredentialCacheDomain(selectedCredential.Credential),
				credentialName:           store.SiteCredentialDisplayName(selectedCredential.Credential, selectedCredential.State),
				credentialMasked:         selectedCredential.Credential.MaskedSecret,
				credentialMeta:           selectedCredential.Credential.Meta,
				credentialPriority:       store.SiteCredentialRoutingPriority(selectedCredential.Credential),
				credentialCostMultiplier: store.SiteCredentialUpstreamCostMultiplier(selectedCredential.Credential),
				apiKeyBillingMultiplier:  apiKeyBillingMultiplierFromContext(ctx),
				credentialAttempt:        credentialIndex + 1,
				credentialTotal:          len(credentials),
				rateLimit:                rateLimit,
				diagnostic:               request.Diagnostic,
			}
			nextCredentialAvailable := credentialIndex < len(credentials)-1
			recordCredentialAttempt := func(result gatewayAttemptResult, upstreamResponse any, shouldTryNextCredential bool) gatewayAttemptResult {
				decision := credentialFailoverDecisionForAction(nextCredentialAvailable, shouldTryNextCredential)
				result.credentialDecision = decision
				result.credentialDecisionSet = true
				result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, upstreamResponse)
				h.logGatewayCredentialDecision(ctx, requestID, candidate, request, result, decision)
				return result
			}
			if h.logger != nil {
				h.logger.DebugContext(ctx, "gateway credential attempt started",
					"scope", "gateway",
					"request_id", requestID,
					"attempt", attempt,
					"site_id", candidate.Site.ID,
					"site_name", candidate.Site.Name,
					"model", candidate.Model.UpstreamName,
					"downstream_path", request.DownstreamPath,
					"upstream_protocol", protocol.ProtocolName(),
					"credential_attempt", result.credentialAttempt,
					"credential_total", result.credentialTotal,
				)
			}

			selectedPricing := h.gatewayPricing(ctx, candidate, selectedCredential.GroupName.String)
			result.currency = selectedPricing.Currency
			result.pricingGroup = selectedPricing.GroupName
			result.pricing = selectedPricing

			upstreamKey, err := h.credentials.Decrypt(selectedCredential.Credential.EncryptedSecret)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_credential_decrypt_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, true)
				lastResult = result
				if result.credentialDecision.ShouldTryNextCredential {
					if releaseCredentialSelection != nil {
						releaseCredentialSelection()
					}
					continue credentialLoop
				}
				return result
			}
			accountID := gatewayCredentialMetaString(selectedCredential.Credential, "account_id")
			// upstreamBaseURL is the site's base URL. A credential resolver may
			// override it with the account's own upstream address.
			upstreamBaseURL := candidate.Site.BaseURL
			var headerVars map[string]string
			gatewayEndpoints := 1
			if resolver := credentialResolverFor(candidate.Site.SiteType, selectedCredential.Credential.CredentialType); resolver != nil {
				resolved, failure := resolver.Resolve(ctx, h, candidate, selectedCredential, upstreamKey, accountID)
				if failure != nil {
					if failure.MarkReauth {
						h.markAccountCredentialReauthRequired(ctx, selectedCredential.Credential, failure.Err.Error())
					}
					result.statusCode = http.StatusBadGateway
					result.errorType = failure.ErrorType
					result.errorMessage = failure.Err.Error()
					result.latencyMS = time.Since(startedAt).Milliseconds()
					result = recordCredentialAttempt(result, nil, failure.TryNextCredential)
					if !failure.TryNextCredential {
						return result
					}
					lastResult = result
					if result.credentialDecision.ShouldTryNextCredential {
						if releaseCredentialSelection != nil {
							releaseCredentialSelection()
						}
						continue credentialLoop
					}
					return result
				}
				upstreamKey = resolved.Key
				accountID = resolved.AccountID
				if resolved.BaseURL != "" {
					upstreamBaseURL = resolved.BaseURL
				}
				headerVars = resolved.HeaderVars
				if resolved.GatewayEndpoints > 1 {
					gatewayEndpoints = resolved.GatewayEndpoints
				}
			}
			if store.IsAPIKeyCredentialType(selectedCredential.Credential.CredentialType) && strings.TrimSpace(upstreamKey) == "" && !sitepkg.AllowsEmptyAPIKey(candidate.Site.SiteType) {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_credential_unavailable"
				result.errorMessage = "api key is empty"
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, true)
				lastResult = result
				if result.credentialDecision.ShouldTryNextCredential {
					if releaseCredentialSelection != nil {
						releaseCredentialSelection()
					}
					continue credentialLoop
				}
				return result
			}

			payload, err := buildGatewayUpstreamPayload(protocol, request, candidate)
			if err != nil {
				result.statusCode = http.StatusBadRequest
				result.contentType = "application/json"
				result.body = gatewayRequestFailureBody("request_encode_failed", err.Error(), requestID)
				result.errorType = "request_encode_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			payload, err = applyProviderRewrite(ctx, candidate, protocol, payload)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "plugin_rewrite_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			payload = applyThinkingHistory(ctx, payload)
			sanitizeDSMLInRequestPayload(payload)
			result = applyRequestBillingMetadata(result, payload, request.Payload, candidate)
			if validationErr := validatePayloadParams(payload, protocol.ProtocolName(), candidate); validationErr != nil {
				result.statusCode = http.StatusBadRequest
				result.errorType = "request_param_validation_failed"
				result.errorMessage = validationErr.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			upstreamStream := request.Stream
			if value, ok := payload["stream"].(bool); ok && value {
				upstreamStream = true
			}
			if format, ok := payload["stream_format"].(string); ok && strings.EqualFold(strings.TrimSpace(format), "sse") {
				upstreamStream = true
			}
			upstreamProfileRequest := upstreamClientProfileRequest{
				Stream:             upstreamStream,
				ImageGeneration:    isCodexImageGenerationRequest(candidate, request, payload) || (isGrokSite(candidate.Site.SiteType) && request.DownstreamPath == gatewayEndpointImagesGenerations),
				ClaudeCode:         isClaudeCodeSite(candidate.Site.SiteType),
				DisableCompression: isOpenCodeZenSite(candidate),
			}

			upstreamClient, siteConfig, requestHeaders, err := h.upstreamClientForSite(ctx, candidate.Site.ID, upstreamProfileRequest, candidate)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_client_unavailable"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			var googleEndpointCfg adapter.GoogleEndpointConfig
			if isGoogleSite(candidate.Site.SiteType) {
				var prepErr error
				upstreamKey, googleEndpointCfg, prepErr = prepareGoogleUpstream(ctx, upstreamClient, siteConfig, protocol, upstreamKey)
				if prepErr != nil {
					result.statusCode = http.StatusBadGateway
					result.errorType = "google_oauth_token_failed"
					result.errorMessage = prepErr.Error()
					result.latencyMS = time.Since(startedAt).Milliseconds()
					result = recordCredentialAttempt(result, nil, true)
					lastResult = result
					if result.credentialDecision.ShouldTryNextCredential {
						if releaseCredentialSelection != nil {
							releaseCredentialSelection()
						}
						continue credentialLoop
					}
					return result
				}
			}
			ctx = withFirstOutputTimeout(ctx, streamFirstOutputTimeout(
				routeGroupGatewayConfig(siteConfig, candidate),
				firstOutputPlanFromContext(ctx),
				upstreamStream,
				upstreamProfileRequest.ImageGeneration || firstOutputExemptEndpoint(request.DownstreamPath),
			))
			claudeCodeSessionID := applyGatewayClientImpersonationPayloadForAccount(payload, siteConfig, protocol, request, candidate, accountID)
			body, contentType, err := buildUpstreamRequestBody(protocol, request, payload)
			if err != nil {
				result.statusCode = http.StatusBadRequest
				result.errorType = "request_encode_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}

			endpoint := protocol.UpstreamPath(upstreamBaseURL)
			result.upstreamPath = endpointPath(endpoint)
			result.upstreamURL = endpoint
			req, err := newUpstreamHTTPRequest(ctx, protocol, endpoint, body)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_request_build_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			applyUpstreamAuth(req, protocol, upstreamKey)
			req.Header.Set("Content-Type", contentType)
			if pluginTransportProfile(candidate, siteConfig) != "bun" {
				setUpstreamAccept(req, upstreamStream)
			}
			if isCodexSite(candidate.Site.SiteType) {
				applyCodexGatewayHeaders(req, accountID, upstreamStream)
			}
			if isGoogleSite(candidate.Site.SiteType) {
				applyGoogleGatewayHeadersForConfig(req, upstreamKey, googleEndpointCfg)
			}
			if headerAdapter, ok := protocol.(gatewayProtocolHeaderAdapter); ok {
				headerAdapter.ApplyUpstreamHeaders(req, upstreamKey, accountID, upstreamStream)
			}
			applyDownstreamPassthroughHeaders(req, request, candidate)
			applyGatewayClientImpersonationHeaders(req, siteConfig, protocol, request, candidate, claudeCodeSessionID)
			for k, v := range requestHeaders {
				req.Header.Set(k, v)
			}
			if isGrokSite(candidate.Site.SiteType) {
				applyGrokGatewayHeaders(req, upstreamKey, candidate.Model.UpstreamName)
			}
			if isClaudeCodeSite(candidate.Site.SiteType) {
				applyClaudeCodeOAuthGatewayHeaders(req, upstreamKey)
			}
			if isOpenCodeZenSite(candidate) {
				applyOpenCodeGoGatewayHeaders(req, request, upstreamKey, siteConfig != nil && gatewayConfigBool(siteConfig.ImpersonateOpencodeClient))
			}
			modelMeta := candidate.Model.PluginMeta
			if len(selectedCredential.ModelPluginMeta) > 0 {
				modelMeta = selectedCredential.ModelPluginMeta
			}
			if err := applyPluginRequestHeaders(req, candidate, request, headerVars, upstreamKey, upstreamBaseURL, candidate.Model.UpstreamName, modelMeta, h.cacheObservationKey); err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "plugin_header_template_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}
			body, err = applyPluginSignChain(ctx, req, candidate, request, protocol, body, upstreamKey, headerVars, modelMeta, h.cacheObservationKey)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_sign_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, true)
				lastResult = result
				if result.credentialDecision.ShouldTryNextCredential {
					if releaseCredentialSelection != nil {
						releaseCredentialSelection()
					}
					continue credentialLoop
				}
				return result
			}
			if err := signUpstreamRequest(req, protocol, body, upstreamKey); err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_sign_failed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}

			upstreamURL := ""
			if req.URL != nil {
				upstreamURL = req.URL.String()
			}
			upstreamClient, err = pluginUpstreamClient(candidate.Site.SiteType, upstreamURL, upstreamClient)
			if err != nil {
				result.statusCode = http.StatusBadGateway
				result.errorType = "upstream_host_not_allowed"
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, false)
				return result
			}

			releaseConcurrency, err := h.acquireUpstreamConcurrencyWithFailover(ctx, candidate, selectedCredential.Credential.ID, siteConfig, nextCredentialAvailable)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					result.statusCode = transportFailureStatusCode(err)
					result.errorType = transportErrorType(err)
				} else if errors.Is(err, context.DeadlineExceeded) {
					result.statusCode = http.StatusServiceUnavailable
					result.errorType = "upstream_concurrency_wait_timeout"
				} else {
					result.statusCode = http.StatusServiceUnavailable
					result.errorType = "upstream_concurrency_acquire_failed"
					if errors.Is(err, errSiteConcurrencyLimited) {
						result.errorType = "site_concurrency_limited"
					}
					if errors.Is(err, errModelConcurrencyLimited) {
						result.errorType = "model_concurrency_limited"
					}
					if errors.Is(err, errCredentialConcurrencyLimited) {
						result.errorType = "credential_concurrency_limited"
					}
				}
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, errors.Is(err, errCredentialConcurrencyLimited))
				if result.credentialDecision.ShouldTryNextCredential {
					if releaseCredentialSelection != nil {
						releaseCredentialSelection()
					}
					lastResult = result
					continue credentialLoop
				}
				return result
			}

			upstreamStartedAt := time.Now()
			result.upstreamSentAt = upstreamStartedAt
			connectionReused := false
			connectionObserved := false
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) {
					connectionObserved = true
					connectionReused = info.Reused
				},
			}))
			var resp *http.Response
			resp, err = upstreamClient.Do(req)
			result.upstreamLatencyMS = time.Since(upstreamStartedAt).Milliseconds()
			result.upstreamConnectionObserved = connectionObserved
			result.upstreamConnectionReused = connectionReused
			if err != nil {
				releaseConcurrency()
				result.statusCode = transportFailureStatusCode(err)
				result.errorType = transportErrorType(err)
				result.errorMessage = err.Error()
				result.latencyMS = time.Since(startedAt).Milliseconds()
				result = recordCredentialAttempt(result, nil, accountPoolCredentialFailover(selectedCredential.Credential.CredentialType))
				if releaseCredentialSelection != nil {
					releaseCredentialSelection()
				}
				if gatewayEndpointRetry(result, gatewayAttempt, gatewayEndpoints) {
					lastResult = result
					continue
				}
				if result.credentialDecision.ShouldTryNextCredential {
					lastResult = result
					continue credentialLoop
				}
				return result
			}
			result.statusCode = resp.StatusCode
			result.upstreamStatusCode = resp.StatusCode
			result.contentType = resp.Header.Get("Content-Type")
			inflight.MarkResponding(requestID)
			applyCandidateStream(resp, protocol, candidate)

			if request.Stream {
				result = h.handleStreamResponse(ctx, w, requestID, apiKeyID, canonicalModelID, candidate, protocol, resp, result, startedAt)
				if result.success && !request.Diagnostic {
					h.router.RecordFirstOutput(candidate.Model.SiteModelID, result.firstOutputDuration)
				}
				h.markAccountPoolAuthFailure(ctx, candidate.Site.SiteType, selectedCredential.Credential, result)
				if !request.Diagnostic {
					h.markCredentialModelUnavailableAfterNotFound(ctx, candidate, selectedCredential.Credential, result)
				}
				releaseConcurrency()
				if releaseCredentialSelection != nil {
					releaseCredentialSelection()
				}
				decision := credentialFailoverDecisionForResult(result, credentialIndex < len(credentials)-1)
				credentialAccepted = result.success || result.responseStarted
				rejected := everyCredentialForbidden(result, decision)
				if rejected {
					result.cooldownSettled = true
				}
				h.logGatewayCredentialDecision(ctx, requestID, candidate, request, result, decision)
				if rejected {
					return result
				}
				if gatewayEndpointRetry(result, gatewayAttempt, gatewayEndpoints) {
					lastResult = result
					continue
				}
				if decision.ShouldTryNextCredential && ctx.Err() == nil {
					lastResult = coolBeforeNextCredential(result)
					continue credentialLoop
				}
				return result
			}

			result = h.handleBufferedResponse(ctx, requestID, apiKeyID, canonicalModelID, candidate, protocol, resp, result, startedAt)
			h.markAccountPoolAuthFailure(ctx, candidate.Site.SiteType, selectedCredential.Credential, result)
			if !request.Diagnostic {
				h.markCredentialModelUnavailableAfterNotFound(ctx, candidate, selectedCredential.Credential, result)
			}
			releaseConcurrency()
			if releaseCredentialSelection != nil {
				releaseCredentialSelection()
			}
			if result.success {
				credentialAccepted = true
				h.logGatewayCredentialDecision(ctx, requestID, candidate, request, result, credentialFailoverDecisionForResult(result, credentialIndex < len(credentials)-1))
				return result
			}
			decision := credentialFailoverDecisionForResult(result, credentialIndex < len(credentials)-1)
			rejected := everyCredentialForbidden(result, decision)
			if rejected {
				result.cooldownSettled = true
			}
			h.logGatewayCredentialDecision(ctx, requestID, candidate, request, result, decision)
			if rejected {
				return result
			}
			lastResult = result
			if gatewayEndpointRetry(result, gatewayAttempt, gatewayEndpoints) {
				continue
			}
			if !decision.ShouldTryNextCredential || ctx.Err() != nil {
				return result
			}
			lastResult = coolBeforeNextCredential(result)
			break
		}
	}

	return lastResult
}

func credentialSupportsAdapter(endpointTypes []string, protocol gatewayProtocolAdapter) bool {
	if codex, ok := protocol.(codexProtocolAdapter); ok && codex.downstreamImages {
		return containsEndpointType(endpointTypes, upstreamEndpointTypeOpenAIImage)
	}
	if capabilities, ok := protocol.(gatewayProtocolCredentialCapabilities); ok {
		for _, endpointType := range capabilities.CredentialEndpointTypes() {
			if containsEndpointType(endpointTypes, endpointType) {
				return true
			}
		}
		return false
	}
	return credentialSupportsProtocol(endpointTypes, protocol.ProtocolName())
}

func credentialSupportsProtocol(endpointTypes []string, protocol string) bool {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	var accepted string
	switch {
	case strings.HasPrefix(protocol, "openai_chat"):
		accepted = "openai"
	case strings.HasPrefix(protocol, "openai_responses"), strings.HasPrefix(protocol, "codex_responses"):
		accepted = "openai-response"
	case strings.HasPrefix(protocol, "openai_images"):
		accepted = "openai-image"
	case strings.HasPrefix(protocol, "openai_embeddings"):
		accepted = "openai-embedding"
	case strings.HasPrefix(protocol, "openai_audio_speech"), strings.HasPrefix(protocol, "mimo_audio_speech"):
		accepted = "openai-audio-speech"
	case strings.HasPrefix(protocol, "anthropic_messages"):
		accepted = "anthropic-messages"
	case strings.HasPrefix(protocol, "google_"):
		accepted = "google-gemini"
	}
	if accepted != "" {
		for _, endpointType := range endpointTypes {
			if strings.EqualFold(strings.TrimSpace(endpointType), accepted) {
				return true
			}
		}
		return false
	}
	for _, endpointType := range endpointTypes {
		value := strings.ToLower(strings.TrimSpace(endpointType))
		switch protocol {
		case "openai_chat", "openai-chat", "openai":
			if value == "openai" {
				return true
			}
		case "openai_responses", "openai-responses", "responses":
			if value == "openai-response" {
				return true
			}
		case "anthropic_messages", "anthropic-messages", "messages":
			if value == "anthropic-messages" {
				return true
			}
		case "google_gemini", "google-gemini", "gemini":
			if value == "google-gemini" {
				return true
			}
		default:
			if value == protocol {
				return true
			}
		}
	}
	return false
}

func buildUpstreamRequestBody(protocol gatewayProtocolAdapter, request gatewayRequest, payload map[string]any) ([]byte, string, error) {
	if bodyAdapter, ok := protocol.(gatewayProtocolBodyAdapter); ok {
		body, contentType, err := bodyAdapter.BuildUpstreamBody(request, payload)
		if strings.TrimSpace(contentType) == "" {
			contentType = "application/json"
		}
		return body, contentType, err
	}
	body, err := json.Marshal(payload)
	return body, "application/json", err
}

func (h Handler) handleBufferedResponse(
	ctx context.Context,
	requestID string,
	apiKeyID uuid.UUID,
	canonicalModelID uuid.UUID,
	candidate routeengine.Candidate,
	protocol gatewayProtocolAdapter,
	resp *http.Response,
	result gatewayAttemptResult,
	startedAt time.Time,
) gatewayAttemptResult {
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	result.statusCode = resp.StatusCode
	result.upstreamStatusCode = resp.StatusCode
	result.latencyMS = time.Since(startedAt).Milliseconds()
	contentType := resp.Header.Get("Content-Type")
	result.contentType = contentType
	var responseBody []byte
	var readErr error
	modelCapture := streamCaptureState{}
	bufferedBody := bufio.NewReaderSize(resp.Body, 64*1024)
	if !protocolUsesRawBufferedResponse(protocol) && shouldBufferAsResponsesStream(contentType, bufferedBody) {
		responseBody, readErr = readBufferedResponsesStreamBodyObserved(bufferedBody, &modelCapture)
	} else {
		readLimit := int64(16 << 20)
		if protocolUsesRawBufferedResponse(protocol) {
			readLimit = audioSpeechMaxBytes
		}
		responseBody, readErr = readResponseBodyWithLimit(bufferedBody, readLimit)
	}
	result.upstreamResponseModel = nonEmptyString(upstreamResponseModel(responseBody), modelCapture.responseModel)
	if readErr != nil {
		var semanticFailure *upstreamSemanticFailure
		if errors.As(readErr, &semanticFailure) {
			return h.finishBufferedSemanticFailure(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, semanticFailure)
		}
		result.success = false
		if errors.Is(readErr, errUpstreamStreamStatus) {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_status"
		} else if errors.Is(readErr, errUpstreamStreamMalformed) {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_malformed"
		} else {
			result.errorType = "upstream_response_read_failed"
		}
		result.errorMessage = readErr.Error()
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, nil)
		return result
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if semanticFailure, ok := semanticFailureFromJSON(responseBody); ok {
			return h.finishBufferedSemanticFailure(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, semanticFailure)
		}
	}

	transformed, transformErr := protocol.TransformBufferedResponse(resp.StatusCode, resp.Header, responseBody)
	if transformErr != nil {
		result.statusCode = http.StatusBadGateway
		result.errorType = "upstream_response_transform_failed"
		result.errorMessage = transformErr.Error()
		result.failureResponse = diagnosticFailureResponse(responseBody)
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, upstreamResponseForMetadata(false, responseBody))
		return result
	}
	result.body = transformed.Body
	result.contentType = transformed.ContentType
	result.statusCode = transformed.StatusCode
	result.success = transformed.StatusCode >= 200 && transformed.StatusCode < 300
	if result.success {
		result.body = sanitizeDSMLInBufferedResponse(result.body, result.contentType)
	}
	// Restoring follows usage parsing, so billing counts what the upstream saw.
	result.body = restoreTokensInBufferedResponse(ctx, result.body, result.contentType)
	if result.success {
		result.promptTokens = transformed.Usage.PromptTokens
		result.completionTokens = transformed.Usage.CompletionTokens
		result.cachedPromptTokens = transformed.Usage.CachedPromptTokens
		result.cacheWriteTokens = transformed.Usage.CacheWriteTokens
		result.cacheCreationInputTokens = transformed.Usage.CacheCreationInputTokens
		result.cacheCreation5mInputTokens = transformed.Usage.CacheCreation5mInputTokens
		result.cacheCreation1hInputTokens = transformed.Usage.CacheCreation1hInputTokens
		result.imageCount = transformed.Usage.ImageCount
		result.audioOutputTokens = transformed.Usage.AudioOutputTokens
		result.webSearchRequests = transformed.Usage.WebSearchRequests
		result.pricing = applyLongContextPricing(transformed.Usage, result.pricing)
		result.estimatedCost = estimateCost(transformed.Usage, result.pricing)
		result = applyEstimatedCostBillingAdjustment(result)
		result.cacheWriteCost = cacheWriteCostForAttempt(transformed.Usage, result)
	} else {
		result.errorType = "upstream_http_error"
		result.errorMessage = fmt.Sprintf("upstream returned HTTP %d", transformed.StatusCode)
		result = applyRetryAfterHeader(result, resp.Header)
		result = classifyGatewayUpstreamErrorWithTimeZone(candidate, result, responseBody, time.Now(), h.timeZone)
		result.failureResponse = diagnosticFailureResponse(responseBody)
		h.markOAuthConnectionUnavailableOnAuthFailure(ctx, candidate, result)
		if transformed.UpstreamBilled {
			result.imageCount = transformed.Usage.ImageCount
			result.pricing = applyLongContextPricing(transformed.Usage, result.pricing)
			result.estimatedCost = estimateCost(transformed.Usage, result.pricing)
			result = applyEstimatedCostBillingAdjustment(result)
			result.cacheWriteCost = cacheWriteCostForAttempt(transformed.Usage, result)
		}
	}

	result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, upstreamResponseForMetadata(result.success, responseBody))
	return result
}

func (h Handler) finishBufferedSemanticFailure(
	ctx context.Context,
	requestID string,
	apiKeyID uuid.UUID,
	canonicalModelID uuid.UUID,
	candidate routeengine.Candidate,
	result gatewayAttemptResult,
	failure *upstreamSemanticFailure,
) gatewayAttemptResult {
	result.statusCode = http.StatusBadGateway
	if failure != nil && failure.Status >= 400 {
		result.upstreamStatusCode = failure.Status
	}
	result.contentType = "application/json"
	result.errorType = "upstream_response_failed"
	result.errorMessage = failure.Error()
	result.upstreamErrorCode = failure.Code
	result.body = restoreTokensInBufferedResponse(ctx, failure.Body, result.contentType)
	result.failureResponse = diagnosticFailureResponse(failure.Body)
	result = classifyGatewayUpstreamErrorWithTimeZone(candidate, result, failure.Body, time.Now(), h.timeZone)
	h.markOAuthConnectionUnavailableOnAuthFailure(ctx, candidate, result)
	result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, upstreamResponseForMetadata(false, failure.Body))
	return result
}

func (h Handler) handleStreamResponse(
	ctx context.Context,
	w http.ResponseWriter,
	requestID string,
	apiKeyID uuid.UUID,
	canonicalModelID uuid.UUID,
	candidate routeengine.Candidate,
	protocol gatewayProtocolAdapter,
	resp *http.Response,
	result gatewayAttemptResult,
	startedAt time.Time,
) gatewayAttemptResult {
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	result.statusCode = resp.StatusCode
	result.upstreamStatusCode = resp.StatusCode
	result.contentType = resp.Header.Get("Content-Type")
	result.latencyMS = time.Since(startedAt).Milliseconds()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		responseBody, readErr := readResponseBodyWithLimit(resp.Body, 16<<20)
		if readErr != nil {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_response_read_failed"
			result.errorMessage = readErr.Error()
			result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, nil)
			return result
		}
		result.body = restoreTokensInBufferedResponse(ctx, responseBody, result.contentType)
		result.upstreamResponseModel = upstreamResponseModel(responseBody)
		result.errorType = "upstream_http_error"
		result.errorMessage = fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)
		result = applyRetryAfterHeader(result, resp.Header)
		result = classifyGatewayUpstreamErrorWithTimeZone(candidate, result, responseBody, time.Now(), h.timeZone)
		result.failureResponse = diagnosticFailureResponse(responseBody)
		h.markOAuthConnectionUnavailableOnAuthFailure(ctx, candidate, result)
		if isGrokSite(candidate.Site.SiteType) && result.downstreamPath == gatewayEndpointImagesGenerations && grokUpstreamCharged(responseBody) {
			result.imageCount = 1
			result.estimatedCost = estimateCost(gatewayUsage{ImageCount: 1}, result.pricing)
			result = applyEstimatedCostBillingAdjustment(result)
		}
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, upstreamResponseForMetadata(false, responseBody))
		return result
	}

	proxyWriter := w
	proxyCtx := ctx
	var firstOutput *firstOutputWatchdog
	if timeout := firstOutputTimeoutFromContext(ctx); timeout > 0 {
		firstOutput = newFirstOutputWatchdog(w, resp.Body, timeout)
		if h.activeStreamTimeout > 0 {
			firstOutput.activeTimeout = h.activeStreamTimeout
		}
		proxyWriter = firstOutput.writer
		proxyCtx = withUpstreamActivity(ctx, firstOutput.markActivity)
		defer firstOutput.Stop()
	}
	capture, responseStarted, proxyErr := protocol.ProxyStream(proxyCtx, proxyWriter, resp, startedAt, candidate)
	if firstOutput != nil {
		firstOutput.Stop()
		if at := firstOutput.FirstOutputAt(); !at.IsZero() && !result.upstreamSentAt.IsZero() {
			result.firstOutputDuration = at.Sub(result.upstreamSentAt)
		}
	}
	result.upstreamResponseModel = capture.responseModel
	if proxyErr != nil && streamCompletedAfterReadError(capture, proxyErr) {
		proxyErr = nil
		capture.endReason = "done"
		capture.streamCompleted = true
		capture.sawDone = true
	}
	result.responseStarted = responseStarted
	if responseStarted {
		if writer, ok := w.(downstreamSSELifecycleWriter); ok {
			writer.FinishSSE()
		}
	}
	result.firstByteLatencyMS = capture.firstByteLatency
	result.streamCompleted = capture.streamCompleted
	result.streamReceivedDone = capture.sawDone
	result.streamEndReason = capture.endReason
	result.preOutputEventsBuffered = capture.preOutputEventsBuffered
	result.preOutputFailureDeferred = capture.preOutputFailureDeferred
	result.preOutputCommitEventType = capture.preOutputCommitEventType
	result.streamErrorDetail = capture.errorDetail
	if failure, ok := semanticFailureFromJSON([]byte(capture.errorDetail)); ok {
		result.upstreamErrorCode = failure.Code
	}
	streamUsage := capture.usage
	if capture.webSearchRequests > streamUsage.WebSearchRequests {
		streamUsage.WebSearchRequests = capture.webSearchRequests
	}
	result = applyStreamUsage(result, streamUsage)
	result.latencyMS = time.Since(startedAt).Milliseconds()
	if !responseStarted && firstOutput != nil && firstOutput.TimedOut() && ctx.Err() == nil {
		result.statusCode = http.StatusBadGateway
		result.errorType = upstreamFirstOutputTimeoutErrorType
		result.errorMessage = fmt.Sprintf("upstream produced no output within %s", firstOutput.Timeout())
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
		return result
	}
	if !responseStarted && capture.semanticFailure == nil && proxyErr != nil {
		var semanticFailure *upstreamSemanticFailure
		if errors.As(proxyErr, &semanticFailure) {
			capture.semanticFailure = semanticFailure
		}
	}
	if !responseStarted && capture.semanticFailure != nil {
		return h.finishStreamSemanticFailure(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, capture)
	}

	if proxyErr != nil {
		var stateCommitErr *responsesWebSocketStateCommitError
		var clientWriteErr *responsesWebSocketClientWriteError
		if errors.Is(proxyErr, errResponsesPreOutputTooLarge) {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_preoutput_too_large"
			result.errorMessage = proxyErr.Error()
		} else if errors.As(proxyErr, &stateCommitErr) {
			result.statusCode = http.StatusRequestEntityTooLarge
			result.errorType = "websocket_state_too_large"
			result.errorMessage = proxyErr.Error()
			result = applyStreamUsage(result, stateCommitErr.usage)
		} else if errors.As(proxyErr, &clientWriteErr) {
			if responseStarted {
				result.statusCode = 499
			}
			result.errorType = "downstream_client_cancelled"
			result.errorMessage = proxyErr.Error()
			if clientWriteErr.usage != (gatewayUsage{}) {
				result = applyStreamUsage(result, clientWriteErr.usage)
			}
		} else if errors.Is(proxyErr, errUpstreamStreamStatus) {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_status"
			result.errorMessage = proxyErr.Error()
		} else if errors.Is(proxyErr, errUpstreamStreamMalformed) {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_malformed"
			result.errorMessage = proxyErr.Error()
		} else if streamSucceeded(capture) {
			result.success = true
		} else if capture.endReason == "upstream_stream_error" || capture.endReason == "tool_call_arguments_invalid_json" {
			if !responseStarted && capture.endReason == "upstream_stream_error" {
				result.statusCode = http.StatusBadGateway
			}
			result.errorType = streamErrorTypeFromEndReason(capture.endReason)
			result.errorMessage = streamErrorMessageFromEndReason(capture.endReason)
		} else {
			if responseStarted {
				result.statusCode = 499
			}
			result.errorType = "upstream_stream_failed"
			if errors.Is(proxyErr, context.Canceled) || errors.Is(proxyErr, context.DeadlineExceeded) {
				result.errorType = "downstream_client_cancelled"
			}
			result.errorMessage = proxyErr.Error()
		}
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
		return result
	}

	if !responseStarted {
		if capture.endReason == "upstream_stream_error" {
			result.statusCode = http.StatusBadGateway
			result.errorType = "upstream_stream_error"
			result.errorMessage = streamErrorMessageFromEndReason(capture.endReason)
			result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
			return result
		}
		result.errorType = "upstream_stream_empty"
		result.errorMessage = "upstream stream returned without any data"
		result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
		return result
	}

	if streamSucceeded(capture) {
		result.success = true
	} else {
		result.errorType = streamErrorTypeFromEndReason(capture.endReason)
		result.errorMessage = streamErrorMessageFromEndReason(capture.endReason)
	}
	result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
	return result
}

func (h Handler) finishStreamSemanticFailure(
	ctx context.Context,
	requestID string,
	apiKeyID uuid.UUID,
	canonicalModelID uuid.UUID,
	candidate routeengine.Candidate,
	result gatewayAttemptResult,
	capture streamCaptureState,
) gatewayAttemptResult {
	failure := capture.semanticFailure
	responseBody := semanticFailureResponseBody(failure)
	classificationBody := semanticFailureClassificationBody(failure)
	result.statusCode = http.StatusBadGateway
	if failure != nil && failure.Status >= 400 {
		result.upstreamStatusCode = failure.Status
	}
	result.contentType = "application/json"
	result.errorType = "upstream_response_failed"
	result.errorMessage = failure.Error()
	if failure != nil {
		result.upstreamErrorCode = failure.Code
	}
	result.body = restoreTokensInBufferedResponse(ctx, responseBody, result.contentType)
	result.failureResponse = diagnosticFailureResponse(failure.Body)
	result = classifyGatewayUpstreamErrorWithTimeZone(candidate, result, classificationBody, time.Now(), h.timeZone)
	h.markOAuthConnectionUnavailableOnAuthFailure(ctx, candidate, result)
	result.requestLogID = h.recordAttempt(ctx, requestID, apiKeyID, canonicalModelID, candidate, result, streamMetadataEnvelope(capture))
	return result
}

func (h Handler) logGatewayCredentialDecision(ctx context.Context, requestID string, candidate routeengine.Candidate, request gatewayRequest, result gatewayAttemptResult, decision credentialFailoverDecision) {
	if h.logger == nil {
		return
	}
	level := slog.LevelDebug
	if !result.success {
		level = slog.LevelInfo
	}
	h.logger.Log(ctx, level, "gateway credential failover decision",
		"scope", "gateway",
		"request_id", requestID,
		"attempt", result.attempt,
		"site_id", candidate.Site.ID,
		"site_name", candidate.Site.Name,
		"model", candidate.Model.UpstreamName,
		"downstream_path", request.DownstreamPath,
		"upstream_protocol", result.upstreamProtocol,
		"credential_attempt", result.credentialAttempt,
		"credential_total", result.credentialTotal,
		"status_code", result.statusCode,
		"upstream_status_code", result.upstreamStatusCode,
		"error_type", result.errorType,
		"upstream_error_code", result.upstreamErrorCode,
		"response_started", result.responseStarted,
		"first_byte_latency_ms", result.firstByteLatencyMS,
		"stream_end_reason", result.streamEndReason,
		"stream_error_detail_present", strings.TrimSpace(result.streamErrorDetail) != "",
		"stream_completed", result.streamCompleted,
		"received_done_event", result.streamReceivedDone,
		"pre_output_events_buffered", result.preOutputEventsBuffered,
		"pre_output_commit_event", result.preOutputCommitEventType,
		"pre_output_failure_deferred", result.preOutputFailureDeferred,
		"next_credential_available", decision.NextCredentialAvailable,
		"should_try_next_credential", decision.ShouldTryNextCredential,
		"failover_action", decision.Action,
	)
}

func streamCompletedAfterReadError(capture streamCaptureState, err error) bool {
	if err == nil || capture.endReason != "upstream_stream_read_failed" {
		return false
	}
	return capture.streamCompleted || capture.sawDone
}

func applyStreamUsage(result gatewayAttemptResult, usage gatewayUsage) gatewayAttemptResult {
	result.promptTokens = usage.PromptTokens
	result.completionTokens = usage.CompletionTokens
	result.cachedPromptTokens = usage.CachedPromptTokens
	result.cacheWriteTokens = usage.CacheWriteTokens
	result.cacheCreationInputTokens = usage.CacheCreationInputTokens
	result.cacheCreation5mInputTokens = usage.CacheCreation5mInputTokens
	result.cacheCreation1hInputTokens = usage.CacheCreation1hInputTokens
	result.imageCount = usage.ImageCount
	result.audioOutputTokens = usage.AudioOutputTokens
	result.webSearchRequests = usage.WebSearchRequests
	result.pricing = applyLongContextPricing(usage, result.pricing)
	result.estimatedCost = estimateCost(usage, result.pricing)
	result = applyEstimatedCostBillingAdjustment(result)
	result.cacheWriteCost = cacheWriteCostForAttempt(usage, result)
	return result
}

func streamSucceeded(capture streamCaptureState) bool {
	switch strings.TrimSpace(capture.endReason) {
	case "upstream_stream_error", "tool_call_arguments_invalid_json", "upstream_stream_incomplete", "upstream_stream_eof", "upstream_stream_read_failed", "upstream_stream_empty":
		return false
	case "response_incomplete":
		return true
	default:
		return capture.streamCompleted
	}
}

func streamErrorTypeFromEndReason(endReason string) string {
	switch strings.TrimSpace(endReason) {
	case "upstream_stream_error", "tool_call_arguments_invalid_json", "upstream_stream_incomplete", "upstream_stream_eof", "upstream_stream_read_failed":
		return strings.TrimSpace(endReason)
	default:
		return "upstream_stream_incomplete"
	}
}

func streamErrorMessageFromEndReason(endReason string) string {
	switch strings.TrimSpace(endReason) {
	case "response_incomplete":
		return "upstream stream ended with response.incomplete"
	case "upstream_stream_error":
		return "upstream stream returned an error event"
	case "tool_call_arguments_invalid_json":
		return "upstream stream returned invalid tool call arguments"
	default:
		return "upstream stream ended before completion"
	}
}

func (h Handler) gatewayCredentials(ctx context.Context, candidate routeengine.Candidate) ([]store.GatewayCredential, error) {
	credentials, err := h.siteModelCredentials(ctx, candidate)
	if err != nil {
		return credentials, err
	}
	if candidate.Group == nil {
		return spreadCredentials(ctx, credentials), nil
	}
	allowed := make([]store.GatewayCredential, 0, len(credentials))
	for _, item := range credentials {
		if candidate.AllowsCredential(item.Credential.ID) {
			allowed = append(allowed, item)
		}
	}
	if len(allowed) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return spreadCredentials(ctx, allowed), nil
}

func (h Handler) siteModelCredentials(ctx context.Context, candidate routeengine.Candidate) ([]store.GatewayCredential, error) {
	repo := store.NewGatewayRepository(h.db.DB())
	credentialRecords, err := repo.ListCredentialsForSiteModelWithEndpointTypes(ctx, candidate.Site.ID, candidate.Model.SiteModelID, candidate.Model.SupportedEndpointTypes)
	if err == nil && len(credentialRecords) > 0 {
		return credentialRecords, nil
	}
	if err != nil {
		return nil, err
	}
	if candidate.Site.SiteType == "newapi" {
		return nil, gorm.ErrRecordNotFound
	}
	hasBindings, err := repo.HasCredentialBindingsForSiteModel(ctx, candidate.Site.ID, candidate.Model.SiteModelID)
	if err != nil {
		return nil, err
	}
	if hasBindings {
		return nil, gorm.ErrRecordNotFound
	}
	return repo.ListFallbackCredentialsForSite(ctx, candidate.Site.ID)
}

func (h Handler) markCredentialModelUnavailableAfterNotFound(ctx context.Context, candidate routeengine.Candidate, credential store.SiteCredential, result gatewayAttemptResult) {
	if result.success || result.statusCode != http.StatusNotFound || credential.ID == uuid.Nil || candidate.Model.SiteModelID == uuid.Nil {
		return
	}
	if err := store.NewSiteAPIKeyModelRepository(h.db.DB()).MarkUnavailable(ctx, credential.ID, candidate.Model.SiteModelID); err != nil {
		h.logger.WarnContext(ctx, "failed to mark credential model unavailable", "site_id", candidate.Site.ID, "site_model_id", candidate.Model.SiteModelID, "credential_id", credential.ID, "error", err)
		return
	}
	h.InvalidateModelsCache()
}

func clonePayload(payload map[string]any) map[string]any {
	cloned := make(map[string]any, len(payload))
	for key, value := range payload {
		cloned[key] = value
	}
	return cloned
}

func readResponseBodyWithLimit(reader io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("upstream response exceeds %d byte limit", limit)
	}
	return body, nil
}

func gatewayRequestFailureBody(code string, message string, requestID string) []byte {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":       code,
			"message":    message,
			"request_id": requestID,
		},
	})
	return body
}

func copyUpstreamResponse(w http.ResponseWriter, result gatewayAttemptResult) {
	writeUpstreamBody(w, result.statusCode, result.contentType, result.body)
}

func writeUpstreamBody(w http.ResponseWriter, status int, contentType string, body []byte) {
	if contentType == "" {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeUpstreamFailure(w http.ResponseWriter, result gatewayAttemptResult, requestID string) {
	if result.retryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(result.retryAfterSeconds, 10))
	}
	if writer, ok := w.(downstreamSSEFailureWriter); ok && writer.WriteSSEFailure(downstreamFailureFromAttempt(result, requestID)) {
		return
	}
	body, contentType := downstreamErrorBody(result, requestID)
	writeUpstreamBody(w, result.statusCode, contentType, body)
}

// downstreamErrorBody keeps JSON error bodies as the upstream sent them. A body
// that is not JSON (a Cloudflare or nginx HTML error page, plain text) is
// replaced by a small JSON error: SDK clients choke on it and it exposes the
// upstream's infrastructure. The raw body stays in the request log.
func downstreamErrorBody(result gatewayAttemptResult, requestID string) ([]byte, string) {
	if len(bytes.TrimSpace(result.body)) == 0 || json.Valid(result.body) {
		return result.body, result.contentType
	}
	failure := downstreamFailureFromAttempt(gatewayAttemptResult{
		statusCode:        result.statusCode,
		errorType:         "upstream_http_error",
		retryAfterSeconds: result.retryAfterSeconds,
	}, requestID)
	return gatewayRequestFailureBody(failure.Code, failure.Message, requestID), "application/json"
}

func downstreamFailureFromAttempt(result gatewayAttemptResult, requestID string) downstreamSSEFailure {
	failure := downstreamSSEFailure{
		Code:              strings.TrimSpace(result.errorType),
		Message:           strings.TrimSpace(result.errorMessage),
		RequestID:         strings.TrimSpace(requestID),
		RetryAfterSeconds: result.retryAfterSeconds,
	}
	var payload map[string]any
	if json.Unmarshal(result.body, &payload) == nil {
		if errorPayload, ok := payload["error"].(map[string]any); ok {
			failure.Code = nonEmptyString(anyString(errorPayload["code"]), anyString(errorPayload["type"]), failure.Code)
			failure.Message = nonEmptyString(anyString(errorPayload["message"]), failure.Message)
			if failure.RetryAfterSeconds <= 0 {
				failure.RetryAfterSeconds = payloadInt64(errorPayload["retry_after_seconds"])
			}
		} else if message, ok := payload["error"].(string); ok {
			failure.Message = nonEmptyString(message, failure.Message)
		} else {
			failure.Code = nonEmptyString(anyString(payload["code"]), failure.Code)
			failure.Message = nonEmptyString(anyString(payload["message"]), failure.Message)
		}
	}
	failure.Code = nonEmptyString(failure.Code, "upstream_http_error")
	failure.Message = nonEmptyString(failure.Message, fmt.Sprintf("upstream returned HTTP %d", result.statusCode))
	return failure
}

func upstreamResponseForMetadata(success bool, body []byte) any {
	if success {
		usage := parseUpstreamResponseUsageForMetadata(body)
		return map[string]any{
			"usage": usage,
		}
	}
	if len(body) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(body, &value); err == nil {
		return value
	}
	text := string(body)
	if len(text) > 4096 {
		text = text[:4096]
	}
	return text
}

func parseUpstreamResponseUsageForMetadata(body []byte) gatewayUsage {
	var root struct {
		Usage map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(body, &root); err != nil || root.Usage == nil {
		return gatewayUsage{}
	}
	if _, ok := root.Usage["cache_read_input_tokens"]; ok {
		return parseAnthropicMessageUsage(body)
	}
	if _, ok := root.Usage["cache_creation_input_tokens"]; ok {
		return parseAnthropicMessageUsage(body)
	}
	if _, ok := root.Usage["input_tokens"]; ok {
		return parseResponsesUsage(body)
	}
	if _, ok := root.Usage["output_tokens"]; ok {
		return parseResponsesUsage(body)
	}
	if _, ok := root.Usage["input_tokens_details"]; ok {
		return parseResponsesUsage(body)
	}
	return parseCompletionUsage(body)
}

func diagnosticFailureResponse(body []byte) any {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return nil
	}
	if len(text) > 4096 {
		return text[:4096]
	}
	return text
}

func streamMetadataEnvelope(capture streamCaptureState) map[string]any {
	return map[string]any{
		"usage":               capture.usage,
		"stream_completed":    capture.streamCompleted,
		"stream_incomplete":   streamEndedIncomplete(capture.streamCompleted, capture.endReason),
		"stream_end_reason":   emptyToNil(capture.endReason),
		"stream_error_detail": emptyToNil(capture.errorDetail),
		"stream_sanitized":    emptySliceToNil(capture.sseRepairs),
		"first_byte_latency":  zeroInt64ToNil(capture.firstByteLatency),
		"received_done_event": capture.sawDone,
		"annotations":         emptySliceToNil(capture.annotations),
	}
}

func truncatedStreamErrorDetail(data string) string {
	detail := strings.TrimSpace(data)
	if len(detail) > 2048 {
		detail = detail[:2048]
	}
	return detail
}

func emptySliceToNil[T any](items []T) any {
	if len(items) == 0 {
		return nil
	}
	return items
}

func applyRetryAfterHeader(result gatewayAttemptResult, headers http.Header) gatewayAttemptResult {
	if result.retryAfterSeconds > 0 || result.upstreamStatusCode != http.StatusTooManyRequests {
		return result
	}
	raw := strings.TrimSpace(headers.Get("Retry-After"))
	if raw == "" {
		return result
	}
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil && seconds > 0 {
		result.retryAfterSeconds = seconds
		return result
	}
	if at, err := http.ParseTime(raw); err == nil {
		if seconds := int64(time.Until(at).Seconds()); seconds > 0 {
			result.retryAfterSeconds = seconds
		}
	}
	return result
}

// gatewayEndpointRetry reports whether this same credential should try the
// next declared gateway. A connection failure, a timeout, or an upstream 5xx
// qualifies. The attempt must not be the last declared gateway. Cancellation
// does not qualify: the caller already stopped the request.
func gatewayEndpointRetry(result gatewayAttemptResult, attempt, endpoints int) bool {
	if endpoints <= 1 || attempt+1 >= endpoints {
		return false
	}
	if result.responseStarted {
		return false
	}
	switch result.errorType {
	case "upstream_timeout", "upstream_transport_error":
		return true
	}
	return result.statusCode >= 500 && result.statusCode <= 599
}

func transportErrorType(err error) string {
	if errors.Is(err, context.Canceled) {
		return "downstream_client_cancelled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "upstream_timeout"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "upstream_timeout"
	}
	return "upstream_transport_error"
}

func transportFailureStatusCode(err error) int {
	if errors.Is(err, context.Canceled) {
		return 499
	}
	return http.StatusBadGateway
}
