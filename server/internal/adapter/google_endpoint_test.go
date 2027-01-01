package adapter

import "testing"

func TestGoogleEndpointConfigDefaultsAndNormalization(t *testing.T) {
	t.Parallel()

	aiStudio := DefaultGoogleEndpointConfig()
	if aiStudio.EffectivePlatform() != GooglePlatformAIStudio {
		t.Fatalf("platform = %q", aiStudio.EffectivePlatform())
	}
	if aiStudio.EffectiveAPIVersion() != "v1beta" {
		t.Fatalf("apiVersion = %q", aiStudio.EffectiveAPIVersion())
	}
	if aiStudio.DefaultBaseURL() != "https://generativelanguage.googleapis.com" {
		t.Fatalf("defaultBaseURL = %q", aiStudio.DefaultBaseURL())
	}
	if aiStudio.UsesBearerAuth() {
		t.Fatal("ai_studio must not use bearer auth")
	}

	vertexExpress := GoogleEndpointConfig{Platform: GooglePlatformVertexExpress}
	if vertexExpress.EffectiveAPIVersion() != "v1" {
		t.Fatalf("vertex_express apiVersion = %q", vertexExpress.EffectiveAPIVersion())
	}
	if vertexExpress.DefaultBaseURL() != "https://aiplatform.googleapis.com" {
		t.Fatalf("vertex_express defaultBaseURL = %q", vertexExpress.DefaultBaseURL())
	}
	if vertexExpress.UsesBearerAuth() {
		t.Fatal("vertex_express must not use bearer auth")
	}

	vertexGlobal := GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project"}
	if vertexGlobal.EffectiveLocation() != "global" {
		t.Fatalf("vertex_ai default location = %q", vertexGlobal.EffectiveLocation())
	}
	if vertexGlobal.DefaultBaseURL() != "https://aiplatform.googleapis.com" {
		t.Fatalf("vertex_ai global defaultBaseURL = %q", vertexGlobal.DefaultBaseURL())
	}
	if !vertexGlobal.UsesBearerAuth() {
		t.Fatal("vertex_ai must use bearer auth")
	}

	vertexRegional := GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project", Location: "US-Central1"}
	if vertexRegional.DefaultBaseURL() != "https://us-central1-aiplatform.googleapis.com" {
		t.Fatalf("vertex_ai regional defaultBaseURL = %q", vertexRegional.DefaultBaseURL())
	}

	if _, err := NormalizeGooglePlatform("unknown"); err == nil {
		t.Fatal("expected error for unknown platform")
	}
	if _, err := NormalizeGoogleAPIVersion("v1/../v2"); err == nil {
		t.Fatal("expected error for unsafe api version")
	}
	if _, err := NormalizeGoogleProjectID("proj/bad"); err == nil {
		t.Fatal("expected error for unsafe project id")
	}
	if _, err := NormalizeGoogleLocation("us central1"); err == nil {
		t.Fatal("expected error for unsafe location")
	}
}

