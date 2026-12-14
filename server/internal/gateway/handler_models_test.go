package gateway

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/auth"
	"xlyra/server/internal/observability"
	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func TestHandlerModelsClientCanceledReturns499WithoutServerErrorLog(t *testing.T) {
	t.Parallel()

	db := gatewayGormWithQueryCallback(t, func(tx *gorm.DB) {
		if tx.Statement.Context != nil && tx.Statement.Context.Err() != nil {
			_ = tx.AddError(tx.Statement.Context.Err())
		}
	})
	st := gatewayStoreWithGorm(t, db)
	handler := Handler{
		db:          st,
		auth:        auth.NewService(db, "test-master-key"),
		router:      routeengine.NewService(st),
		modelsCache: newModelsCache(),
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))
	wrapped := observability.RequestLogger(logger)(http.HandlerFunc(handler.Models))

	key := store.APIKey{ID: uuid.New(), SitePolicy: "allow_all", ModelPolicy: "allow_all"}
	ctx, cancel := context.WithCancel(auth.WithAPIKey(context.Background(), key))
	cancel()

	req := httptest.NewRequest(http.MethodGet, gatewayEndpointModels, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)

	if rec.Code != 499 {
		t.Fatalf("status = %d, want 499; body = %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "gateway_models_failed") {
		t.Fatalf("unexpected 500 error body on client cancel: %q", rec.Body.String())
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected no server error log on client cancel, got %q", logBuf.String())
	}
}

func TestHandlerModelsReturns500WhenDBBuildFailsForActiveClient(t *testing.T) {
	t.Parallel()

	db := gatewayGormWithQueryCallback(t, func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("database unavailable"))
	})
	st := gatewayStoreWithGorm(t, db)
	handler := Handler{
		db:          st,
		auth:        auth.NewService(db, "test-master-key"),
		router:      routeengine.NewService(st),
		modelsCache: newModelsCache(),
	}

	key := store.APIKey{ID: uuid.New(), SitePolicy: "allow_all", ModelPolicy: "allow_all"}
	req := httptest.NewRequest(http.MethodGet, gatewayEndpointModels, nil).WithContext(auth.WithAPIKey(context.Background(), key))
	rec := httptest.NewRecorder()
	handler.Models(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "gateway_models_failed") {
		t.Fatalf("body = %q, want gateway_models_failed", rec.Body.String())
	}
}
