package adapter

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	GooglePlatformAIStudio      = "ai_studio"
	GooglePlatformVertexExpress = "vertex_express"
	GooglePlatformVertexAI      = "vertex_ai"

	GoogleAIStudioDefaultBaseURL        = "https://generativelanguage.googleapis.com"
	GoogleVertexGlobalDefaultBaseURL    = "https://aiplatform.googleapis.com"
	GoogleAIStudioDefaultAPIVersion     = "v1beta"
	GoogleVertexDefaultAPIVersion       = "v1"
	GoogleVertexDefaultLocation         = "global"
	GoogleVertexPublisherModelsAPIVersion = "v1beta1"
	GoogleMetaProbeModelsKey              = "google_probe_models"
	GoogleMetaCandidateModelsKey          = "google_candidate_models"
)

type GoogleCandidateModel struct {
	UpstreamName string
	DisplayName  string
}

var (
	googleAPIVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	googleProjectIDPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	googleLocationPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

type GoogleEndpointConfig struct {
	Platform   string
	APIVersion string
	ProjectID  string
	Location   string
}

func DefaultGoogleEndpointConfig() GoogleEndpointConfig {
	return GoogleEndpointConfig{
		Platform: GooglePlatformAIStudio,
	}
}

func NormalizeGooglePlatform(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "":
		return "", nil
	case GooglePlatformAIStudio, GooglePlatformVertexExpress, GooglePlatformVertexAI:
		return value, nil
	default:
		return "", fmt.Errorf("unsupported gemini_platform %q", raw)
	}
}

func NormalizeGoogleAPIVersion(raw string) (string, error) {
	value := strings.Trim(strings.TrimSpace(raw), "/")
	if value == "" {
		return "", nil
	}
	if !googleAPIVersionPattern.MatchString(value) {
		return "", fmt.Errorf("invalid gemini_api_version %q", raw)
	}
	return value, nil
}

func NormalizeGoogleProjectID(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	if !googleProjectIDPattern.MatchString(value) {
		return "", fmt.Errorf("invalid gemini_project_id %q", raw)
	}
	return value, nil
}

func NormalizeGoogleLocation(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "", nil
	}
	if !googleLocationPattern.MatchString(value) {
		return "", fmt.Errorf("invalid gemini_location %q", raw)
	}
	return value, nil
}

func GoogleEndpointConfigFromSiteMeta(meta map[string]any) GoogleEndpointConfig {
	if len(meta) == 0 {
		return DefaultGoogleEndpointConfig()
	}
	gatewayMeta, ok := meta["gateway"].(map[string]any)
	if !ok || len(gatewayMeta) == 0 {
		return DefaultGoogleEndpointConfig()
	}
	var cfg GoogleEndpointConfig
	if raw, ok := gatewayMeta["gemini_platform"].(string); ok {
		if normalized, err := NormalizeGooglePlatform(raw); err == nil {
			cfg.Platform = normalized
		}
	}
	if raw, ok := gatewayMeta["gemini_api_version"].(string); ok {
		if normalized, err := NormalizeGoogleAPIVersion(raw); err == nil {
			cfg.APIVersion = normalized
		}
	}
	if raw, ok := gatewayMeta["gemini_project_id"].(string); ok {
		if normalized, err := NormalizeGoogleProjectID(raw); err == nil {
			cfg.ProjectID = normalized
		}
	}
	if raw, ok := gatewayMeta["gemini_location"].(string); ok {
		if normalized, err := NormalizeGoogleLocation(raw); err == nil {
			cfg.Location = normalized
		}
	}
	return cfg.Normalized()
}

func (c GoogleEndpointConfig) Normalized() GoogleEndpointConfig {
	out := c
	if normalized, err := NormalizeGooglePlatform(out.Platform); err == nil {
		out.Platform = normalized
	} else {
		out.Platform = ""
	}
	if out.Platform == "" {
		out.Platform = GooglePlatformAIStudio
	}
	if normalized, err := NormalizeGoogleAPIVersion(out.APIVersion); err == nil {
		out.APIVersion = normalized
	} else {
		out.APIVersion = ""
	}
	if normalized, err := NormalizeGoogleProjectID(out.ProjectID); err == nil {
		out.ProjectID = normalized
	} else {
		out.ProjectID = ""
	}
	if normalized, err := NormalizeGoogleLocation(out.Location); err == nil {
		out.Location = normalized
	} else {
		out.Location = ""
	}
	if out.Platform == GooglePlatformVertexAI && out.Location == "" {
		out.Location = GoogleVertexDefaultLocation
	}
	return out
}

