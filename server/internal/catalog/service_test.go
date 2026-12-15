package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

type catalogRoundTripFunc func(*http.Request) (*http.Response, error)

func (f catalogRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNormalizeModelKey(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		" GPT_4o mini ":                 "gpt-4o-mini",
		"deepseek-v3.1":                 "deepseek-v3.1",
		"anthropic/Claude 3.5 Sonnet":   "claude-3.5-sonnet",
		"google/gemini-2.5-pro":         "gemini-2.5-pro",
		"gemini/gemini-2.5-pro":         "gemini-2.5-pro",
		"xai/Grok 4 Image+":             "grok-4-image-plus",
		"models/text-embedding-3-large": "text-embedding-3-large",
		"model/openai/gpt.5++preview":   "gpt.5-plus-plus-preview",
		"gpt-5.4":                       "gpt-5.4",
		"gpt-5.3-code":                  "gpt-5.3-code",
	}

	for input, want := range cases {
		if got := NormalizeModelKey(input); got != want {
			t.Fatalf("NormalizeModelKey(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCanonicalModelKeyFromUpstream(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"0.2-官方-兼容-gpt-4o-mini":                      "gpt-4o-mini",
		"1.5-流式-1M上下文-Gemini-2.5-Pro-思考":             "gemini-2.5-pro",
		"0.6-兼容-急速-Qwen3-235b":                       "qwen3-235b",
		"20-官方图生视频-流式-veo_3_1-横屏":                    "veo-3-1",
		"0.1-官方-嵌入-text-embedding-3-small-inference": "text-embedding-3-small",
		"官方-1-兼容-gemini-2.5-pro-Business":            "gemini-2.5-pro",
		"route-openai-gpt-4o-search":                 "gpt-4o",
		"route-openai-gpt-4o-business-search":        "gpt-4o",
		"0.5-兼容-官方-grok-4-image生图":                   "grok-4-image",
		"0.2-兼容-模型尝鲜-hermes":                         "hermes",
		"plain-custom-model":                         "plain-custom-model",
		"gpt-5.4":                                    "gpt-5.4",
		"gpt-5.3-code":                               "gpt-5.3-code",
		"gemini-3.7-flash-tiered":                    "gemini-3.7-flash",
		"google/gemini-3.8-flash-tiered":             "gemini-3.8-flash",
		"models/gemini-3.1-pro-tiered":               "gemini-3.1-pro",
	}

	for input, want := range cases {
		if got := CanonicalModelKeyFromUpstream(input); got != want {
			t.Fatalf("CanonicalModelKeyFromUpstream(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestInferProvider(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"gpt-4o-mini":                          "openai",
		"o3-mini":                              "openai",
		"dall-e-3":                             "openai",
		"sora-2-official":                      "openai",
		"claude-3-5-sonnet":                    "anthropic",
		"gemini-2.5-pro":                       "google",
		"gemma-3-27b":                          "google",
		"nano-banana-pro":                      "google",
		"veo3.1-fast":                          "google",
		"deepseek-v3.1":                        "deepseek",
		"grok-4":                               "xai",
		"grok":                                 "xai",
		"qwen3-235b":                           "qwen",
		"qwen3.7-max":                          "qwen",
		"glm-4.5":                              "zhipuai",
		"kimi-k2":                              "moonshotai-cn",
		"moonshot-v1":                          "moonshotai-cn",
		"moonshotai-kimi-k2.6":                 "moonshotai-cn",
		"mimo-vl":                              "xiaomi",
		"minimax-m1":                           "minimax",
		"k3-256k":                              "moonshotai-cn",
		"bytedance-seed-seed-oss-36b-instruct": "bytedance",
		"viduq3-fast":                          "vidu",
		"step-3.7-flash":                       "stepfun",
		"stepaudio-2.5-asr":                    "stepfun",
		"wan2.6-flash":                         "alibaba",
		"tongyi-mai-z-image":                   "alibaba",
		"kling-v3":                             "kuaishou",
		"kwai-kolors-kolors":                   "kuaishou",
		"bge-m3":                               "baai",
		"flux-kontext-pro":                     "flux",
		"happyhorse-1.1":                       "alibaba",
		"hy3":                                  "hunyuan",
		"hy3-preview":                          "hunyuan",
		"tencent-hunyuan-a13b-instruct":        "hunyuan",
		"sensenova-6.7-flash-lite":             "sensenova",
		"sensenova-u1-fast":                    "sensenova",
		"perplexity-sonar":                     "perplexity",
		"unknown-model":                        "unknown",
	}

	for input, want := range cases {
		if got := InferProvider(input); got != want {
			t.Fatalf("InferProvider(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestInferCategory(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"text-embedding-3-large":  "embedding",
		"bge-reranker-v2":         "rerank",
		"whisper-1":               "audio",
		"dall-e-3":                "image",
		"flux-kontext-pro":        "image",
		"seedream-4.0":            "image",
		"seedream-5.5":            "image",
		"seedream-5.5-uncensored": "image",
		"doubao-seedream-4-0":     "image",
		"nano_banana_2":           "image",
		"nano-banana-pro":         "image",
		"doubao-seed-1.6":         "chat",
		"seedance-1.0-pro":        "chat",
		"sora-2":                  "video",
		"veo-3.1":                 "video",
		"vendor-video-model":      "video",
		"gpt-4o-mini":             "chat",
	}

	for input, want := range cases {
		if got := InferCategory(input); got != want {
			t.Fatalf("InferCategory(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCategoryFromSiteModelProtocols(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		modelKey string
		models   []store.SiteModel
		want     string
	}{
		{
			name:     "image protocol overrides stale canonical category",
			modelKey: "nano-banana-pro",
			models: []store.SiteModel{{
				Capabilities: store.JSON(`{"supported_endpoint_types":["openai-image"]}`),
			}},
			want: "image",
		},
		{
			name:     "embedding protocol has dedicated category",
			modelKey: "custom-model",
			models: []store.SiteModel{{
				Capabilities: store.JSON(`{"supported_endpoint_types":["openai-embedding"]}`),
			}},
			want: "embedding",
		},
		{
			name:     "audio protocol has dedicated category",
			modelKey: "custom-model",
			models: []store.SiteModel{{
				Capabilities: store.JSON(`{"supported_endpoint_types":["openai-audio-speech"]}`),
			}},
			want: "audio",
		},
		{
			name:     "fallback keeps model name classification",
			modelKey: "nano-banana-pro",
			models:   []store.SiteModel{{Capabilities: store.JSON(`{"supported_endpoint_types":["openai"]}`)}},
			want:     "image",
		},
	}

	for _, tt := range cases {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := categoryFromSiteModelProtocols(tt.modelKey, tt.models); got != tt.want {
				t.Fatalf("categoryFromSiteModelProtocols() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestInferEndpointTypesUsesStandardModelRules(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		provider string
		modelKey string
		category string
		want     []string
	}{
		{
			name:     "claude on openai compatible",
			provider: "openai",
			modelKey: "claude-3-5-sonnet",
			category: "chat",
			want:     []string{"anthropic-messages"},
		},
		{
			name:     "gpt 5.3 codex dual stack",
			provider: "openai",
			modelKey: "gpt-5.3-codex",
			category: "chat",
			want:     []string{"openai", "openai-response"},
		},
		{
			name:     "embedding",
			provider: "openai",
			modelKey: "text-embedding-3-small",
			category: "embedding",
			want:     []string{"openai-embedding"},
		},
	}

	for _, tt := range cases {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := inferEndpointTypes(tt.provider, tt.modelKey, tt.category)
			if len(got) != len(tt.want) {
				t.Fatalf("inferEndpointTypes returned %#v, want %#v", got, tt.want)
			}
			for index := range got {
				if got[index] != tt.want[index] {
					t.Fatalf("inferEndpointTypes returned %#v, want %#v", got, tt.want)
				}
			}
		})
	}
}

func TestInferEndpointTypesFallsBackByCategoryProviderAndModelName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		provider string
		modelKey string
		category string
		want     []string
	}{
		{
			name:     "image category",
			provider: "custom",
			modelKey: "vendor-art-model",
			category: "image",
			want:     []string{"openai-image"},
		},
		{
			name:     "embedding category",
			provider: "custom",
			modelKey: "vendor-vector-model",
			category: "embedding",
			want:     []string{"openai"},
		},
		{
			name:     "audio category",
			provider: "custom",
			modelKey: "vendor-speech-model",
			category: "audio",
			want:     []string{"openai"},
		},
		{
			name:     "codex name",
			provider: "custom",
			modelKey: "vendor-codex-runner",
			category: "chat",
			want:     []string{"openai-response"},
		},
		{
			name:     "anthropic provider",
			provider: "anthropic",
			modelKey: "vendor-chat-model",
			category: "chat",
			want:     []string{"anthropic-messages"},
		},
		{
			name:     "default chat",
			provider: "custom",
			modelKey: "vendor-chat-model",
			category: "chat",
			want:     []string{"openai"},
		},
	}

	for _, tt := range cases {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assertStringSliceEqual(t, inferEndpointTypes(tt.provider, tt.modelKey, tt.category), tt.want)
		})
	}
}

func TestCanonicalModelParamsInfersDefaultsFromModelKey(t *testing.T) {
	t.Parallel()

	params, err := canonicalModelParams(UpsertCanonicalModelInput{
		ModelKey: "openai/GPT_4o mini",
	})
	if err != nil {
		t.Fatalf("canonicalModelParams: %v", err)
	}

	if params.ModelKey != "gpt-4o-mini" {
		t.Fatalf("ModelKey = %q, want gpt-4o-mini", params.ModelKey)
	}
	if params.DisplayName != "gpt-4o-mini" {
		t.Fatalf("DisplayName = %q, want gpt-4o-mini", params.DisplayName)
	}
	if params.Provider != "openai" {
		t.Fatalf("Provider = %q, want openai", params.Provider)
	}
	if params.Category != "chat" {
		t.Fatalf("Category = %q, want chat", params.Category)
	}
	if params.Status != "active" {
		t.Fatalf("Status = %q, want active", params.Status)
	}
	var capabilities map[string]any
	if err := json.Unmarshal(params.Capabilities, &capabilities); err != nil {
		t.Fatalf("capabilities should be JSON: %v", err)
	}
	if len(capabilities) != 0 {
		t.Fatalf("default capabilities should be empty object, got %#v", capabilities)
	}
}

func TestCanonicalModelParamsPreservesExplicitFieldsAndCapabilities(t *testing.T) {
	t.Parallel()

	params, err := canonicalModelParams(UpsertCanonicalModelInput{
		ModelKey:    "vendor-model",
		DisplayName: "Vendor Model",
		Provider:    "vendor",
		Category:    "embedding",
		Status:      "disabled",
		Capabilities: map[string]any{
			"manual": true,
			"tags":   []string{"private"},
		},
	})
	if err != nil {
		t.Fatalf("canonicalModelParams: %v", err)
	}

	if params.ModelKey != "vendor-model" || params.DisplayName != "Vendor Model" || params.Provider != "vendor" || params.Category != "embedding" || params.Status != "disabled" {
		t.Fatalf("unexpected params: %#v", params)
	}
	var capabilities map[string]any
	if err := json.Unmarshal(params.Capabilities, &capabilities); err != nil {
		t.Fatalf("capabilities should be JSON: %v", err)
	}
	if capabilities["manual"] != true {
		t.Fatalf("manual capability missing: %#v", capabilities)
	}
}

func TestCanonicalModelParamsRejectsMissingModelKeyAndUnmarshalableCapabilities(t *testing.T) {
	t.Parallel()

	if _, err := canonicalModelParams(UpsertCanonicalModelInput{ModelKey: "   "}); err == nil {
		t.Fatal("expected empty model key error")
	}

	_, err := canonicalModelParams(UpsertCanonicalModelInput{
		ModelKey: "gpt-4o",
		Capabilities: map[string]any{
			"bad": func() {},
		},
	})
	assertCatalogErrorContains(t, "canonicalModelParams capabilities", err, "marshal canonical model capabilities")
}

func TestDisplayNameFromModelPrefersExplicitDisplayName(t *testing.T) {
	t.Parallel()

	if got := displayNameFromModel(store.SiteModel{DisplayName: " GPT 4o ", UpstreamName: "upstream"}); got != "GPT 4o" {
		t.Fatalf("displayNameFromModel explicit = %q, want GPT 4o", got)
	}
	if got := displayNameFromModel(store.SiteModel{UpstreamName: " upstream "}); got != "upstream" {
		t.Fatalf("displayNameFromModel upstream = %q, want upstream", got)
	}
}

func TestArchiveValidationErrorsAvoidRepositoryCalls(t *testing.T) {
	t.Parallel()

	service := &Service{}
	ctx := context.Background()

	if _, err := service.Archive(ctx, uuid.Nil); err == nil {
		t.Fatal("expected missing archive id error")
	}
}

func TestSyncHelpersExtractNumericValues(t *testing.T) {
	t.Parallel()

	cost := map[string]any{
		"input":       float64(2.5),
		"output":      float32(3.5),
		"cache_read":  int(1),
		"cache_write": int64(2),
		"free":        float64(0),
		"bad":         "1.2",
	}

	assertCatalogFloat(t, cost, "input", 2.5)
	assertCatalogFloat(t, cost, "output", float64(float32(3.5)))
	assertCatalogFloat(t, cost, "cache_read", 1)
	assertCatalogFloat(t, cost, "cache_write", 2)
	assertCatalogFloat(t, cost, "bad", 0)
	assertCatalogFloat(t, nil, "input", 0)

	assertCatalogCost(t, cost, "input", 2.5, true)
	assertCatalogCost(t, cost, "free", 0, false)
	assertCatalogCost(t, nil, "input", 0, false)

	limits := map[string]any{
		"context": float64(128000),
		"output":  float32(4096),
		"batch":   int(12),
		"tokens":  int64(64),
		"bad":     "4096",
	}
	assertCatalogInt(t, limits, "context", 128000, true)
	assertCatalogInt(t, limits, "output", 4096, true)
	assertCatalogInt(t, limits, "batch", 12, true)
	assertCatalogInt(t, limits, "tokens", 64, true)
	assertCatalogInt(t, limits, "bad", 0, false)
	assertCatalogInt(t, nil, "context", 0, false)
}

func TestMatchSiteModelsPreloadsOnceAndSkipsUnchangedWrites(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteID := uuid.New()
	canonA := uuid.New()
	canonB := uuid.New()
	canonC := uuid.New()
	smA := uuid.New()
	smB := uuid.New()
	smC := uuid.New()

	db := catalogTransactionPostgresGorm(t)
	canonicalSliceQueries := 0
	canonicalKeyQueries := 0
	canonicalSingleQueries := 0
	aliasSliceQueries := 0
	aliasSingleQueries := 0
	siteModelUpdates := 0
	canonicalUpdates := 0

	models := []store.CanonicalModel{
		{ID: canonA, ModelKey: "gpt-5", DisplayName: "GPT-5", Provider: "openai", Category: "chat", Status: "active"},
		{ID: canonB, ModelKey: "claude-4-sonnet", DisplayName: "Claude 4 Sonnet", Provider: "anthropic", Category: "chat", Status: "active"},
		{ID: canonC, ModelKey: "custom-model-c", DisplayName: "custom-model-c", Provider: "unknown", Category: "chat", Status: "active"},
	}
	aliases := []store.CanonicalModelAlias{
		{ID: uuid.New(), CanonicalModelID: canonB, Alias: "claude-sonnet-alias", NormalizedAlias: "claude-sonnet-alias", Source: "catalog"},
	}
	siteModels := []store.SiteModel{
		{ID: smA, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: canonA, Valid: true}, UpstreamName: "gpt-5", Status: "active", MatchSource: "auto", MatchConfidence: 100},
		{ID: smB, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: canonB, Valid: true}, UpstreamName: "claude-sonnet-alias", Status: "active", MatchSource: "auto", MatchConfidence: 95},
		{ID: smC, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: canonC, Valid: true}, UpstreamName: "custom-model-c", Status: "active", MatchSource: "auto", MatchConfidence: 100},
	}

	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			if _, ok := extractStringClause(tx, "model_key"); ok {
				canonicalKeyQueries++
			}
			canonicalSliceQueries++
			*dest = append([]store.CanonicalModel(nil), models...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			canonicalSingleQueries++
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.CanonicalModelAlias:
			aliasSliceQueries++
			*dest = append([]store.CanonicalModelAlias(nil), aliases...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModelAlias:
			aliasSingleQueries++
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.SiteModel:
			*dest = append([]store.SiteModel(nil), siteModels...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *[]store.Site:
			*dest = []store.Site{{ID: siteID, Status: "active", Enabled: true}}
			tx.Statement.RowsAffected = 1
		}
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		switch tx.Statement.Dest.(type) {
		case *store.SiteModel:
			siteModelUpdates++
		case *store.CanonicalModel:
			canonicalUpdates++
		}
		tx.Statement.RowsAffected = 1
	})

	st := catalogStoreWithGorm(t, db)
	svc := NewService(st)
	matched, err := svc.MatchSiteModels(ctx, siteID)
	if err != nil {
		t.Fatalf("MatchSiteModels returned error: %v", err)
	}
	if len(matched) != 3 {
		t.Fatalf("matched count = %d, want 3", len(matched))
	}
	if canonicalKeyQueries != 0 {
		t.Fatalf("canonicalKeyQueries = %d, want 0 (preloaded in memory)", canonicalKeyQueries)
	}
	if canonicalSingleQueries != 0 {
		t.Fatalf("canonicalSingleQueries = %d, want 0 (batched reconcile)", canonicalSingleQueries)
	}
	if aliasSingleQueries != 0 || aliasSliceQueries != 1 {
		t.Fatalf("alias queries single=%d slice=%d, want 0/1", aliasSingleQueries, aliasSliceQueries)
	}
	if siteModelUpdates != 0 || canonicalUpdates != 0 {
		t.Fatalf("writes siteModels=%d canonical=%d, want 0/0 on unchanged refresh", siteModelUpdates, canonicalUpdates)
	}
	if canonicalSliceQueries > 3 {
		t.Fatalf("canonicalSliceQueries = %d, want <= 3 (preload + archive check + batch reconcile)", canonicalSliceQueries)
	}
}

func TestMatchSiteModelsUpdatesOnlyChangedMappingsAndReconcilesChangedCategories(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteID := uuid.New()
	canonStable := uuid.New()
	canonChanged := uuid.New()
	smStable := uuid.New()
	smUnmatched := uuid.New()

	db := catalogTransactionPostgresGorm(t)
	models := []store.CanonicalModel{
		{ID: canonStable, ModelKey: "gpt-5", DisplayName: "GPT-5", Provider: "openai", Category: "chat", Status: "active"},
		{ID: canonChanged, ModelKey: "custom-art", DisplayName: "Custom Art", Provider: "unknown", Category: "chat", Status: "active"},
	}
	siteModels := []store.SiteModel{
		{ID: smStable, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: canonStable, Valid: true}, UpstreamName: "gpt-5", Status: "active", MatchSource: "auto", MatchConfidence: 100},
		{ID: smUnmatched, SiteID: siteID, UpstreamName: "custom-art", Status: "active", Capabilities: store.JSON(`{"supported_endpoint_types":["openai-image"]}`)},
	}
	var updatedSiteModelIDs []uuid.UUID
	var updatedCanonicalCategories map[uuid.UUID]string = map[uuid.UUID]string{}

	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			*dest = append([]store.CanonicalModel(nil), models...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			id, _ := extractUUIDClause(tx, "id")
			for _, m := range models {
				if m.ID == id {
					*dest = m
					tx.Statement.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.CanonicalModelAlias:
			*dest = nil
			tx.Statement.RowsAffected = 0
		case *[]store.SiteModel:
			*dest = append([]store.SiteModel(nil), siteModels...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.SiteModel:
			id, _ := extractUUIDClause(tx, "id")
			for _, sm := range siteModels {
				if sm.ID == id {
					*dest = sm
					tx.Statement.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.Site:
			*dest = []store.Site{{ID: siteID, Status: "active", Enabled: true}}
			tx.Statement.RowsAffected = 1
		}
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		switch item := tx.Statement.Dest.(type) {
		case *store.SiteModel:
			updatedSiteModelIDs = append(updatedSiteModelIDs, item.ID)
			for i := range siteModels {
				if siteModels[i].ID == item.ID {
					siteModels[i] = *item
				}
			}
		case *store.CanonicalModel:
			updatedCanonicalCategories[item.ID] = item.Category
			for i := range models {
				if models[i].ID == item.ID {
					models[i] = *item
				}
			}
		}
		tx.Statement.RowsAffected = 1
	})

	svc := NewService(catalogStoreWithGorm(t, db))
	matched, err := svc.MatchSiteModels(ctx, siteID)
	if err != nil {
		t.Fatalf("MatchSiteModels returned error: %v", err)
	}
	if len(matched) != 2 {
		t.Fatalf("matched count = %d, want 2", len(matched))
	}
	if len(updatedSiteModelIDs) != 1 || updatedSiteModelIDs[0] != smUnmatched {
		t.Fatalf("updatedSiteModelIDs = %v, want only %s", updatedSiteModelIDs, smUnmatched)
	}
	if len(updatedCanonicalCategories) != 1 || updatedCanonicalCategories[canonChanged] != "image" {
		t.Fatalf("updatedCanonicalCategories = %v, want only %s=image", updatedCanonicalCategories, canonChanged)
	}
}

func TestReconcileCategoriesSkipsUnchangedCanonicalModels(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	canonSame := uuid.New()
	canonDiff := uuid.New()
	db := catalogPostgresGorm(t)
	canonicalGetByIDCalls := 0
	var updatedIDs []uuid.UUID
	canonicals := []store.CanonicalModel{
		{ID: canonSame, ModelKey: "gpt-5", Category: "chat", Status: "active"},
		{ID: canonDiff, ModelKey: "custom-img", Category: "chat", Status: "active"},
	}
	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			*dest = append([]store.CanonicalModel(nil), canonicals...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			canonicalGetByIDCalls++
			id, _ := extractUUIDClause(tx, "id")
			for _, m := range canonicals {
				if m.ID == id {
					*dest = m
					tx.Statement.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.SiteModel:
			*dest = []store.SiteModel{
				{ID: uuid.New(), CanonicalID: uuid.NullUUID{UUID: canonSame, Valid: true}, Capabilities: store.JSON(`{"supported_endpoint_types":["openai"]}`)},
				{ID: uuid.New(), CanonicalID: uuid.NullUUID{UUID: canonDiff, Valid: true}, Capabilities: store.JSON(`{"supported_endpoint_types":["openai-image"]}`)},
			}
			tx.Statement.RowsAffected = 2
		}
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		if m, ok := tx.Statement.Dest.(*store.CanonicalModel); ok {
			updatedIDs = append(updatedIDs, m.ID)
		}
		tx.Statement.RowsAffected = 1
	})

	if err := ReconcileCategories(ctx, db); err != nil {
		t.Fatalf("ReconcileCategories returned error: %v", err)
	}
	if canonicalGetByIDCalls != 1 || len(updatedIDs) != 1 || updatedIDs[0] != canonDiff {
		t.Fatalf("getByIDCalls=%d updatedIDs=%v, want 1 and [%s]", canonicalGetByIDCalls, updatedIDs, canonDiff)
	}
}

func TestMatchSiteModelsSkipsUnavailableModelsAndDoesNotRestoreArchived(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteID := uuid.New()
	activeCanonID := uuid.New()
	archivedCanonID := uuid.New()
	activeSiteModelID := uuid.New()
	unavailableSiteModelID := uuid.New()

	db := catalogTransactionPostgresGorm(t)
	canonicalUpdates := 0
	siteModelUpdates := 0

	models := []store.CanonicalModel{
		{ID: activeCanonID, ModelKey: "gpt-5", DisplayName: "GPT-5", Provider: "openai", Category: "chat", Status: "active"},
		{ID: archivedCanonID, ModelKey: "retired-custom", DisplayName: "retired-custom", Provider: "unknown", Category: "chat", Status: "archived", Capabilities: store.JSON(`{"auto_created":true,"source":"catalog_match"}`)},
	}
	siteModels := []store.SiteModel{
		{ID: activeSiteModelID, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: activeCanonID, Valid: true}, UpstreamName: "gpt-5", Status: "active", MatchSource: "auto", MatchConfidence: 100},
		{ID: unavailableSiteModelID, SiteID: siteID, CanonicalID: uuid.NullUUID{UUID: archivedCanonID, Valid: true}, UpstreamName: "retired-custom", Status: "unavailable", MatchSource: "auto", MatchConfidence: 100},
	}

	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			*dest = append([]store.CanonicalModel(nil), models...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			id, _ := extractUUIDClause(tx, "id")
			for _, m := range models {
				if m.ID == id {
					*dest = m
					tx.Statement.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.CanonicalModelAlias:
			*dest = nil
			tx.Statement.RowsAffected = 0
		case *[]store.SiteModel:
			*dest = append([]store.SiteModel(nil), siteModels...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *[]store.Site:
			*dest = []store.Site{{ID: siteID, Status: "active", Enabled: true}}
			tx.Statement.RowsAffected = 1
		}
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		switch tx.Statement.Dest.(type) {
		case *store.CanonicalModel:
			canonicalUpdates++
		case *store.SiteModel:
			siteModelUpdates++
		}
		tx.Statement.RowsAffected = 1
	})

	svc := NewService(catalogStoreWithGorm(t, db))
	matched, err := svc.MatchSiteModels(ctx, siteID)
	if err != nil {
		t.Fatalf("MatchSiteModels returned error: %v", err)
	}
	if len(matched) != 2 {
		t.Fatalf("matched count = %d, want 2", len(matched))
	}
	if canonicalUpdates != 0 || siteModelUpdates != 0 {
		t.Fatalf("writes canonical=%d siteModels=%d, want 0/0", canonicalUpdates, siteModelUpdates)
	}
}

func TestReconcileCanonicalCategoriesSkipsCatalogPricingSource(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	catalogA := uuid.New()
	catalogB := uuid.New()

	db := catalogPostgresGorm(t)
	siteModelQueries := 0
	canonicalUpdates := 0
	canonicals := []store.CanonicalModel{
		{ID: catalogA, ModelKey: "catalog-model-a", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceCatalog},
		{ID: catalogB, ModelKey: "catalog-model-b", Category: "chat", Status: "active", PricingSource: store.CanonicalPricingSourceCatalog},
	}

	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			*dest = append([]store.CanonicalModel(nil), canonicals...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			id, _ := extractUUIDClause(tx, "id")
			for _, m := range canonicals {
				if m.ID == id {
					*dest = m
					tx.Statement.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.SiteModel:
			siteModelQueries++
			*dest = []store.SiteModel{
				{ID: uuid.New(), CanonicalID: uuid.NullUUID{UUID: catalogA, Valid: true}, Capabilities: store.JSON(`{"supported_endpoint_types":["openai-image"]}`)},
				{ID: uuid.New(), CanonicalID: uuid.NullUUID{UUID: catalogB, Valid: true}, Capabilities: store.JSON(`{"supported_endpoint_types":["openai-image"]}`)},
			}
			tx.Statement.RowsAffected = 2
		}
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		canonicalUpdates++
		tx.Statement.RowsAffected = 1
	})

	if err := ReconcileCanonicalCategories(ctx, db, catalogA); err != nil {
		t.Fatalf("single ReconcileCanonicalCategories returned error: %v", err)
	}
	if err := ReconcileCanonicalCategories(ctx, db, catalogA, catalogB); err != nil {
		t.Fatalf("batch ReconcileCanonicalCategories returned error: %v", err)
	}
	if siteModelQueries != 0 || canonicalUpdates != 0 {
		t.Fatalf("siteModelQueries=%d canonicalUpdates=%d, want 0/0", siteModelQueries, canonicalUpdates)
	}
}