func TestGoogleEndpointResolveURLsAcrossPlatformsAndPrefixes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cfg     GoogleEndpointConfig
		baseURL string
		model   string
		stream  bool
		want    string
	}{
		{
			name:   "ai studio default",
			cfg:    GoogleEndpointConfig{Platform: GooglePlatformAIStudio},
			model:  "gemini-2.5-flash",
			stream: false,
			want:   "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent",
		},
		{
			name:    "ai studio stream with v1 suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformAIStudio, APIVersion: "v1"},
			baseURL: "https://example.com/v1/",
			model:   "models/gemini-2.5-pro",
			stream:  true,
			want:    "https://example.com/v1/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name:    "ai studio gateway prefix with models suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformAIStudio},
			baseURL: "https://gateway.example.com/google-ai-studio/v1beta/models",
			model:   "gemini-2.5-flash",
			stream:  false,
			want:    "https://gateway.example.com/google-ai-studio/v1beta/models/gemini-2.5-flash:generateContent",
		},
		{
			name:   "vertex express default",
			cfg:    GoogleEndpointConfig{Platform: GooglePlatformVertexExpress},
			model:  "gemini-4-hydrogen",
			stream: false,
			want:   "https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-4-hydrogen:generateContent",
		},
		{
			name:    "vertex express publishers suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformVertexExpress},
			baseURL: "https://proxy.example.com/v1/publishers/google/",
			model:   "gemini-4-hydrogen",
			stream:  true,
			want:    "https://proxy.example.com/v1/publishers/google/models/gemini-4-hydrogen:streamGenerateContent?alt=sse",
		},
		{
			name:    "vertex express v1beta1 suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformVertexExpress, APIVersion: "v1beta1"},
			baseURL: "https://aiplatform.googleapis.com/v1beta1",
			model:   "gemini-2.5-flash",
			stream:  false,
			want:    "https://aiplatform.googleapis.com/v1beta1/publishers/google/models/gemini-2.5-flash:generateContent",
		},
		{
			name:   "vertex ai global default",
			cfg:    GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project", Location: "global"},
			model:  "gemini-2.5-pro",
			stream: false,
			want:   "https://aiplatform.googleapis.com/v1/projects/test-project/locations/global/publishers/google/models/gemini-2.5-pro:generateContent",
		},
		{
			name:   "vertex ai regional stream",
			cfg:    GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project", Location: "us-central1"},
			model:  "gemini-2.5-pro",
			stream: true,
			want:   "https://us-central1-aiplatform.googleapis.com/v1/projects/test-project/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name:    "vertex ai custom proxy with locations suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformVertexAI, Location: "europe-west4"},
			baseURL: "https://proxy.example.com/v1/projects/test-project/locations/europe-west4",
			model:   "gemini-2.5-flash",
			stream:  false,
			want:    "https://proxy.example.com/v1/projects/test-project/locations/europe-west4/publishers/google/models/gemini-2.5-flash:generateContent",
		},
		{
			name:    "vertex ai custom proxy with publishers suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformVertexAI},
			baseURL: "https://proxy.example.com/v1/projects/test-project/locations/global/publishers/google",
			model:   "gemini-2.5-flash",
			stream:  false,
			want:    "https://proxy.example.com/v1/projects/test-project/locations/global/publishers/google/models/gemini-2.5-flash:generateContent",
		},
		{
			name:    "vertex ai proxy prefix with v1 suffix",
			cfg:     GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project", Location: "global"},
			baseURL: "https://proxy.example.com/vertex/v1",
			model:   "gemini-2.5-flash",
			stream:  false,
			want:    "https://proxy.example.com/vertex/v1/projects/test-project/locations/global/publishers/google/models/gemini-2.5-flash:generateContent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.cfg.ResolveGenerateURL(tt.baseURL, tt.model, tt.stream); got != tt.want {
				t.Fatalf("ResolveGenerateURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGoogleEndpointListModelsAndProjectPathHelpers(t *testing.T) {
	t.Parallel()

	if got := (GoogleEndpointConfig{Platform: GooglePlatformVertexExpress}).ResolveListModelsURL(""); got != "" {
		t.Fatalf("vertex_express ResolveListModelsURL = %q, want empty", got)
	}
	if got := (GoogleEndpointConfig{Platform: GooglePlatformVertexAI, ProjectID: "test-project"}).ResolveListModelsURL(""); got != "https://aiplatform.googleapis.com/v1beta1/publishers/google/models" {
		t.Fatalf("vertex_ai ResolveListModelsURL = %q", got)
	}
	if got := (GoogleEndpointConfig{Platform: GooglePlatformAIStudio, APIVersion: "v1"}).ResolveListModelsURL("https://example.com/v1"); got != "https://example.com/v1/models" {
		t.Fatalf("ai_studio ResolveListModelsURL = %q", got)
	}
	if !GoogleBaseURLHasProjectPath("https://proxy.example.com/v1/projects/test-project/locations/global") {
		t.Fatal("expected project path to be detected")
	}
	if GoogleBaseURLHasProjectPath("https://aiplatform.googleapis.com/v1/publishers/google") {
		t.Fatal("unexpected project path detection")
	}

	meta := map[string]any{
		"gateway": map[string]any{
			"gemini_platform":    "vertex_express",
			"gemini_api_version": "v1beta1",
		},
	}
	parsed := GoogleEndpointConfigFromSiteMeta(meta)
	if parsed.EffectivePlatform() != GooglePlatformVertexExpress || parsed.EffectiveAPIVersion() != "v1beta1" {
		t.Fatalf("parsed meta config = %#v", parsed)
	}
}

func TestIsGoogleVertexCandidateModel(t *testing.T) {
	t.Parallel()

	accepted := []struct {
		key      string
		category string
	}{
		{"gemini-4-hydrogen", "chat"},
		{"gemini-3.1-pro-preview", "chat"},
		{"gemini-3-pro-image", "image"},
		{"gemini-2.5-flash", "chat"},
		{"gemini-2.5-flash-lite", ""},
	}
	for _, item := range accepted {
		if !IsGoogleVertexCandidateModel(item.key, item.category) {
			t.Errorf("expected %q (%q) to be accepted", item.key, item.category)
		}
	}

	rejected := []struct {
		key      string
		category string
	}{
		{"gemma-3-27b-it", "chat"},
		{"gemini-1.5-pro", "chat"},
		{"gemini-2.0-flash", "chat"},
		{"gemini-2-5-flash", "chat"},
		{"gemini-3.1-flash-live-preview", "chat"},
		{"gemini-2.5-flash-tts", "audio"},
		{"gemini-3.5-live-translate-preview", "chat"},
		{"gemini-embedding-001", "embedding"},
		{"gemini-2.5-computer-use-preview-10-2025", "chat"},
		{"gemini-transcribe-1", "chat"},
		{"gemini-flash-latest", "chat"},
		{"gemini-flash-experimental", "chat"},
		{"gemini-2.5-flash-exp", "chat"},
		{"gemini-2.5-flash-official", "chat"},
		{"gemini-2.5-flash-nothinking", "chat"},
		{"gemini-2.5-flash-thinking", "chat"},
		{"gemini-4-carbon", "video"},
	}
	for _, item := range rejected {
		if IsGoogleVertexCandidateModel(item.key, item.category) {
			t.Errorf("expected %q (%q) to be rejected", item.key, item.category)
		}
	}
}
