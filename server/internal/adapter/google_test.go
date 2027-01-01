package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestGoogleListModelsUsesGeminiEndpointCapabilitiesAndHeaders(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("x-goog-api-key"); got != "gemini-key" {
			t.Fatalf("x-goog-api-key = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != googleUserAgent {
			t.Fatalf("User-Agent = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{
					"name":                       "models/gemini-2.5-pro",
					"displayName":                "Gemini 2.5 Pro",
					"description":                "reasoning model",
					"inputTokenLimit":            1048576,
					"outputTokenLimit":           65536,
					"supportedGenerationMethods": []string{"generateContent"},
					"version":                    "2.5",
				},
				{
					"name":        "gemini-embedding-001",
					"displayName": "",
				},
				{
					"name": "   ",
				},
			},
		})
	}))
	defer server.Close()

	models, err := NewGoogle().ListModels(context.Background(), SiteConfig{BaseURL: server.URL + "/"}, " gemini-key ")
	if err != nil {
		t.Fatalf("ListModels returned error: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("models length = %d, want 2", len(models))
	}
	first := models[0]
	if first.UpstreamName != "gemini-2.5-pro" || first.DisplayName != "Gemini 2.5 Pro" {
		t.Fatalf("unexpected first model: %#v", first)
	}
	endpoints, _ := first.Capabilities["supported_endpoint_types"].([]string)
	if len(endpoints) != 1 || endpoints[0] != "google-gemini" {
		t.Fatalf("supported_endpoint_types = %#v", endpoints)
	}
	if first.Capabilities["input_token_limit"] != 1048576 || first.Capabilities["output_token_limit"] != 65536 {
		t.Fatalf("unexpected token limits: %#v", first.Capabilities)
	}
	if first.Capabilities["version"] != "2.5" || first.Capabilities["description"] != "reasoning model" {
		t.Fatalf("unexpected metadata capabilities: %#v", first.Capabilities)
	}
	if models[1].UpstreamName != "gemini-embedding-001" || models[1].DisplayName != "gemini-embedding-001" {
		t.Fatalf("unexpected fallback display name model: %#v", models[1])
	}
}

func TestGoogleSupportedEndpointTypesIncludesImageRoutingCapability(t *testing.T) {
	t.Parallel()

	tests := []struct {
		modelID string
		want    []string
	}{
		{modelID: "gemini-2.5-pro", want: []string{"google-gemini"}},
		{modelID: "gemini-image-3", want: []string{"google-gemini", "openai-image"}},
		{modelID: "nano_banana_2", want: []string{"google-gemini", "openai-image"}},
		{modelID: "nano-banana-pro", want: []string{"google-gemini", "openai-image"}},
	}
	for _, tt := range tests {
		if got := googleSupportedEndpointTypes(tt.modelID); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("googleSupportedEndpointTypes(%q) = %#v, want %#v", tt.modelID, got, tt.want)
		}
	}
}

