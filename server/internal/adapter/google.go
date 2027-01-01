package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"xlyra/server/internal/modelcapabilities"
	"xlyra/server/internal/upstream"
)

const (
	googleSiteType                 = "google_gemini"
	googleDefaultBaseURL           = GoogleAIStudioDefaultBaseURL
	googleUserAgent                = "xLyra/1.0 (Gemini-API)"
	googleMaxListPages             = 20
	googleDefaultProbe             = "gemini-2.5-flash"
	googleVertexProbeConcurrency   = 5
	googleVertexProbePerModelLimit = 10 * time.Second
	googleValidateMaxProbes        = 5
)

type googleProbeOutcome int

const (
	googleProbeAvailable googleProbeOutcome = iota
	googleProbeModelUnavailable
	googleProbeAuthInvalid
	googleProbeTransientError
)

type Google struct {
	client *http.Client
}

func NewGoogle() Google {
	return Google{
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (g Google) SiteTypes() []string {
	return []string{googleSiteType}
}

func (g Google) Capabilities() []Capability {
	return []Capability{
		CapabilityValidateCredential,
		CapabilityListModels,
	}
}

func (g Google) DefaultBaseURL() string {
	return googleDefaultBaseURL
}

func (g Google) ValidateCredentials(ctx context.Context, site SiteConfig, apiKey string) error {
	cfg := GoogleEndpointConfigFromSiteMeta(site.Meta)
	switch cfg.EffectivePlatform() {
	case GooglePlatformVertexExpress:
		return g.validateVertexCountTokens(ctx, site, cfg, apiKey, "")
	case GooglePlatformVertexAI:
		client := httpClientForSite(site, g.client)
		accessToken, projectID, err := ResolveGoogleBearerToken(ctx, client, apiKey)
		if err != nil {
			return err
		}
		if cfg.ProjectID == "" && projectID != "" {
			cfg.ProjectID = projectID
		}
		return g.validateVertexCountTokens(ctx, site, cfg, "", accessToken)
	default:
		_, err := g.listAIStudioModels(ctx, site, cfg, apiKey)
		return err
	}
}

func (g Google) ListModels(ctx context.Context, site SiteConfig, apiKey string) ([]Model, error) {
	cfg := GoogleEndpointConfigFromSiteMeta(site.Meta)
	switch cfg.EffectivePlatform() {
	case GooglePlatformVertexExpress:
		return g.discoverVertexModelsByCountTokens(ctx, site, cfg, apiKey, "")
	case GooglePlatformVertexAI:
		client := httpClientForSite(site, g.client)
		accessToken, projectID, err := ResolveGoogleBearerToken(ctx, client, apiKey)
		if err != nil {
			return nil, err
		}
		if cfg.ProjectID == "" && projectID != "" {
			cfg.ProjectID = projectID
		}
		models, listErr := g.listVertexPublisherModels(ctx, site, cfg, accessToken)
		if listErr == nil && len(models) > 0 {
			return models, nil
		}
		if listErr != nil && upstream.ClassifyError(listErr).StatusCode == http.StatusUnauthorized {
			return nil, listErr
		}
		return g.discoverVertexModelsByCountTokens(ctx, site, cfg, "", accessToken)
	default:
		return g.listAIStudioModels(ctx, site, cfg, apiKey)
	}
}

type googleListedModel struct {
	Name                       string   `json:"name"`
	DisplayName                string   `json:"displayName"`
	Description                string   `json:"description"`
	InputTokenLimit            int      `json:"inputTokenLimit"`
	OutputTokenLimit           int      `json:"outputTokenLimit"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
	Version                    string   `json:"version"`
	VersionID                  string   `json:"versionId"`
}

func (g Google) listAIStudioModels(ctx context.Context, site SiteConfig, cfg GoogleEndpointConfig, apiKey string) ([]Model, error) {
	baseURL := cfg.ResolveListModelsURL(site.BaseURL)
	client := httpClientForSite(site, g.client)
	models := make([]Model, 0)
	seen := map[string]struct{}{}
	pageToken := ""

	for pageIndex := 0; pageIndex < googleMaxListPages; pageIndex++ {
		query := url.Values{}
		query.Set("pageSize", "1000")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		target := appendGoogleQuery(baseURL, query.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, fmt.Errorf("create google models request: %w", err)
		}
		req.Header.Set("x-goog-api-key", strings.TrimSpace(apiKey))
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", googleUserAgent)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("call google models: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read google models: %w", readErr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, upstream.NewHTTPError("google models returned", resp.StatusCode, resp.Header, body)
		}

		var payload struct {
			Models        []googleListedModel `json:"models"`
			NextPageToken string              `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("decode google models: %w", err)
		}
		for _, item := range payload.Models {
			modelID := googleModelID(item.Name)
			if modelID == "" {
				continue
			}
			if _, ok := seen[modelID]; ok {
				continue
			}
			seen[modelID] = struct{}{}
			capabilities := map[string]any{
				"supported_endpoint_types": googleSupportedEndpointTypes(modelID),
				"input_token_limit":        item.InputTokenLimit,
				"output_token_limit":       item.OutputTokenLimit,
				"version":                  item.Version,
				"description":              item.Description,
			}
			models = append(models, Model{
				UpstreamName: modelID,
				DisplayName:  firstNonEmptyString(item.DisplayName, modelID),
				Capabilities: capabilities,
			})
		}
		next := strings.TrimSpace(payload.NextPageToken)
		if next == "" || next == pageToken {
			break
		}
		pageToken = next
	}

	return models, nil
}

