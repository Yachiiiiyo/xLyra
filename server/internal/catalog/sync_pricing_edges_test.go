package catalog

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestSyncCatalogModelDoesNotDeriveCacheRatiosFromCost(t *testing.T) {
	t.Parallel()

	db := catalogPostgresGorm(t)
	var saved store.CanonicalModel
	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			*dest = nil
			tx.Statement.RowsAffected = 0
		default:
			tx.AddError(errors.New("unexpected catalog query destination"))
		}
	})
	replaceCatalogCreateCallback(t, db, func(tx *gorm.DB) {
		model, ok := tx.Statement.Dest.(*store.CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected catalog create destination"))
			return
		}
		saved = *model
		tx.Statement.RowsAffected = 1
	})

	inputPrice := 3.0
	err := (&SyncService{}).syncCatalogModel(context.Background(), store.NewCanonicalModelRepository(db), "anthropic", "claude-test", catalogModel{
		ModelKey:   "claude-test",
		InputPrice: &inputPrice,
		Cost: map[string]any{
			"cache_read":     0.3,
			"cache_write":    3.75,
			"cache_write_1h": 6.0,
		},
	})
	if err != nil {
		t.Fatalf("syncCatalogModel returned error: %v", err)
	}
	if saved.CacheReadRatio.Valid || saved.CacheWriteRatio.Valid || saved.CacheWrite1hRatio.Valid {
		t.Fatalf("cache ratios = %#v, want all absent when upstream ratios are absent", saved)
	}
}

func TestSyncCatalogModelPersistsAllUpstreamPricingFields(t *testing.T) {
	t.Parallel()

	db := catalogPostgresGorm(t)
	var saved store.CanonicalModel
	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*[]store.CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected catalog query destination"))
			return
		}
		*dest = nil
		tx.Statement.RowsAffected = 0
	})
	replaceCatalogCreateCallback(t, db, func(tx *gorm.DB) {
		model, ok := tx.Statement.Dest.(*store.CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected catalog create destination"))
			return
		}
		saved = *model
		tx.Statement.RowsAffected = 1
	})

	inputPrice := 3.25
	outputPrice := 16.5
	cacheReadRatio := 0.125
	cacheWriteRatio := 1.375
	cacheWrite1hRatio := 2.25
	err := (&SyncService{}).syncCatalogModel(context.Background(), store.NewCanonicalModelRepository(db), "anthropic", "claude-test", catalogModel{
		ModelKey:          "claude-test",
		InputPrice:        &inputPrice,
		OutputPrice:       &outputPrice,
		CacheReadRatio:    &cacheReadRatio,
		CacheWriteRatio:   &cacheWriteRatio,
		CacheWrite1hRatio: &cacheWrite1hRatio,
		Cost: map[string]any{
			"input":          99.0,
			"output":         100.0,
			"cache_read":     98.0,
			"cache_write":    97.0,
			"cache_write_1h": 96.0,
		},
	})
	if err != nil {
		t.Fatalf("syncCatalogModel returned error: %v", err)
	}
	if saved.InputPrice.Float64 != inputPrice || !saved.InputPrice.Valid || saved.OutputPrice.Float64 != outputPrice || !saved.OutputPrice.Valid ||
		saved.CacheReadRatio.Float64 != cacheReadRatio || !saved.CacheReadRatio.Valid ||
		saved.CacheWriteRatio.Float64 != cacheWriteRatio || !saved.CacheWriteRatio.Valid ||
		saved.CacheWrite1hRatio.Float64 != cacheWrite1hRatio || !saved.CacheWrite1hRatio.Valid {
		t.Fatalf("saved pricing = %#v, want exact upstream fields", saved)
	}
}

