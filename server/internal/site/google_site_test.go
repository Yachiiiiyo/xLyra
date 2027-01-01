package site

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"xlyra/server/internal/adapter"
	"xlyra/server/internal/store"
)

func TestValidateGoogleSiteConfig(t *testing.T) {
	t.Parallel()

	vertex := adapter.GooglePlatformVertexAI
	project := "test-project"
	if err := validateGoogleSiteConfig("google_gemini", "https://aiplatform.googleapis.com", &GatewayConfig{GeminiPlatform: &vertex}, nil); err == nil {
		t.Fatal("expected missing project_id error for vertex_ai")
	}
	if err := validateGoogleSiteConfig("google_gemini", "https://aiplatform.googleapis.com", &GatewayConfig{GeminiPlatform: &vertex, GeminiProjectID: &project}, nil); err != nil {
		t.Fatalf("unexpected error with explicit project_id: %v", err)
	}
	if err := validateGoogleSiteConfig("google_gemini", "https://proxy.example.com/v1/projects/test-project/locations/global", &GatewayConfig{GeminiPlatform: &vertex}, nil); err != nil {
		t.Fatalf("unexpected error with project path in base_url: %v", err)
	}
	saCreds := []CredentialInput{{Type: "api_key", Secret: `{"type":"service_account","project_id":"test-project"}`}}
	if err := validateGoogleSiteConfig("google_gemini", "https://aiplatform.googleapis.com", &GatewayConfig{GeminiPlatform: &vertex}, saCreds); err != nil {
		t.Fatalf("unexpected error with service account project_id: %v", err)
	}
	express := adapter.GooglePlatformVertexExpress
	if err := validateGoogleSiteConfig("google_gemini", "https://aiplatform.googleapis.com", &GatewayConfig{GeminiPlatform: &express}, nil); err != nil {
		t.Fatalf("unexpected error for vertex_express: %v", err)
	}
}

func TestCreateManualSiteModelsValidation(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	if _, err := svc.CreateManualSiteModels(context.Background(), uuid.Nil, nil); err == nil {
		t.Fatal("expected nil site id error")
	}
	if _, err := svc.CreateManualSiteModels(context.Background(), uuid.New(), nil); err == nil {
		t.Fatal("expected empty items error")
	}
	tooMany := make([]CreateManualSiteModelParams, maxManualSiteModelBatchSize+1)
	if _, err := svc.CreateManualSiteModels(context.Background(), uuid.New(), tooMany); err == nil {
		t.Fatal("expected batch size limit error")
	}
}

func TestFilterGoogleVertexCandidateModels(t *testing.T) {
	t.Parallel()

	canonicals := []store.CanonicalModel{
		{ModelKey: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen", Provider: "google", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceCatalog},
		{ModelKey: "gemini-3.1-flash-live-preview", DisplayName: "Live", Provider: "google", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceCatalog},
		{ModelKey: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", Provider: "google", Category: "chat", Status: "archived", PricingSource: store.CanonicalPricingSourceCatalog},
		{ModelKey: "gemini-custom-manual", DisplayName: "Manual", Provider: "google", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceManual},
		{ModelKey: "gpt-5", DisplayName: "GPT 5", Provider: "openai", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceCatalog},
	}
	got := filterGoogleVertexCandidateModels(canonicals)
	if len(got) != 1 || got[0].UpstreamName != "gemini-4-hydrogen" {
		t.Fatalf("got = %#v, want [gemini-4-hydrogen]", got)
	}

	fallback := []store.CanonicalModel{
		{ModelKey: "gemini-custom-manual", DisplayName: "Manual", Provider: "google", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceManual},
	}
	gotFallback := filterGoogleVertexCandidateModels(fallback)
	if len(gotFallback) != 1 || gotFallback[0].UpstreamName != "gemini-custom-manual" {
		t.Fatalf("gotFallback = %#v, want [gemini-custom-manual]", gotFallback)
	}
}

func TestShouldSkipBulkRefreshSkipsVertexExpressOnly(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	expressSite := store.Site{
		SiteType: "google_gemini",
		Enabled:  true,
		Meta:     []byte(`{"gateway":{"gemini_platform":"vertex_express"}}`),
	}
	if skip, reason := svc.shouldSkipBulkRefresh(context.Background(), expressSite); !skip || reason == "" {
		t.Fatalf("vertex_express skip = %v reason=%q, want skip", skip, reason)
	}
	if !isGoogleVertexExpressSite(expressSite) {
		t.Fatal("expected vertex_express helper to match")
	}

	aiStudioSite := store.Site{
		SiteType: "google_gemini",
		Enabled:  true,
		Meta:     []byte(`{"gateway":{"gemini_platform":"ai_studio"}}`),
	}
	if isGoogleVertexExpressSite(aiStudioSite) {
		t.Fatal("did not expect ai_studio to match vertex_express")
	}

	vertexAISite := store.Site{
		SiteType: "google_gemini",
		Enabled:  true,
		Meta:     []byte(`{"gateway":{"gemini_platform":"vertex_ai"}}`),
	}
	if isGoogleVertexExpressSite(vertexAISite) {
		t.Fatal("did not expect vertex_ai to match vertex_express")
	}
}
