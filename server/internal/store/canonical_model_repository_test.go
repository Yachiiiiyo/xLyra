package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	gormcallbacks "gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
)

func TestCanonicalModelRepositoryGetByKeyUsesIndexedFilterAndLimitOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	gpt5ID := uuid.New()
	rows := []CanonicalModel{
		{ID: gpt5ID, ModelKey: "gpt-5", Status: "active"},
	}

	db := storeRepositoryOfflineGorm(t)
	var executedSQL []string
	var executedVars [][]any
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		gormcallbacks.BuildQuerySQL(tx)
		executedSQL = append(executedSQL, tx.Statement.SQL.String())
		executedVars = append(executedVars, append([]any(nil), tx.Statement.Vars...))

		dest, ok := tx.Statement.Dest.(*[]CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected canonical model destination"))
			return
		}
		var targetKey string
		if where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where); ok {
			for _, expr := range where.Exprs {
				if eq, ok := expr.(clause.Eq); ok {
					if col, ok := eq.Column.(clause.Column); ok && col.Name == "model_key" {
						targetKey, _ = eq.Value.(string)
					}
				}
			}
		}
		var matched []CanonicalModel
		for _, item := range rows {
			if item.ModelKey == targetKey {
				matched = append(matched, item)
			}
		}
		*dest = matched
		tx.Statement.RowsAffected = int64(len(matched))
	})

	repo := NewCanonicalModelRepository(db)

	got, err := repo.GetByKey(ctx, "gpt-5")
	if err != nil {
		t.Fatalf("GetByKey exact hit returned error: %v", err)
	}
	if got.ID != gpt5ID {
		t.Fatalf("GetByKey exact hit id = %s, want %s", got.ID, gpt5ID)
	}
	if len(executedSQL) != 1 {
		t.Fatalf("exact hit query count = %d, want 1", len(executedSQL))
	}
	lowerSQL := strings.ToLower(executedSQL[0])
	if !strings.Contains(lowerSQL, `"canonical_models"."model_key" = $1`) || !strings.Contains(lowerSQL, "limit $2") || len(executedVars[0]) != 2 || executedVars[0][0] != "gpt-5" || executedVars[0][1] != 1 {
		t.Fatalf("exact hit sql = %q vars = %v, want indexed model_key filter with limit 1", executedSQL[0], executedVars[0])
	}

	executedSQL = nil
	executedVars = nil
	if _, err := repo.GetByKey(ctx, "missing-model"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("GetByKey miss error = %v, want gorm.ErrRecordNotFound", err)
	}
	if len(executedSQL) != 1 {
		t.Fatalf("lowercase miss query count = %d, want 1 indexed lookup with no fallback scan", len(executedSQL))
	}
	if lower := strings.ToLower(executedSQL[0]); !strings.Contains(lower, `"canonical_models"."model_key" = $1`) || !strings.Contains(lower, "limit $2") || len(executedVars[0]) != 2 || executedVars[0][0] != "missing-model" || executedVars[0][1] != 1 {
		t.Fatalf("miss sql = %q vars = %v, want indexed model_key filter with limit 1", executedSQL[0], executedVars[0])
	}

	executedSQL = nil
	executedVars = nil
	gotMixed, err := repo.GetByKey(ctx, "GPT-5")
	if err != nil {
		t.Fatalf("GetByKey mixed-case lookup returned error: %v", err)
	}
	if gotMixed.ID != gpt5ID {
		t.Fatalf("GetByKey mixed-case id = %s, want %s", gotMixed.ID, gpt5ID)
	}
	if len(executedSQL) != 2 || len(executedVars) != 2 || executedVars[0][0] != "GPT-5" || executedVars[1][0] != "gpt-5" {
		t.Fatalf("mixed-case queries = %v vars = %v, want exact then lower", executedSQL, executedVars)
	}

	executedSQL = nil
	if _, err := repo.GetByKey(ctx, ""); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("GetByKey empty error = %v, want gorm.ErrRecordNotFound", err)
	}
	if len(executedSQL) != 0 {
		t.Fatalf("empty key query count = %d, want 0", len(executedSQL))
	}
}