func (g Google) listVertexPublisherModels(ctx context.Context, site SiteConfig, cfg GoogleEndpointConfig, bearerToken string) ([]Model, error) {
	baseURL := cfg.ResolveListModelsURL(site.BaseURL)
	if baseURL == "" {
		return nil, ErrModelListingUnsupported
	}
	client := httpClientForSite(site, g.client)
	models := make([]Model, 0)
	seen := map[string]struct{}{}
	pageToken := ""

	for pageIndex := 0; pageIndex < googleMaxListPages; pageIndex++ {
		query := url.Values{}
		query.Set("pageSize", "100")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		target := appendGoogleQuery(baseURL, query.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, fmt.Errorf("create google publisher models request: %w", err)
		}
		if token := strings.TrimSpace(bearerToken); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", googleUserAgent)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("call google publisher models: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read google publisher models: %w", readErr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, upstream.NewHTTPError("google publisher models returned", resp.StatusCode, resp.Header, body)
		}

		var payload struct {
			PublisherModels []googleListedModel `json:"publisherModels"`
			Models          []googleListedModel `json:"models"`
			NextPageToken   string              `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("decode google publisher models: %w", err)
		}
		items := make([]googleListedModel, 0, len(payload.PublisherModels)+len(payload.Models))
		items = append(items, payload.PublisherModels...)
		items = append(items, payload.Models...)
		for _, item := range items {
			modelID := googleModelID(item.Name)
			if modelID == "" || !vertexPublisherModelEligible(modelID, item.SupportedGenerationMethods) {
				continue
			}
			if _, ok := seen[modelID]; ok {
				continue
			}
			seen[modelID] = struct{}{}
			version := firstNonEmptyString(item.Version, item.VersionID)
			capabilities := map[string]any{
				"supported_endpoint_types": googleSupportedEndpointTypes(modelID),
				"input_token_limit":        item.InputTokenLimit,
				"output_token_limit":       item.OutputTokenLimit,
				"version":                  version,
				"description":              item.Description,
			}
			models = append(models, Model{
				UpstreamName: modelID,
				DisplayName:  firstNonEmptyString(item.DisplayName, modelID),
				Capabilities: capabilities,
			})
		}
		next := strings.TrimSpace(payload.NextPageToken)
		if next == "" || next == pageToken {
			break
		}
		pageToken = next
	}

	return models, nil
}

func (g Google) validateVertexCountTokens(ctx context.Context, site SiteConfig, cfg GoogleEndpointConfig, apiKey string, bearerToken string) error {
	candidates := googleCandidateModels(site.Meta)
	limit := len(candidates)
	if limit > googleValidateMaxProbes {
		limit = googleValidateMaxProbes
	}
	client := httpClientForSite(site, g.client)
	var lastTransientErr error
	sawUnavailable := false
	for _, candidate := range candidates[:limit] {
		outcome, err := probeVertexCountTokensModel(ctx, client, site, cfg, candidate.UpstreamName, apiKey, bearerToken)
		switch outcome {
		case googleProbeAvailable:
			return nil
		case googleProbeAuthInvalid:
			return err
		case googleProbeModelUnavailable:
			sawUnavailable = true
		default:
			lastTransientErr = err
		}
	}
	if sawUnavailable && lastTransientErr == nil {
		return nil
	}
	if lastTransientErr != nil {
		return lastTransientErr
	}
	return fmt.Errorf("google countTokens validation failed")
}

func (g Google) discoverVertexModelsByCountTokens(ctx context.Context, site SiteConfig, cfg GoogleEndpointConfig, apiKey string, bearerToken string) ([]Model, error) {
	candidates := googleCandidateModels(site.Meta)
	if len(candidates) == 0 {
		return nil, ErrModelListingUnsupported
	}
	client := httpClientForSite(site, g.client)
	type probeResult struct {
		outcome googleProbeOutcome
		err     error
	}
	results := make([]probeResult, len(candidates))
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var authMu sync.Mutex
	var authErr error

	workers := googleVertexProbeConcurrency
	if workers > len(candidates) {
		workers = len(candidates)
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				if probeCtx.Err() != nil {
					continue
				}
				modelCtx, modelCancel := context.WithTimeout(probeCtx, googleVertexProbePerModelLimit)
				outcome, err := probeVertexCountTokensModel(modelCtx, client, site, cfg, candidates[index].UpstreamName, apiKey, bearerToken)
				modelCancel()
				results[index] = probeResult{outcome: outcome, err: err}
				if outcome == googleProbeAuthInvalid {
					authMu.Lock()
					if authErr == nil {
						authErr = err
						cancel()
					}
					authMu.Unlock()
				}
			}
		}()
	}

	for index := range candidates {
		if probeCtx.Err() != nil {
			break
		}
		select {
		case jobs <- index:
		case <-probeCtx.Done():
		}
	}
	close(jobs)
	wg.Wait()

	if authErr != nil {
		return nil, authErr
	}

	models := make([]Model, 0)
	unavailableCount := 0
	var lastTransientErr error
	for index, res := range results {
		switch res.outcome {
		case googleProbeAvailable:
			candidate := candidates[index]
			models = append(models, Model{
				UpstreamName: candidate.UpstreamName,
				DisplayName:  firstNonEmptyString(candidate.DisplayName, candidate.UpstreamName),
				Capabilities: map[string]any{
					"source":                   "vertex_count_tokens",
					"supported_endpoint_types": googleSupportedEndpointTypes(candidate.UpstreamName),
				},
			})
		case googleProbeModelUnavailable:
			unavailableCount++
		case googleProbeTransientError:
			if res.err != nil {
				lastTransientErr = res.err
			}
		}
	}

	if len(models) > 0 {
		return models, nil
	}
	if unavailableCount > 0 {
		return nil, ErrModelListingUnsupported
	}
	if lastTransientErr != nil {
		return nil, lastTransientErr
	}
	return nil, ErrModelListingUnsupported
}

func probeVertexCountTokensModel(ctx context.Context, client *http.Client, site SiteConfig, cfg GoogleEndpointConfig, modelID string, apiKey string, bearerToken string) (googleProbeOutcome, error) {
	bodyBytes := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	target := cfg.ResolveCountTokensURL(site.BaseURL, modelID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return googleProbeTransientError, fmt.Errorf("create google countTokens request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", googleUserAgent)
	if cfg.UsesBearerAuth() {
		if token := strings.TrimSpace(bearerToken); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	} else {
		if key := strings.TrimSpace(apiKey); key != "" {
			req.Header.Set("x-goog-api-key", key)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return googleProbeTransientError, fmt.Errorf("call google countTokens: %w", err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	outcome := classifyGoogleCountTokensResponse(resp.StatusCode, respBody)
	if outcome == googleProbeAvailable {
		return googleProbeAvailable, nil
	}
	return outcome, upstream.NewHTTPError("google countTokens returned", resp.StatusCode, resp.Header, respBody)
}

func classifyGoogleCountTokensResponse(statusCode int, body []byte) googleProbeOutcome {
	if (statusCode >= 200 && statusCode < 300) || statusCode == http.StatusTooManyRequests {
		return googleProbeAvailable
	}
	if statusCode == http.StatusUnauthorized {
		return googleProbeAuthInvalid
	}
	if statusCode == http.StatusNotFound {
		return googleProbeModelUnavailable
	}
	lower := strings.ToLower(string(body))
	if statusCode == http.StatusBadRequest {
		for _, token := range []string{
			"api_key_invalid",
			"api key not valid",
			"api key expired",
			"invalid_api_key",
			"api_key_http_referrer_blocked",
			"api_key_android_app_blocked",
			"api_key_ios_app_blocked",
			"api_key_ip_address_blocked",
			"invalid authentication",
		} {
			if strings.Contains(lower, token) {
				return googleProbeAuthInvalid
			}
		}
		return googleProbeModelUnavailable
	}
	if statusCode == http.StatusForbidden {
		for _, token := range []string{
			"api_key_service_blocked",
			"api_key_invalid",
			"service_disabled",
			"has not been used in project",
			"billing",
			"invalid api key",
			"unauthenticated",
		} {
			if strings.Contains(lower, token) {
				return googleProbeAuthInvalid
			}
		}
		for _, token := range []string{
			"model",
			"publisher",
			"express",
			"not supported",
			"does not have access",
			"not found",
		} {
			if strings.Contains(lower, token) {
				return googleProbeModelUnavailable
			}
		}
		return googleProbeAuthInvalid
	}
	return googleProbeTransientError
}

func googleCandidateModels(meta map[string]any) []GoogleCandidateModel {
	out := make([]GoogleCandidateModel, 0, 8)
	seen := map[string]struct{}{}
	add := func(upstreamName string, displayName string) {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(upstreamName), "models/"))
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, GoogleCandidateModel{
			UpstreamName: trimmed,
			DisplayName:  firstNonEmptyString(displayName, trimmed),
		})
	}
	if len(meta) > 0 {
		if items, ok := meta[GoogleMetaCandidateModelsKey].([]GoogleCandidateModel); ok {
			for _, item := range items {
				add(item.UpstreamName, item.DisplayName)
			}
		}
		switch raw := meta[GoogleMetaProbeModelsKey].(type) {
		case []string:
			for _, item := range raw {
				add(item, "")
			}
		case []any:
			for _, item := range raw {
				if text, ok := item.(string); ok {
					add(text, "")
				}
			}
		}
	}
	add(googleDefaultProbe, "")
	return out
}

func vertexPublisherModelEligible(modelID string, methods []string) bool {
	if len(methods) == 0 {
		return true
	}
	for _, method := range methods {
		if strings.EqualFold(strings.TrimSpace(method), "generateContent") {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(lower, "gemini") || strings.HasPrefix(lower, "imagen")
}

func appendGoogleQuery(baseURL string, rawQuery string) string {
	query := strings.TrimPrefix(strings.TrimSpace(rawQuery), "?")
	if query == "" {
		return baseURL
	}
	if strings.Contains(baseURL, "?") {
		return baseURL + "&" + query
	}
	return baseURL + "?" + query
}

func googleSupportedEndpointTypes(modelID string) []string {
	endpointTypes := []string{"google-gemini"}
	if modelcapabilities.IsImageGenerationModel(modelID) {
		endpointTypes = append(endpointTypes, "openai-image")
	}
	return endpointTypes
}

func googleBaseURL(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return googleDefaultBaseURL
	}
	return base
}

func googleModelID(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		return name[idx+1:]
	}
	return name
}
