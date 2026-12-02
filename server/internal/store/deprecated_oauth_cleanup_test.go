package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCleanupDeprecatedOAuthProvidersGuardsNilAndMissingTables(t *testing.T) {
	t.Parallel()

	if err := CleanupDeprecatedOAuthProviders(context.Background(), nil); err != nil {
		t.Fatalf("nil db returned error: %v", err)
	}

	db := bootstrapSchemaGormWithMigrator(t, &bootstrapSchemaMigrator{
		tables: []string{"admins"},
	})
	if err := CleanupDeprecatedOAuthProviders(context.Background(), db); err != nil {
		t.Fatalf("missing oauth/site tables returned error: %v", err)
	}
}

func TestDevPostgresCleanupDeprecatedAntigravityData(t *testing.T) {
	db, cfg, cleanup := openTemporaryMigrationStore(t)
	defer cleanup()
	ctx := context.Background()

	if err := ensureDatabaseInitializedOnce(ctx, cfg); err != nil {
		t.Fatalf("initialize schema migrations: %v", err)
	}

	siteRepo := NewSiteRepository(db)
	canonicalRepo := NewCanonicalModelRepository(db)
	connRepo := NewOAuthConnectionRepository(db)
	sessionRepo := NewOAuthSessionRepository(db)

	agSite, err := siteRepo.Create(ctx, CreateSiteParams{
		Name:            "Antigravity_user_abcd",
		Slug:            "antigravity-user-abcd",
		SiteType:        "antigravity",
		BaseURL:         "https://daily-cloudcode-pa.sandbox.googleapis.com",
		Status:          "active",
		Enabled:         true,
		RoutingPriority: 1,
	})
	if err != nil {
		t.Fatalf("create antigravity site: %v", err)
	}
	codexSite, err := siteRepo.Create(ctx, CreateSiteParams{
		Name:            "Codex_user_efgh",
		Slug:            "codex-user-efgh",
		SiteType:        "codex",
		BaseURL:         "https://chatgpt.com/backend-api",
		Status:          "active",
		Enabled:         true,
		RoutingPriority: 1,
	})
	if err != nil {
		t.Fatalf("create codex site: %v", err)
	}

	agOnlyModel, err := canonicalRepo.Create(ctx, UpsertCanonicalModelParams{
		ModelKey:     "ag-only-auto-model",
		DisplayName:  "AG Only Auto Model",
		Provider:     "google",
		Category:     "chat",
		Status:       "active",
		Capabilities: JSON(`{"auto_created":true,"source":"catalog_match"}`),
	})
	if err != nil {
		t.Fatalf("create ag-only canonical model: %v", err)
	}
	sharedModel, err := canonicalRepo.Create(ctx, UpsertCanonicalModelParams{
		ModelKey:     "shared-auto-model",
		DisplayName:  "Shared Auto Model",
		Provider:     "openai",
		Category:     "chat",
		Status:       "active",
		Capabilities: JSON(`{"auto_created":true,"source":"catalog_match"}`),
	})
	if err != nil {
		t.Fatalf("create shared canonical model: %v", err)
	}

	agSiteModel := SiteModel{
		ID:           uuid.New(),
		SiteID:       agSite.ID,
		CanonicalID:  uuid.NullUUID{UUID: agOnlyModel.ID, Valid: true},
		UpstreamName: "ag-only-auto-model",
		DisplayName:  "AG Only Auto Model",
		Capabilities: JSON("{}"),
		Status:       "active",
	}
	if err := db.WithContext(ctx).Create(&agSiteModel).Error; err != nil {
		t.Fatalf("create ag site model: %v", err)
	}
	codexSiteModel := SiteModel{
		ID:           uuid.New(),
		SiteID:       codexSite.ID,
		CanonicalID:  uuid.NullUUID{UUID: sharedModel.ID, Valid: true},
		UpstreamName: "shared-auto-model",
		DisplayName:  "Shared Auto Model",
		Capabilities: JSON("{}"),
		Status:       "active",
	}
	if err := db.WithContext(ctx).Create(&codexSiteModel).Error; err != nil {
		t.Fatalf("create codex site model: %v", err)
	}

	agConn, err := connRepo.UpsertByProviderEmail(ctx, UpsertOAuthConnectionParams{
		Provider:             "antigravity",
		SiteID:               agSite.ID,
		Status:               "connected",
		AccountID:            "ag-acc-1",
		Email:                "ag@example.com",
		EncryptedAccessToken: "enc-ag",
		MaskedAccessToken:    "***",
		RawProfile:           JSON("{}"),
		Metadata:             JSON("{}"),
	})
	if err != nil {
		t.Fatalf("create antigravity connection: %v", err)
	}
	codexConn, err := connRepo.UpsertByProviderEmail(ctx, UpsertOAuthConnectionParams{
		Provider:             "codex",
		SiteID:               codexSite.ID,
		Status:               "connected",
		AccountID:            "codex-acc-1",
		Email:                "codex@example.com",
		EncryptedAccessToken: "enc-codex",
		MaskedAccessToken:    "***",
		RawProfile:           JSON("{}"),
		Metadata:             JSON("{}"),
	})
	if err != nil {
		t.Fatalf("create codex connection: %v", err)
	}

	if _, err := sessionRepo.Create(ctx, CreateOAuthSessionParams{
		Provider:    "antigravity",
		State:       "ag-state-" + uuid.NewString(),
		RedirectURI: "http://localhost:1456/oauth/antigravity/callback",
		Status:      "pending",
		ExpiresAt:   time.Now().Add(10 * time.Minute),
		SitePayload: JSON("{}"),
		Metadata:    JSON("{}"),
	}); err != nil {
		t.Fatalf("create antigravity session: %v", err)
	}
	if _, err := sessionRepo.Create(ctx, CreateOAuthSessionParams{
		Provider:    "codex",
		State:       "codex-state-" + uuid.NewString(),
		RedirectURI: "http://localhost:1455/auth/callback",
		Status:      "pending",
		ExpiresAt:   time.Now().Add(10 * time.Minute),
		SitePayload: JSON("{}"),
		Metadata:    JSON("{}"),
	}); err != nil {
		t.Fatalf("create codex session: %v", err)
	}

	if err := db.WithContext(ctx).Create(&RouteCooldown{
		ID:          uuid.New(),
		SiteID:      agSite.ID,
		Scope:       "model",
		Source:      "gateway",
		Reason:      "antigravity_model_rate_limited",
		ActiveUntil: time.Now().Add(5 * time.Minute),
		Metadata:    JSON("{}"),
	}).Error; err != nil {
		t.Fatalf("create cooldown: %v", err)
	}

	// Historical request log must keep its site/site_model references after soft delete.
	histLog := RequestLog{
		ID:               uuid.New(),
		RequestID:        "req-ag-hist-" + uuid.NewString(),
		SiteID:           uuid.NullUUID{UUID: agSite.ID, Valid: true},
		CanonicalModelID: uuid.NullUUID{UUID: agOnlyModel.ID, Valid: true},
		SiteModelID:      uuid.NullUUID{UUID: agSiteModel.ID, Valid: true},
		Endpoint:         "/v1/chat/completions",
		StatusCode:       200,
		Success:          true,
		Metadata:         JSON("{}"),
	}
	if err := db.WithContext(ctx).Create(&histLog).Error; err != nil {
		t.Fatalf("create historical request log: %v", err)
	}

	// Seed a JS plugin automation binding referencing both the Antigravity connection/site and the Codex connection.
	for _, stmt := range []string{
		`INSERT INTO js_plugins (id, source) VALUES ('test.cleanup.plugin', 'uploaded')`,
		`INSERT INTO js_plugin_versions (plugin_id, version, manifest, package, package_sha256, status, selftest)
		 VALUES ('test.cleanup.plugin', '1.0.0', '{}', '\x00', 'sha-cleanup-test', 'enabled', '{}')`,
	} {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			t.Fatalf("seed js plugin: %v", err)
		}
	}
	binding, err := NewJSPluginRepository(db).CreateAutomationBinding(ctx, JSPluginBinding{
		PluginID: "test.cleanup.plugin",
		Version:  "1.0.0",
		Kind:     "automation",
		Events:   JSON(`["oauth.quota_synced"]`),
	}, []JSPluginBindingInput{
		{InputName: "ag_account", EntityType: "oauth_connection", EntityID: agConn.ID.String(), EventSubject: true},
		{InputName: "ag_site", EntityType: "site", EntityID: agSite.ID.String()},
		{InputName: "codex_account", EntityType: "oauth_connection", EntityID: codexConn.ID.String()},
	})
	if err != nil {
		t.Fatalf("create js plugin automation binding: %v", err)
	}
	bindingID := binding.ID

	// Run two concurrent cleanups to verify transaction locking and idempotency under parallel startup.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = CleanupDeprecatedOAuthProviders(ctx, db)
		}(i)
	}
	wg.Wait()
	for i, runErr := range errs {
		if runErr != nil {
			t.Fatalf("concurrent CleanupDeprecatedOAuthProviders[%d]: %v", i, runErr)
		}
	}

	// Idempotent follow-up call.
	if err := CleanupDeprecatedOAuthProviders(ctx, db); err != nil {
		t.Fatalf("follow-up CleanupDeprecatedOAuthProviders: %v", err)
	}

	// Antigravity site is soft-deleted (still readable via GetByIDIncludingDeleted for historical logs).
	reloadedAG, err := siteRepo.GetByIDIncludingDeleted(ctx, agSite.ID)
	if err != nil {
		t.Fatalf("GetByIDIncludingDeleted(agSite): %v", err)
	}
	if !SiteDeleted(reloadedAG) || reloadedAG.Enabled {
		t.Fatalf("antigravity site after cleanup = status:%q enabled:%v, want deleted & disabled", reloadedAG.Status, reloadedAG.Enabled)
	}

	// Historical request log retains its site and site_model foreign keys.
	var reloadedLog RequestLog
	if err := db.WithContext(ctx).First(&reloadedLog, "id = ?", histLog.ID).Error; err != nil {
		t.Fatalf("reload historical request log: %v", err)
	}
	if !reloadedLog.SiteID.Valid || reloadedLog.SiteID.UUID != agSite.ID || !reloadedLog.SiteModelID.Valid || reloadedLog.SiteModelID.UUID != agSiteModel.ID {
		t.Fatalf("historical request log lost references: %+v", reloadedLog)
	}

	// Auto-created canonical model used only by Antigravity is archived; shared model stays active.
	reloadedAGModel, err := canonicalRepo.GetByID(ctx, agOnlyModel.ID)
	if err != nil {
		t.Fatalf("reload ag-only canonical model: %v", err)
	}
	if reloadedAGModel.Status != "archived" {
		t.Fatalf("ag-only canonical model status = %q, want archived", reloadedAGModel.Status)
	}
	reloadedSharedModel, err := canonicalRepo.GetByID(ctx, sharedModel.ID)
	if err != nil {
		t.Fatalf("reload shared canonical model: %v", err)
	}
	if reloadedSharedModel.Status != "active" {
		t.Fatalf("shared canonical model status = %q, want active", reloadedSharedModel.Status)
	}

	// Codex site remains active.
	reloadedCodex, err := siteRepo.GetByID(ctx, codexSite.ID)
	if err != nil || !reloadedCodex.Enabled {
		t.Fatalf("codex site should remain active: site=%+v err=%v", reloadedCodex, err)
	}

	// Antigravity connection & sessions are deleted; Codex connection & session remain.
	if _, err := connRepo.GetByID(ctx, agConn.ID); err == nil {
		t.Fatal("expected antigravity oauth connection to be deleted")
	}
	if _, err := connRepo.GetByID(ctx, codexConn.ID); err != nil {
		t.Fatalf("expected codex oauth connection to remain: %v", err)
	}

	// Antigravity plugin binding inputs are removed; Codex input remains.
	var remainingInputs []JSPluginBindingInput
	if err := db.WithContext(ctx).Where("binding_id = ?", bindingID).Find(&remainingInputs).Error; err != nil {
		t.Fatalf("list remaining binding inputs: %v", err)
	}
	if len(remainingInputs) != 1 || remainingInputs[0].InputName != "codex_account" {
		t.Fatalf("remaining binding inputs = %+v, want only codex_account", remainingInputs)
	}

	var agSessionCount, codexSessionCount, agCooldownCount int64
	_ = db.Model(&OAuthSession{}).Where(&OAuthSession{Provider: "antigravity"}).Count(&agSessionCount).Error
	_ = db.Model(&OAuthSession{}).Where(&OAuthSession{Provider: "codex"}).Count(&codexSessionCount).Error
	_ = db.Model(&RouteCooldown{}).Where(&RouteCooldown{SiteID: agSite.ID}).Count(&agCooldownCount).Error
	if agSessionCount != 0 || codexSessionCount != 1 || agCooldownCount != 0 {
		t.Fatalf("counts after cleanup: agSessions=%d codexSessions=%d agCooldowns=%d", agSessionCount, codexSessionCount, agCooldownCount)
	}
}