func TestCanonicalModelRepositorySyncUpsertSkipsUnchangedSaveOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	modelID := uuid.New()
	syncedAt := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	existing := CanonicalModel{
		ID:                     modelID,
		ModelKey:               "gpt-5",
		DisplayName:            "GPT-5",
		Provider:               "openai",
		Category:               "chat",
		Capabilities:           JSON(`{ "vision": true, "reasoning": true }`),
		Status:                 "active",
		InputPrice:             sql.NullFloat64{Float64: 1.25, Valid: true},
		OutputPrice:            sql.NullFloat64{Float64: 10.0, Valid: true},
		PricingVariants:        JSON(`{ "tier": "standard", "unit": "token" }`),
		SupportedEndpointTypes: JSON(`["openai", "openai-response"]`),
		Modalities:             JSON(`["text", "image"]`),
		ContextWindow:          sql.NullInt32{Int32: 200000, Valid: true},
		MaxOutputTokens:        sql.NullInt32{Int32: 32000, Valid: true},
		PricingSource:          CanonicalPricingSourceCatalog,
		LastPricingSyncedAt:    sql.NullTime{Time: syncedAt, Valid: true},
	}

	db := storeRepositoryOfflineGorm(t)
	saveCalls := 0
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		saveCalls++
		tx.Statement.RowsAffected = 1
	})

	repo := NewCanonicalModelRepository(db)
	params := UpsertCanonicalModelParams{
		ModelKey:               "gpt-5",
		DisplayName:            "GPT-5",
		Provider:               "openai",
		Category:               "chat",
		Capabilities:           JSON(`{"reasoning":true,"vision":true}`),
		Status:                 "active",
		InputPrice:             sql.NullFloat64{Float64: 1.25, Valid: true},
		OutputPrice:            sql.NullFloat64{Float64: 10.0, Valid: true},
		PricingVariants:        JSON(`{"unit":"token","tier":"standard"}`),
		SupportedEndpointTypes: JSON(`["openai","openai-response"]`),
		Modalities:             JSON(`["text","image"]`),
		ContextWindow:          sql.NullInt32{Int32: 200000, Valid: true},
		MaxOutputTokens:        sql.NullInt32{Int32: 32000, Valid: true},
		PricingSource:          CanonicalPricingSourceCatalog,
		LastPricingSyncedAt:    sql.NullTime{Time: syncedAt.Add(time.Hour), Valid: true},
	}

	unchanged, err := repo.SyncUpsertExisting(ctx, existing, params)
	if err != nil {
		t.Fatalf("SyncUpsertExisting unchanged returned error: %v", err)
	}
	if unchanged.ID != modelID || saveCalls != 0 {
		t.Fatalf("unchanged sync saved=%d id=%s, want 0 saves", saveCalls, unchanged.ID)
	}

	params.OutputPrice = sql.NullFloat64{Float64: 12.0, Valid: true}
	changed, err := repo.SyncUpsertExisting(ctx, existing, params)
	if err != nil {
		t.Fatalf("SyncUpsertExisting changed returned error: %v", err)
	}
	if changed.OutputPrice.Float64 != 12.0 || saveCalls != 1 {
		t.Fatalf("changed sync saved=%d price=%v, want 1 save and 12.0", saveCalls, changed.OutputPrice)
	}
}