func TestGoogleListModelsReportsStatusAndDecodeErrors(t *testing.T) {
	t.Parallel()

	statusServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer statusServer.Close()
	if _, err := NewGoogle().ListModels(context.Background(), SiteConfig{BaseURL: statusServer.URL}, "key"); err == nil {
		t.Fatal("expected status error")
	}

	decodeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{`))
	}))
	defer decodeServer.Close()
	if _, err := NewGoogle().ListModels(context.Background(), SiteConfig{BaseURL: decodeServer.URL}, "key"); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestGoogleValidateCredentialsUsesListModels(t *testing.T) {
	t.Parallel()

	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{{"name": "models/gemini-2.5-flash"}},
		})
	}))
	defer okServer.Close()

	if err := NewGoogle().ValidateCredentials(context.Background(), SiteConfig{BaseURL: okServer.URL}, "key"); err != nil {
		t.Fatalf("ValidateCredentials success returned error: %v", err)
	}

	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer failServer.Close()

	if err := NewGoogle().ValidateCredentials(context.Background(), SiteConfig{BaseURL: failServer.URL}, "key"); err == nil {
		t.Fatal("expected ValidateCredentials to propagate ListModels error")
	}
}

func TestGoogleHelpersExposeSiteTypeAndDefaults(t *testing.T) {
	t.Parallel()

	module := NewGoogle()
	if got := module.SiteTypes(); len(got) != 1 || got[0] != googleSiteType {
		t.Fatalf("SiteTypes = %#v", got)
	}
	if module.DefaultBaseURL() != googleDefaultBaseURL {
		t.Fatalf("DefaultBaseURL = %q", module.DefaultBaseURL())
	}
	caps := module.Capabilities()
	if len(caps) != 2 || caps[0] != CapabilityValidateCredential || caps[1] != CapabilityListModels {
		t.Fatalf("Capabilities = %#v", caps)
	}
	if got := googleBaseURL(" "); got != googleDefaultBaseURL {
		t.Fatalf("googleBaseURL empty = %q", got)
	}
	if got := googleBaseURL(" https://example.com/ "); got != "https://example.com" {
		t.Fatalf("googleBaseURL trim = %q", got)
	}
	if got := googleModelID("models/gemini-2.5-flash"); got != "gemini-2.5-flash" {
		t.Fatalf("googleModelID = %q", got)
	}
	if got := googleModelID("gemini-2.5-flash"); got != "gemini-2.5-flash" {
		t.Fatalf("googleModelID raw = %q", got)
	}
	if got := googleModelID(" "); got != "" {
		t.Fatalf("googleModelID empty = %q", got)
	}
}

func TestGoogleListModelsAIStudioPaginationAndCustomVersion(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("pageToken") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models":        []map[string]any{{"name": "models/gemini-2.5-flash"}},
				"nextPageToken": "page-2",
			})
			return
		}
		if r.URL.Query().Get("pageToken") != "page-2" {
			t.Fatalf("unexpected pageToken: %q", r.URL.Query().Get("pageToken"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{{"name": "models/gemini-2.5-pro"}},
		})
	}))
	defer server.Close()

	models, err := NewGoogle().ListModels(context.Background(), SiteConfig{
		BaseURL: server.URL,
		Meta: map[string]any{
			"gateway": map[string]any{
				"gemini_platform":    GooglePlatformAIStudio,
				"gemini_api_version": "v1",
			},
		},
	}, "key")
	if err != nil {
		t.Fatalf("ListModels error: %v", err)
	}
	if len(models) != 2 || models[0].UpstreamName != "gemini-2.5-flash" || models[1].UpstreamName != "gemini-2.5-pro" {
		t.Fatalf("models = %#v", models)
	}
}

func TestGoogleVertexExpressValidationAndUnsupportedListing(t *testing.T) {
	t.Parallel()

	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/publishers/google/models/gemini-4-hydrogen:countTokens" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("x-goog-api-key"); got != "express-key" {
			t.Fatalf("x-goog-api-key = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Fatalf("Authorization should be empty, got %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"totalTokens": 1})
	}))
	defer okServer.Close()

	site := SiteConfig{
		BaseURL: okServer.URL,
		Meta: map[string]any{
			"gateway": map[string]any{
				"gemini_platform": GooglePlatformVertexExpress,
			},
			GoogleMetaProbeModelsKey: []string{"gemini-4-hydrogen"},
		},
	}
	if err := NewGoogle().ValidateCredentials(context.Background(), site, "express-key"); err != nil {
		t.Fatalf("ValidateCredentials error: %v", err)
	}

	discoveryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/publishers/google/models/gemini-4-hydrogen:countTokens":
			_ = json.NewEncoder(w).Encode(map[string]any{"totalTokens": 1})
		case "/v1/publishers/google/models/gemini-2.5-flash:countTokens":
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case "/v1/publishers/google/models/gemini-unavailable:countTokens":
			http.Error(w, "model not found", http.StatusNotFound)
		case "/v1/publishers/google/models/gemini-denied-model:countTokens":
			http.Error(w, `{"error":{"message":"This model is not supported in express mode"}}`, http.StatusForbidden)
		case "/v1/publishers/google/models/gemini-bad-model:countTokens":
			http.Error(w, `{"error":{"message":"Request contains an invalid argument"}}`, http.StatusBadRequest)
		default:
			t.Fatalf("unexpected discovery path: %s", r.URL.Path)
		}
	}))
	defer discoveryServer.Close()

	discoverySite := SiteConfig{
		BaseURL: discoveryServer.URL,
		Meta: map[string]any{
			"gateway": map[string]any{
				"gemini_platform": GooglePlatformVertexExpress,
			},
			GoogleMetaCandidateModelsKey: []GoogleCandidateModel{
				{UpstreamName: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen"},
				{UpstreamName: "gemini-unavailable", DisplayName: "Unavailable"},
				{UpstreamName: "gemini-denied-model", DisplayName: "Denied"},
				{UpstreamName: "gemini-bad-model", DisplayName: "Bad"},
				{UpstreamName: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
			},
		},
	}
	discovered, err := NewGoogle().ListModels(context.Background(), discoverySite, "express-key")
	if err != nil {
		t.Fatalf("ListModels discovery error: %v", err)
	}
	if len(discovered) != 2 || discovered[0].UpstreamName != "gemini-4-hydrogen" || discovered[1].UpstreamName != "gemini-2.5-flash" {
		t.Fatalf("discovered = %#v, want [gemini-4-hydrogen, gemini-2.5-flash]", discovered)
	}
	if discovered[0].Capabilities["source"] != "vertex_count_tokens" {
		t.Fatalf("source = %#v, want vertex_count_tokens", discovered[0].Capabilities["source"])
	}

	notFoundServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "model not found", http.StatusNotFound)
	}))
	defer notFoundServer.Close()
	site.BaseURL = notFoundServer.URL
	if err := NewGoogle().ValidateCredentials(context.Background(), site, "express-key"); err != nil {
		t.Fatalf("ValidateCredentials 404 after auth should pass, got %v", err)
	}
	if _, err := NewGoogle().ListModels(context.Background(), site, "express-key"); !errors.Is(err, ErrModelListingUnsupported) {
		t.Fatalf("ListModels all-404 error = %v, want ErrModelListingUnsupported", err)
	}

	deniedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer deniedServer.Close()
	site.BaseURL = deniedServer.URL
	if err := NewGoogle().ValidateCredentials(context.Background(), site, "bad-key"); err == nil {
		t.Fatal("expected 401 validation error")
	}
	if _, err := NewGoogle().ListModels(context.Background(), site, "bad-key"); err == nil {
		t.Fatal("expected 401 discovery error")
	}

	invalidKeyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"status":"INVALID_ARGUMENT","message":"API key not valid. Please pass a valid API key.","details":[{"reason":"API_KEY_INVALID"}]}}`, http.StatusBadRequest)
	}))
	defer invalidKeyServer.Close()
	site.BaseURL = invalidKeyServer.URL
	if _, err := NewGoogle().ListModels(context.Background(), site, "bad-key"); err == nil {
		t.Fatal("expected API_KEY_INVALID discovery error")
	}

	validateShortCircuitCalls := 0
	shortCircuitServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		validateShortCircuitCalls++
		_ = json.NewEncoder(w).Encode(map[string]any{"totalTokens": 1})
	}))
	defer shortCircuitServer.Close()
	shortCircuitSite := SiteConfig{
		BaseURL: shortCircuitServer.URL,
		Meta: map[string]any{
			"gateway": map[string]any{
				"gemini_platform": GooglePlatformVertexExpress,
			},
			GoogleMetaCandidateModelsKey: []GoogleCandidateModel{
				{UpstreamName: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen"},
				{UpstreamName: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
			},
		},
	}
	if err := NewGoogle().ValidateCredentials(context.Background(), shortCircuitSite, "express-key"); err != nil {
		t.Fatalf("short-circuit ValidateCredentials error: %v", err)
	}
	if validateShortCircuitCalls != 1 {
		t.Fatalf("ValidateCredentials made %d calls, want 1", validateShortCircuitCalls)
	}
}

func TestGoogleVertexAIListModelsAndCountTokensFallback(t *testing.T) {
	t.Parallel()

	listServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta1/publishers/google/models" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer bearer-123" {
			t.Fatalf("Authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"publisherModels": []map[string]any{
				{
					"name":                       "publishers/google/models/gemini-2.5-pro",
					"versionId":                  "001",
					"supportedGenerationMethods": []string{"generateContent"},
				},
				{
					"name":                       "publishers/google/models/text-embedding-005",
					"supportedGenerationMethods": []string{"predict"},
				},
			},
		})
	}))
	defer listServer.Close()

	site := SiteConfig{
		BaseURL: listServer.URL,
		Meta: map[string]any{
			"gateway": map[string]any{
				"gemini_platform":   GooglePlatformVertexAI,
				"gemini_project_id": "test-project",
				"gemini_location":   "global",
			},
		},
	}
	models, err := NewGoogle().ListModels(context.Background(), site, "bearer-123")
	if err != nil {
		t.Fatalf("ListModels error: %v", err)
	}
	if len(models) != 1 || models[0].UpstreamName != "gemini-2.5-pro" {
		t.Fatalf("models = %#v", models)
	}

	fallbackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1beta1/publishers/google/models" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/projects/test-project/locations/global/publishers/google/models/gemini-2.5-flash:countTokens" {
			if got := r.Header.Get("Authorization"); got != "Bearer bearer-123" {
				t.Fatalf("Authorization = %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"totalTokens": 2})
			return
		}
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
	}))
	defer fallbackServer.Close()
	site.BaseURL = fallbackServer.URL
	fallbackModels, err := NewGoogle().ListModels(context.Background(), site, "bearer-123")
	if err != nil {
		t.Fatalf("fallback ListModels error = %v", err)
	}
	if len(fallbackModels) != 1 || fallbackModels[0].UpstreamName != "gemini-2.5-flash" {
		t.Fatalf("fallback models = %#v", fallbackModels)
	}
}