func (c GoogleEndpointConfig) EffectivePlatform() string {
	return c.Normalized().Platform
}

func (c GoogleEndpointConfig) EffectiveAPIVersion() string {
	cfg := c.Normalized()
	if cfg.APIVersion != "" {
		return cfg.APIVersion
	}
	switch cfg.Platform {
	case GooglePlatformVertexExpress, GooglePlatformVertexAI:
		return GoogleVertexDefaultAPIVersion
	default:
		return GoogleAIStudioDefaultAPIVersion
	}
}

func (c GoogleEndpointConfig) EffectiveLocation() string {
	cfg := c.Normalized()
	if cfg.Platform == GooglePlatformVertexAI {
		return cfg.Location
	}
	return ""
}

func (c GoogleEndpointConfig) UsesBearerAuth() bool {
	return c.EffectivePlatform() == GooglePlatformVertexAI
}

func (c GoogleEndpointConfig) DefaultBaseURL() string {
	cfg := c.Normalized()
	switch cfg.Platform {
	case GooglePlatformVertexExpress:
		return GoogleVertexGlobalDefaultBaseURL
	case GooglePlatformVertexAI:
		if cfg.Location == "" || cfg.Location == GoogleVertexDefaultLocation {
			return GoogleVertexGlobalDefaultBaseURL
		}
		return "https://" + cfg.Location + "-aiplatform.googleapis.com"
	default:
		return GoogleAIStudioDefaultBaseURL
	}
}

func GoogleBaseURLHasProjectPath(baseURL string) bool {
	segments := googleBaseURLPathSegments(baseURL)
	if len(segments) < 2 {
		return false
	}
	hasProjects := false
	hasLocationsOrPublishers := false
	for _, seg := range segments {
		switch seg {
		case "projects":
			hasProjects = true
		case "locations", "publishers":
			if hasProjects {
				hasLocationsOrPublishers = true
			}
		}
	}
	return hasProjects && hasLocationsOrPublishers
}

func (c GoogleEndpointConfig) ResolveModelActionURL(baseURL, model, action, rawQuery string) string {
	cfg := c.Normalized()
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = cfg.DefaultBaseURL()
	}
	modelID := strings.TrimSpace(model)
	modelID = strings.TrimPrefix(modelID, "models/")
	if modelID == "" {
		modelID = "gemini-2.5-pro"
	}
	apiVersion := cfg.EffectiveAPIVersion()
	segments := googleBaseURLPathSegments(base)

	var suffix string
	switch cfg.Platform {
	case GooglePlatformVertexExpress:
		switch {
		case hasPathSuffix(segments, "models"):
			suffix = "/" + modelID + ":" + action
		case hasPathSuffix(segments, "publishers", "google"):
			suffix = "/models/" + modelID + ":" + action
		case isAPIVersionSuffix(segments, apiVersion, "v1", "v1beta1"):
			suffix = "/publishers/google/models/" + modelID + ":" + action
		default:
			suffix = "/" + apiVersion + "/publishers/google/models/" + modelID + ":" + action
		}
	case GooglePlatformVertexAI:
		location := cfg.Location
		switch {
		case hasPathSuffix(segments, "models"):
			suffix = "/" + modelID + ":" + action
		case hasPathSuffix(segments, "publishers", "google"):
			suffix = "/models/" + modelID + ":" + action
		case hasPathSuffix(segments, "locations", location):
			suffix = "/publishers/google/models/" + modelID + ":" + action
		case isAPIVersionSuffix(segments, apiVersion, "v1", "v1beta1"):
			suffix = "/projects/" + cfg.ProjectID + "/locations/" + location + "/publishers/google/models/" + modelID + ":" + action
		default:
			suffix = "/" + apiVersion + "/projects/" + cfg.ProjectID + "/locations/" + location + "/publishers/google/models/" + modelID + ":" + action
		}
	default:
		switch {
		case hasPathSuffix(segments, "models"):
			suffix = "/" + modelID + ":" + action
		case isAPIVersionSuffix(segments, apiVersion, "v1", "v1beta", "v1alpha"):
			suffix = "/models/" + modelID + ":" + action
		default:
			suffix = "/" + apiVersion + "/models/" + modelID + ":" + action
		}
	}

	target := base + suffix
	query := strings.TrimPrefix(strings.TrimSpace(rawQuery), "?")
	if query != "" {
		if strings.Contains(target, "?") {
			target += "&" + query
		} else {
			target += "?" + query
		}
	}
	return target
}

