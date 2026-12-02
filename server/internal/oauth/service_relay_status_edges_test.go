package oauth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestAuthOAuthCallbacksValidateRequiredInputsOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	service := NewService(nil, "validation-master-key")
	if _, _, _, err := service.HandleCodexCallback(ctx, " ", "code"); err == nil || err.Error() != "state and code are required" {
		t.Fatalf("HandleCodexCallback missing state error = %v, want state/code guard", err)
	}
}

func TestAuthOAuthCallbackRelaysReturnMissingStateAndStoreErrorsOffline(t *testing.T) {
	t.Parallel()

	handler := (&codexCallbackRelay{}).handleCallback
	t.Run("codex_missing_state", func(t *testing.T) {
		assertOAuthRelayResponse(t, handler, "/callback", http.StatusBadRequest, "state is required")
	})

	t.Run("codex_missing_store", func(t *testing.T) {
		assertOAuthRelayResponse(t, handler, "/callback?state=missing-store-state", http.StatusServiceUnavailable, "oauth store is not available")
	})
}

func TestAuthOAuthCallbackRelaysRejectMissingAndInvalidTargetsOffline(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		meta store.JSON
		want string
	}{
		"codex_missing_target": {
			meta: store.JSON(`{}`),
			want: "oauth relay target is not available",
		},
		"codex_invalid_target": {
			meta: store.JSON(`{"relay_target_url":"/relative"}`),
			want: "oauth relay target is invalid",
		},
	} {
		t.Run(name, func(t *testing.T) {
			sessionID := uuid.New()
			db := oauthGormWithQueryUpdate(t, func(tx *gorm.DB) {
				session, ok := tx.Statement.Dest.(*store.OAuthSession)
				if !ok {
					tx.AddError(errors.New("unexpected relay query destination"))
					return
				}
				*session = store.OAuthSession{ID: sessionID, State: "relay-target-state", Status: "pending", Metadata: tc.meta}
				tx.Statement.RowsAffected = 1
			}, func(tx *gorm.DB) {
				tx.AddError(errors.New("relay guard should not update"))
			})
			st := oauthStoreWithGorm(t, db)
			codex := &codexCallbackRelay{db: st}
			assertOAuthRelayResponse(t, codex.handleCallback, "/callback?state=relay-target-state&code=abc", http.StatusBadRequest, tc.want)
		})
	}
}

func TestAuthOAuthImportOAuthAccountFailsWhenMetadataCannotMarshalOffline(t *testing.T) {
	t.Parallel()

	service := NewImportService(nil, "metadata-marshal-master-key", nil)
	result := service.importOAuthAccount(context.Background(), importOAuthAccountInput{
		Email:       "user@example.com",
		Provider:    codexProvider,
		AccountID:   "acct-123",
		AccessToken: "access-token",
		Metadata:    map[string]any{"bad": make(chan int)},
	}, false)

	if result.Status != "failed" || !strings.Contains(result.Error, "marshal metadata") {
		t.Fatalf("importOAuthAccount result = %#v, want metadata marshal failure", result)
	}
}

func TestAuthOAuthConnectionStatusSkipsNilIDsAndPermanentErrorChecksOffline(t *testing.T) {
	t.Parallel()

	service := NewService(nil, "connection-status-master-key")
	if err := service.MarkConnectionUnavailable(context.Background(), uuid.Nil, "boom"); err != nil {
		t.Fatalf("MarkConnectionUnavailable nil id returned error: %v", err)
	}
	if err := service.MarkConnectionUnavailableBySiteID(context.Background(), uuid.Nil, "boom"); err != nil {
		t.Fatalf("MarkConnectionUnavailableBySiteID nil site returned error: %v", err)
	}
	service.disableSiteOnPermanentError(context.Background(), nil, store.OAuthConnection{}, "temporary timeout")
	service.disableSiteOnPermanentError(context.Background(), nil, store.OAuthConnection{}, "401 unauthorized")
}

func TestAuthOAuthHTTPClientForConnectionReturnsSiteLookupErrorsOffline(t *testing.T) {
	t.Parallel()

	siteID := uuid.New()
	lookupErr := errors.New("site lookup stopped")
	service := oauthServiceWithQueryUpdate(t, func(tx *gorm.DB) {
		tx.AddError(lookupErr)
	}, func(tx *gorm.DB) {
		tx.AddError(errors.New("http client lookup should not update"))
	})

	client, err := service.httpClientForConnection(context.Background(), store.OAuthConnection{SiteID: &siteID})
	if client != nil || !errors.Is(err, lookupErr) {
		t.Fatalf("httpClientForConnection = %#v/%v, want site lookup error", client, err)
	}
}
