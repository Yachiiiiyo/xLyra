package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"xlyra/server/internal/agentproxy"
	"xlyra/server/internal/auth"
	"xlyra/server/internal/config"
)

func TestHealthzIncludesRequestIDHeader(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got := rec.Header().Get("X-Request-ID"); got == "" {
		t.Fatal("expected X-Request-ID header to be set")
	}
}

func TestNotFoundUsesJSONErrorEnvelope(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, rec.Code)
	}

	var body struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}

	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if body.Error.Code != "not_found" {
		t.Fatalf("expected error code not_found, got %q", body.Error.Code)
	}

	if body.Error.RequestID == "" {
		t.Fatal("expected request_id in error response")
	}
}

func TestMethodNotAllowedUsesJSONErrorEnvelope(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status %d, got %d", http.StatusMethodNotAllowed, rec.Code)
	}
}

func TestSystemVersionIsPublic(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/version", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var body struct {
		Version  string `json:"version"`
		AgentAPI int    `json:"agent_api"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Version == "" {
		t.Fatal("expected version in response")
	}
	if body.AgentAPI < 1 {
		t.Fatalf("agent_api = %d, want >= 1", body.AgentAPI)
	}
}

func TestDashboardEpaperSummaryRouteIsProtected(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard/epaper-summary", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assertAuthUnavailable(t, rec)
}

func TestAdminLogoutRouteIsProtected(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/session", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assertAuthUnavailable(t, rec)
}

func TestProtectedAdminFeatureRoutesAreRegistered(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	for _, tc := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "api keys", method: http.MethodGet, path: "/api/v1/api-keys"},
		{name: "api key site models", method: http.MethodGet, path: "/api/v1/api-keys/11111111-1111-1111-1111-111111111111/site-models"},
		{name: "request summary", method: http.MethodGet, path: "/api/v1/requests/summary"},
		{name: "sites", method: http.MethodGet, path: "/api/v1/sites"},
		{name: "site refresh", method: http.MethodPost, path: "/api/v1/sites/11111111-1111-1111-1111-111111111111/refresh"},
		{name: "oauth authorize", method: http.MethodPost, path: "/api/v1/oauth/providers/codex/authorize"},
		{name: "models", method: http.MethodGet, path: "/api/v1/models"},
		{name: "model prices", method: http.MethodGet, path: "/api/v1/model-prices"},
		{name: "routes", method: http.MethodGet, path: "/api/v1/routes"},
		{name: "route cooldowns", method: http.MethodGet, path: "/api/v1/routes/cooldowns"},
		{name: "settings general", method: http.MethodGet, path: "/api/v1/settings/general"},
		{name: "automatic backup files", method: http.MethodGet, path: "/api/v1/settings/backup/automatic/files"},
		{name: "dashboard health", method: http.MethodGet, path: "/api/v1/dashboard/health"},
		{name: "agent models", method: http.MethodGet, path: "/api/v1/agent/models"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			assertAuthUnavailable(t, rec)
		})
	}
}

func TestGatewayRoutesAreRegisteredAndProtected(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	for _, tc := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "chat completions", method: http.MethodPost, path: "/v1/chat/completions"},
		{name: "responses", method: http.MethodPost, path: "/v1/responses"},
		{name: "responses websocket", method: http.MethodGet, path: "/v1/responses"},
		{name: "messages", method: http.MethodPost, path: "/v1/messages"},
		{name: "images", method: http.MethodPost, path: "/v1/images/generations"},
		{name: "image edits", method: http.MethodPost, path: "/v1/images/edits"},
		{name: "embeddings", method: http.MethodPost, path: "/v1/embeddings"},
		{name: "models", method: http.MethodGet, path: "/v1/models"},
		{name: "gemini models", method: http.MethodGet, path: "/v1beta/models"},
		{name: "user balance", method: http.MethodGet, path: "/v1/user/balance"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			assertAuthUnavailable(t, rec)
		})
	}
}

func TestContentEncodingMiddlewareDoesNotReachResponsesWebSocket(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	routes, ok := router.(chi.Routes)
	if !ok {
		t.Fatal("router does not expose chi routes")
	}
	middlewareCounts := map[string]int{}
	if err := chi.Walk(routes, func(method string, route string, _ http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		if route == "/v1/responses" {
			middlewareCounts[method+" "+route] = len(middlewares)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	if middlewareCounts["POST /v1/responses"] != middlewareCounts["GET /v1/responses"]+2 {
		t.Fatalf("main responses middleware count = %d, websocket count = %d", middlewareCounts["POST /v1/responses"], middlewareCounts["GET /v1/responses"])
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "responses websocket", method: http.MethodGet, path: "/v1/responses"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Content-Encoding", "gzip")
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			assertAuthUnavailable(t, rec)
		})
	}
}

func TestAnalyticsRoutesHaveResponseCompressionMiddleware(t *testing.T) {
	t.Parallel()

	router := NewRouter(testConfig(), slog.Default(), nil, nil, "test-master-key")
	routes, ok := router.(chi.Routes)
	if !ok {
		t.Fatal("router does not expose chi routes")
	}
	middlewareCounts := map[string]int{}
	if err := chi.Walk(routes, func(method string, route string, _ http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && (route == "/api/v1/analytics/dataset" || route == "/api/v1/traffic-flow/topology") {
			middlewareCounts[route] = len(middlewares)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	if middlewareCounts["/api/v1/analytics/dataset"] != middlewareCounts["/api/v1/traffic-flow/topology"]+1 {
		t.Fatalf("analytics middleware count = %d, regular protected route count = %d", middlewareCounts["/api/v1/analytics/dataset"], middlewareCounts["/api/v1/traffic-flow/topology"])
	}
}

func assertAuthUnavailable(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status %d, got %d", http.StatusServiceUnavailable, rec.Code)
	}

	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Error.Code != "auth_unavailable" {
		t.Fatalf("expected auth_unavailable, got %q", body.Error.Code)
	}
}

func TestAuthMiddlewareSelectorsUseConfiguredAuthService(t *testing.T) {
	t.Parallel()

	authService := auth.NewService(nil, "test-master-key")
	for _, tc := range []struct {
		name       string
		middleware func(*auth.Service) func(http.Handler) http.Handler
		method     string
		path       string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "admin session",
			middleware: requireAdmin,
			method:     http.MethodGet,
			path:       "/api/v1/profile",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthorized",
		},
		{
			name:       "api key",
			middleware: requireAPIKey,
			method:     http.MethodPost,
			path:       "/v1/chat/completions",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthorized",
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := tc.middleware(authService)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("expected status %d, got %d", tc.wantStatus, rec.Code)
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if body.Error.Code != tc.wantCode {
				t.Fatalf("expected error code %q, got %q", tc.wantCode, body.Error.Code)
			}
		})
	}
}

func TestRequireAdminCSRFSelectorUsesConfiguredAuthService(t *testing.T) {
	t.Parallel()

	authService := auth.NewService(nil, "test-master-key")
	handler := requireAdminCSRF(authService)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/profile/account", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
}

func TestRouteAwareTimeoutExtendsBackupTransfers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: backupImportPath},
		{method: http.MethodPost, path: backupExportPath},
		{method: http.MethodPost, path: automaticBackupRunPath},
		{method: http.MethodPost, path: automaticBackupRestorePath},
		{method: http.MethodGet, path: downloadPathPrefix + "download-id"},
	} {
		tc := tc
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var remaining time.Duration
			handler := routeAwareTimeout(30 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				if !ok {
					t.Fatal("expected request context deadline")
				}
				remaining = time.Until(deadline)
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
			}
			if remaining < 9*time.Minute || remaining > backupTransferRequestTimeout {
				t.Fatalf("backup transfer timeout = %s, want close to %s", remaining, backupTransferRequestTimeout)
			}
		})
	}
}

func TestRouteAwareTimeoutExtendsAgentSessionCommands(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/api/v1/agent/sessions"},
		{method: http.MethodPost, path: "/api/v1/agent/sessions/some-session/compact-context"},
		{method: http.MethodPost, path: "/api/v1/agent/sessions/some-session/retry"},
	} {
		tc := tc
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var remaining time.Duration
			handler := routeAwareTimeout(30 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				if !ok {
					t.Fatal("expected request context deadline")
				}
				remaining = time.Until(deadline)
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
			}
			if remaining < 9*time.Minute || remaining > agentLongOpRequestTimeout {
				t.Fatalf("agent long-op timeout = %s, want close to %s", remaining, agentLongOpRequestTimeout)
			}
		})
	}
}

func TestRouteAwareTimeoutExtendsSiteRefreshRoutes(t *testing.T) {
	t.Parallel()

	siteID := "11111111-1111-1111-1111-111111111111"
	keyID := "22222222-2222-2222-2222-222222222222"
	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/api/v1/sites/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/api-keys/" + keyID + "/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/accounts/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/accounts/" + keyID + "/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/sync-models"},
	} {
		tc := tc
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			var remaining time.Duration
			handler := routeAwareTimeout(30 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				if !ok {
					t.Fatal("expected request context deadline")
				}
				remaining = time.Until(deadline)
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
			}
			if remaining < 90*time.Second || remaining > siteRefreshRequestTimeout {
				t.Fatalf("site refresh timeout = %s, want close to %s", remaining, siteRefreshRequestTimeout)
			}
		})
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/api/v1/sites/refresh"},
		{method: http.MethodPost, path: "/api/v1/sites"},
		{method: http.MethodPost, path: "/api/v1/sites/" + siteID + "/validate"},
	} {
		tc := tc
		t.Run("default "+tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			var remaining time.Duration
			handler := routeAwareTimeout(30 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				if !ok {
					t.Fatal("expected request context deadline")
				}
				remaining = time.Until(deadline)
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
			}
			if remaining < 20*time.Second || remaining > 30*time.Second {
				t.Fatalf("non-refresh route timeout = %s, want close to 30s", remaining)
			}
		})
	}

	t.Run("preserves larger configured base timeout", func(t *testing.T) {
		t.Parallel()

		baseTimeout := 5 * time.Minute
		var remaining time.Duration
		handler := routeAwareTimeout(baseTimeout)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deadline, ok := r.Context().Deadline()
			if !ok {
				t.Fatal("expected request context deadline")
			}
			remaining = time.Until(deadline)
			w.WriteHeader(http.StatusNoContent)
		}))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sites/"+siteID+"/refresh", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
		}
		if remaining < 4*time.Minute || remaining > baseTimeout {
			t.Fatalf("site refresh timeout with 5m base = %s, want close to %s", remaining, baseTimeout)
		}
	})
}

func TestResponsesRouteRejectsBodyAboveConfiguredLimit(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.MaxRequestBodyBytes = 256 * 1024 * 1024
	routes, ok := NewRouter(cfg, slog.Default(), nil, nil, "test-master-key").(chi.Routes)
	if !ok {
		t.Fatal("router does not expose chi routes")
	}

	var routeMiddlewares []func(http.Handler) http.Handler
	if err := chi.Walk(routes, func(method string, route string, _ http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		if method == http.MethodPost && route == "/v1/responses" {
			routeMiddlewares = middlewares
		}
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	if len(routeMiddlewares) == 0 {
		t.Fatal("responses route has no middleware")
	}

	for _, routeMiddleware := range routeMiddlewares {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", http.NoBody)
		req.ContentLength = cfg.MaxRequestBodyBytes + 1
		rec := httptest.NewRecorder()
		handler := routeMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))

		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusRequestEntityTooLarge {
			return
		}
	}

	t.Fatalf("responses route did not reject a body over %d bytes", cfg.MaxRequestBodyBytes)
}

func TestRouteAwareTimeoutKeepsDefaultForRegularRoutes(t *testing.T) {
	t.Parallel()

	defaultTimeout := 30 * time.Second
	var remaining time.Duration
	handler := routeAwareTimeout(defaultTimeout)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("expected request context deadline")
		}
		remaining = time.Until(deadline)
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/general", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
	if remaining < 20*time.Second || remaining > defaultTimeout {
		t.Fatalf("regular route timeout = %s, want close to %s", remaining, defaultTimeout)
	}
}

func TestRouteAwareTimeoutLeavesStreamingRoutesWithoutDeadline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method  string
		path    string
		upgrade bool
	}{
		{method: http.MethodGet, path: "/api/v1/dashboard/resources/stream"},
		{method: http.MethodGet, path: "/api/v1/traffic-flow/stream"},
		{method: http.MethodPost, path: "/v1/chat/completions"},
		{method: http.MethodPost, path: "/v1/responses"},
		{method: http.MethodGet, path: "/v1/responses", upgrade: true},
		{method: http.MethodPost, path: "/v1/images/generations"},
		{method: http.MethodPost, path: "/v1/images/edits"},
		{method: http.MethodPost, path: "/v1/messages"},
		{method: http.MethodPost, path: "/v1beta/models/gemini-3.1-flash-image:generateContent"},
		{method: http.MethodPost, path: "/v1beta/models/gemini-3.1-flash-image:streamGenerateContent"},
	} {
		tc := tc
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()

			handler := routeAwareTimeout(30 * time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := r.Context().Deadline(); ok {
					t.Fatal("expected streaming request to keep original context without deadline")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tc.method, tc.path, nil).WithContext(context.Background())
			if tc.upgrade {
				req.Header.Set("Upgrade", "websocket")
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
			}
		})
	}
}

// fakeBuiltinTokenIssuer 满足 runner.TokenIssuer，仅用于 pi 引擎的接线测试。
type fakeBuiltinTokenIssuer struct{}

func (fakeBuiltinTokenIssuer) IssueRunToken(context.Context, string, string, string) (string, time.Time, error) {
	return "token", time.Now(), nil
}

func (fakeBuiltinTokenIssuer) EndRun(context.Context, string, string, string) error {
	return nil
}

func newAgentOnlyRouter(cfg config.Config, builtin *builtinAgent) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	proxy := agentproxy.NewHandler(logger)
	router := chi.NewRouter()
	router.Route("/api/v1/agent", func(agentRouter chi.Router) {
		registerAgentRoutes(agentRouter, cfg, nil, proxy, builtin)
	})
	return router
}

// AGENT_ENGINE=pi 且未配置 Pi 入口时，health 应报告不可用而非启动失败。
func TestAgentRoutesBuiltinEngineReportsUnavailableHealth(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.AgentDataDir = t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	builtin := newBuiltinAgent(cfg, logger, nil, nil, fakeBuiltinTokenIssuer{}, nil)

	router := newAgentOnlyRouter(cfg, builtin)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Status string `json:"status"`
		Runner string `json:"runner"`
		Agent  string `json:"agent"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "unhealthy" || body.Runner != "builtin" || body.Agent != "pi" || body.Reason == "" {
		t.Fatalf("health body = %+v", body)
	}

	// 会话命令在缺配置的降级 runner 上返回 503 agent_unavailable。
	sessions := httptest.NewRequest(http.MethodPost, "/api/v1/agent/sessions", strings.NewReader(`{"content":"hi","model":"m"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, sessions)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("sessions status = %d, body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "agent_unavailable") {
		t.Fatalf("sessions body = %s", rec.Body.String())
	}

	// 图片读取接口只在 builtin 分支注册;会话不存在时返回 JSON 404。
	image := httptest.NewRequest(http.MethodGet, "/api/v1/agent/sessions/11111111-1111-4111-8111-111111111111/files?path=images/a.png", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, image)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("files status/body = %d/%s", rec.Code, rec.Body.String())
	}

	for _, path := range []string{
		"/api/v1/agent/sessions/11111111-1111-4111-8111-111111111111/changes",
		"/api/v1/agent/sessions/11111111-1111-4111-8111-111111111111/changes/turn-1/diff?path=a.txt",
		"/api/v1/agent/sessions/11111111-1111-4111-8111-111111111111/artifacts",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
			t.Fatalf("%s status/body = %d/%s", path, rec.Code, rec.Body.String())
		}
	}

	// runner 专属的 compact-context 在 pi 引擎下不注册。
	compact := httptest.NewRequest(http.MethodPost, "/api/v1/agent/sessions/11111111-1111-1111-1111-111111111111/compact-context", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, compact)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("compact-context status = %d, want 404", rec.Code)
	}
}

func testConfig() config.Config {
	return config.Config{
		AppEnv:             "test",
		AppName:            "xlyra-server",
		HTTPHost:           "127.0.0.1",
		HTTPPort:           5801,
		LogLevel:           "debug",
		ReadHeaderTimeout:  5 * time.Second,
		RequestTimeout:     30 * time.Second,
		ShutdownTimeout:    10 * time.Second,
		DBConnectTimeout:   30 * time.Second,
		DBMinConns:         2,
		DBMaxConns:         10,
		CORSAllowedOrigins: []string{"http://localhost:5173"},
		DBHost:             "postgres",
		DBPort:             5432,
		DBName:             "xlyra",
		DBUser:             "postgres",
		DBPassword:         "postgres",
		DBSSLMode:          "disable",
	}
}

func TestSpaHandlerInjectsCachedBootstrapState(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><head><title>xLyra</title></head><body></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := auth.NewService(nil, "test-master-key")
	service.MarkBootstrapInitialized()
	handler := newSPAHandler(dir, service)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "window.__XLYRA_BOOTSTRAP__={initialized:true}") {
		t.Fatalf("body = %s, want injected bootstrap state", rec.Body.String())
	}
	if cookie := rec.Header().Get("Set-Cookie"); !strings.Contains(cookie, "xlyra_admin_initialized=1") {
		t.Fatalf("Set-Cookie = %q, want bootstrap initialized cookie", cookie)
	}
}

func TestSpaHandlerCacheHeaders(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-backdrop.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "index-abc123.js"), []byte("js"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sw.js"), []byte("sw"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workbox-deadbeef.js"), []byte("wb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "registerSW.js"), []byte("register"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte(`{"build":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.webmanifest"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	handler := spaHandler(dir)
	cases := []struct {
		path string
		want string
	}{
		{"/assets/index-abc123.js", "public, max-age=31536000, immutable"},
		{"/agent-backdrop.png", "public, max-age=86400"},
		{"/sw.js", "no-store"},
		{"/workbox-deadbeef.js", "no-store"},
		{"/registerSW.js", "no-store"},
		{"/version.json", "no-store"},
		{"/manifest.webmanifest", "no-store"},
		{"/agent", "no-store"},
		{"/", "no-store"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != tc.want {
			t.Fatalf("%s: Cache-Control = %q, want %q", tc.path, got, tc.want)
		}
	}
}