func (c GoogleEndpointConfig) ResolveGenerateURL(baseURL, model string, stream bool) string {
	if stream {
		return c.ResolveModelActionURL(baseURL, model, "streamGenerateContent", "alt=sse")
	}
	return c.ResolveModelActionURL(baseURL, model, "generateContent", "")
}

func (c GoogleEndpointConfig) ResolveCountTokensURL(baseURL, model string) string {
	return c.ResolveModelActionURL(baseURL, model, "countTokens", "")
}

func (c GoogleEndpointConfig) ResolveListModelsURL(baseURL string) string {
	cfg := c.Normalized()
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = cfg.DefaultBaseURL()
	}
	segments := googleBaseURLPathSegments(base)
	switch cfg.Platform {
	case GooglePlatformVertexExpress:
		return ""
	case GooglePlatformVertexAI:
		switch {
		case hasPathSuffix(segments, "publishers", "google", "models"):
			return base
		case hasPathSuffix(segments, "publishers", "google"):
			return base + "/models"
		case isAPIVersionSuffix(segments, "v1beta1", "v1"):
			return base + "/publishers/google/models"
		default:
			return base + "/" + GoogleVertexPublisherModelsAPIVersion + "/publishers/google/models"
		}
	default:
		apiVersion := cfg.EffectiveAPIVersion()
		switch {
		case hasPathSuffix(segments, "models"):
			return base
		case isAPIVersionSuffix(segments, apiVersion, "v1", "v1beta", "v1alpha"):
			return base + "/models"
		default:
			return base + "/" + apiVersion + "/models"
		}
	}
}

func googleBaseURLPathSegments(raw string) []string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil
	}
	path := strings.Trim(parsed.Path, "/")
	if path == "" {
		return nil
	}
	parts := strings.Split(path, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if seg := strings.TrimSpace(part); seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func hasPathSuffix(segments []string, suffix ...string) bool {
	if len(segments) < len(suffix) {
		return false
	}
	offset := len(segments) - len(suffix)
	for i, want := range suffix {
		if !strings.EqualFold(segments[offset+i], want) {
			return false
		}
	}
	return true
}

func isAPIVersionSuffix(segments []string, versions ...string) bool {
	if len(segments) == 0 {
		return false
	}
	last := segments[len(segments)-1]
	for _, version := range versions {
		if version != "" && strings.EqualFold(last, version) {
			return true
		}
	}
	return false
}

func IsGoogleVertexCandidateModel(modelKey string, category string) bool {
	key := strings.ToLower(strings.TrimSpace(modelKey))
	cat := strings.ToLower(strings.TrimSpace(category))
	if !strings.HasPrefix(key, "gemini-") {
		return false
	}
	if cat != "" && cat != "chat" && cat != "image" {
		return false
	}
	for _, prefix := range []string{"gemini-1.", "gemini-2.0", "gemini-2-"} {
		if strings.HasPrefix(key, prefix) {
			return false
		}
	}
	for _, part := range []string{"live", "tts", "translate", "embedding", "computer-use", "transcribe"} {
		if strings.Contains(key, part) {
			return false
		}
	}
	for _, suffix := range []string{"-latest", "-experimental", "-exp", "-official", "-nothinking", "-thinking"} {
		if strings.HasSuffix(key, suffix) {
			return false
		}
	}
	return true
}