func TestCanonicalModelRepositoryCreateAliasSkipsUnchangedSaveOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	canonicalID := uuid.New()
	aliasID := uuid.New()
	db := storeRepositoryOfflineGorm(t)
	queryCalls := 0
	saveCalls := 0
	createCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		queryCalls++
		dest, ok := tx.Statement.Dest.(*CanonicalModelAlias)
		if !ok {
			tx.AddError(errors.New("unexpected alias query destination"))
			return
		}
		*dest = CanonicalModelAlias{
			ID:               aliasID,
			CanonicalModelID: canonicalID,
			Alias:            "gpt-5-latest",
			NormalizedAlias:  "gpt-5-latest",
			Source:           "catalog",
		}
		tx.Statement.RowsAffected = 1
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		saveCalls++
		tx.Statement.RowsAffected = 1
	})
	storeReplaceCreateCallback(t, db, func(tx *gorm.DB) {
		createCalls++
		tx.Statement.RowsAffected = 1
	})

	repo := NewCanonicalModelRepository(db)
	got, err := repo.CreateAlias(ctx, CreateCanonicalModelAliasParams{
		CanonicalModelID: canonicalID,
		Alias:            "gpt-5-latest",
		NormalizedAlias:  "gpt-5-latest",
		Source:           "catalog",
	})
	if err != nil {
		t.Fatalf("CreateAlias unchanged returned error: %v", err)
	}
	if got.ID != aliasID || queryCalls != 1 || saveCalls != 0 || createCalls != 0 {
		t.Fatalf("unchanged alias queries=%d saves=%d creates=%d, want 1/0/0", queryCalls, saveCalls, createCalls)
	}

	otherCanonicalID := uuid.New()
	updated, err := repo.CreateAlias(ctx, CreateCanonicalModelAliasParams{
		CanonicalModelID: otherCanonicalID,
		Alias:            "gpt-5-latest",
		NormalizedAlias:  "gpt-5-latest",
		Source:           "catalog",
	})
	if err != nil {
		t.Fatalf("CreateAlias changed returned error: %v", err)
	}
	if updated.CanonicalModelID != otherCanonicalID || saveCalls != 1 {
		t.Fatalf("changed alias canonical=%s saves=%d, want %s and 1", updated.CanonicalModelID, saveCalls, otherCanonicalID)
	}
}

func TestCanonicalModelRepositoryUpdateCategoryProviderAndArchiveSkipUnchangedSaveOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	modelID := uuid.New()
	current := CanonicalModel{
		ID:       modelID,
		ModelKey: "gpt-5",
		Provider: "openai",
		Category: "chat",
		Status:   "archived",
	}

	db := storeRepositoryOfflineGorm(t)
	saveCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected canonical query destination"))
			return
		}
		*dest = current
		tx.Statement.RowsAffected = 1
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		saveCalls++
		tx.Statement.RowsAffected = 1
	})

	repo := NewCanonicalModelRepository(db)
	if _, err := repo.UpdateCategory(ctx, modelID, "chat"); err != nil {
		t.Fatalf("UpdateCategory unchanged error: %v", err)
	}
	if _, err := repo.UpdateProvider(ctx, modelID, "openai"); err != nil {
		t.Fatalf("UpdateProvider unchanged error: %v", err)
	}
	if _, err := repo.Archive(ctx, modelID); err != nil {
		t.Fatalf("Archive unchanged error: %v", err)
	}
	if saveCalls != 0 {
		t.Fatalf("saveCalls = %d, want 0 for unchanged category/provider/archive", saveCalls)
	}
}

func TestCanonicalModelRepositoryListByIDsBatchesWithInClauseOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idA := uuid.New()
	idB := uuid.New()

	db := storeRepositoryOfflineGorm(t)
	queryCalls := 0
	var capturedValues []any
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		queryCalls++
		dest, ok := tx.Statement.Dest.(*[]CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected list by ids destination"))
			return
		}
		if where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where); ok {
			for _, expr := range where.Exprs {
				if inExpr, ok := expr.(clause.IN); ok {
					capturedValues = append([]any(nil), inExpr.Values...)
				}
			}
		}
		*dest = []CanonicalModel{
			{ID: idA, ModelKey: "model-a"},
			{ID: idB, ModelKey: "model-b"},
		}
		tx.Statement.RowsAffected = 2
	})

	repo := NewCanonicalModelRepository(db)
	empty, err := repo.ListByIDs(ctx, []uuid.UUID{uuid.Nil})
	if err != nil || len(empty) != 0 || queryCalls != 0 {
		t.Fatalf("empty ListByIDs = %v, %v, queries=%d; want empty with 0 queries", empty, err, queryCalls)
	}

	got, err := repo.ListByIDs(ctx, []uuid.UUID{idA, uuid.Nil, idA, idB})
	if err != nil {
		t.Fatalf("ListByIDs returned error: %v", err)
	}
	if len(got) != 2 || queryCalls != 1 || len(capturedValues) != 2 {
		t.Fatalf("ListByIDs got=%d queries=%d inValues=%d, want 2/1/2", len(got), queryCalls, len(capturedValues))
	}
}