func TestSyncAllPreloadsCanonicalModelsAndSkipsUnchangedWrites(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	unchangedID := uuid.New()
	alreadyArchivedID := uuid.New()
	removedActiveID := uuid.New()
	syncedAt := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

	models := []store.CanonicalModel{
		{
			ID:                     unchangedID,
			ModelKey:               "gpt-5",
			DisplayName:            "GPT-5",
			Provider:               "openai",
			Category:               "chat",
			Capabilities:           store.JSON(`{}`),
			Status:                 "active",
			InputPrice:             sql.NullFloat64{Float64: 1.25, Valid: true},
			OutputPrice:            sql.NullFloat64{Float64: 10.0, Valid: true},
			PricingVariants:        store.JSON(`{}`),
			SupportedEndpointTypes: store.JSON(`["openai"]`),
			Modalities:             store.JSON(`["text"]`),
			PricingSource:          store.CanonicalPricingSourceCatalog,
			LastPricingSyncedAt:    sql.NullTime{Time: syncedAt, Valid: true},
		},
		{
			ID:            alreadyArchivedID,
			ModelKey:      "old-archived",
			Provider:      "openai",
			Category:      "chat",
			Status:        "archived",
			PricingSource: store.CanonicalPricingSourceCatalog,
		},
		{
			ID:            removedActiveID,
			ModelKey:      "removed-active",
			Provider:      "openai",
			Category:      "chat",
			Status:        "active",
			PricingSource: store.CanonicalPricingSourceCatalog,
		},
	}
	aliases := []store.CanonicalModelAlias{
		{
			ID:               uuid.New(),
			CanonicalModelID: unchangedID,
			Alias:            "gpt-5-latest",
			NormalizedAlias:  "gpt-5-latest",
			Source:           "catalog",
		},
	}

	db := catalogTransactionPostgresGorm(t)
	keyLookups := 0
	aliasSingleLookups := 0
	var savedModelIDs []uuid.UUID
	aliasWrites := 0
	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			if _, ok := extractStringClause(tx, "model_key"); ok {
				keyLookups++
			}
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
			*dest = append([]store.CanonicalModelAlias(nil), aliases...)
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModelAlias:
			aliasSingleLookups++
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.SiteModel:
			*dest = nil
			tx.Statement.RowsAffected = 0
		default:
			tx.AddError(errors.New("unexpected sync query destination"))
		}
	})
	replaceCatalogCreateCallback(t, db, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*store.CanonicalModelAlias); ok {
			aliasWrites++
		}
		tx.Statement.RowsAffected = 1
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		switch item := tx.Statement.Dest.(type) {
		case *store.CanonicalModel:
			savedModelIDs = append(savedModelIDs, item.ID)
			for i := range models {
				if models[i].ID == item.ID {
					models[i] = *item
				}
			}
		case *store.CanonicalModelAlias:
			aliasWrites++
		}
		tx.Statement.RowsAffected = 1
	})

	body := `{"schema_version":1,"catalog_version":"v1","updated_at":"2026-12-14T00:00:00Z","brands":{"openai":{"models":{"gpt-5":{"model_key":"gpt-5","display_name":"GPT-5","provider":"openai","category":"chat","status":"active","input_price":1.25,"output_price":10,"supported_endpoint_types":["openai"],"modalities":["text"],"aliases":["gpt-5-latest"]}}}}}`
	svc := &SyncService{
		db:     catalogStoreWithGorm(t, db),
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		client: &http.Client{Transport: catalogSyncRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})},
	}

	if err := svc.SyncAll(ctx); err != nil {
		t.Fatalf("SyncAll returned error: %v", err)
	}
	if keyLookups != 0 {
		t.Fatalf("keyLookups = %d, want 0 (preloaded once)", keyLookups)
	}
	if aliasSingleLookups != 0 || aliasWrites != 0 {
		t.Fatalf("alias singleLookups=%d writes=%d, want 0/0", aliasSingleLookups, aliasWrites)
	}
	if len(savedModelIDs) != 1 || savedModelIDs[0] != removedActiveID {
		t.Fatalf("savedModelIDs = %v, want only removedActiveID (%s)", savedModelIDs, removedActiveID)
	}
}
