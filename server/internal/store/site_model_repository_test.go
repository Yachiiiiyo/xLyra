package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestSiteModelManualRecognizesManualMarkers(t *testing.T) {
	t.Parallel()

	if !SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{"manual":true}`))}) {
		t.Fatal("expected manual boolean marker to be recognized")
	}
	if !SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{"source":"manual"}`))}) {
		t.Fatal("expected manual source marker to be recognized")
	}
	if SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{"source":"newapi"}`))}) {
		t.Fatal("expected non-manual source to be ignored")
	}
	if SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{`))}) {
		t.Fatal("expected invalid capabilities JSON to be ignored")
	}
	if SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{"manual":false,"source":"newapi"}`))}) {
		t.Fatal("expected explicit false manual marker with non-manual source to be ignored")
	}
	if !SiteModelManual(SiteModel{Capabilities: JSON([]byte(`{"source":" Manual "}`))}) {
		t.Fatal("expected trimmed mixed-case manual source marker to be recognized")
	}
}

func TestCanonicalModelCreationMarkers(t *testing.T) {
	t.Parallel()

	manual := CanonicalModel{Capabilities: JSON([]byte(`{"manual_created":true,"source":"manual_create"}`))}
	if !CanonicalModelManualCreated(manual) {
		t.Fatal("expected manual canonical model marker to be recognized")
	}
	if canonicalModelAutoCreated(manual) {
		t.Fatal("manual canonical model should not be treated as auto-created")
	}

	auto := CanonicalModel{Capabilities: JSON([]byte(`{"auto_created":true,"source":"catalog_match"}`))}
	if CanonicalModelManualCreated(auto) {
		t.Fatal("auto-created canonical model should not be treated as manual")
	}
	if !canonicalModelAutoCreated(auto) {
		t.Fatal("expected auto-created canonical model marker to be recognized")
	}
}

func TestMergeCanonicalModelCapabilitiesPreservesManualCreatedMarker(t *testing.T) {
	t.Parallel()

	existing := CanonicalModel{Capabilities: JSON([]byte(`{"manual_created":true,"source":"manual_create"}`))}
	merged := mergeCanonicalModelCapabilities(existing, JSON([]byte(`{}`)))
	got := CanonicalModel{Capabilities: merged}

	if !CanonicalModelManualCreated(got) {
		t.Fatalf("expected merged capabilities to preserve manual marker, got %s", string(merged))
	}
	if canonicalModelAutoCreated(got) {
		t.Fatalf("expected merged capabilities to clear auto-created marker, got %s", string(merged))
	}

	preserved := mergeCanonicalModelCapabilities(
		CanonicalModel{Capabilities: JSON([]byte(`{"source":"catalog_match","note":"kept"}`))},
		JSON([]byte(`{"auto_created":true}`)),
	)
	var preservedValues map[string]any
	if err := json.Unmarshal(preserved, &preservedValues); err != nil {
		t.Fatalf("decode preserved capabilities: %v", err)
	}
	if preservedValues["source"] != "catalog_match" || preservedValues["auto_created"] != true {
		t.Fatalf("unexpected preserved capabilities merge: %s", preserved)
	}
}

func TestCanonicalModelCapabilitiesIgnoresInvalidJSON(t *testing.T) {
	t.Parallel()

	if got := canonicalModelCapabilities(CanonicalModel{}); len(got) != 0 {
		t.Fatalf("empty capabilities = %#v, want empty map", got)
	}
	if got := canonicalModelCapabilities(CanonicalModel{Capabilities: JSON([]byte(`{`))}); len(got) != 0 {
		t.Fatalf("invalid capabilities = %#v, want empty map", got)
	}
}

func TestSiteModelRepositoryUpdateCanonicalSkipsUnchangedSaveOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	modelID := uuid.New()
	canonicalID := uuid.New()
	matchedAt := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

	db := storeRepositoryOfflineGorm(t)
	saveCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*SiteModel)
		if !ok {
			tx.AddError(errors.New("unexpected site model query destination"))
			return
		}
		*dest = SiteModel{
			ID:              modelID,
			CanonicalID:     uuid.NullUUID{UUID: canonicalID, Valid: true},
			MatchSource:     "auto",
			MatchConfidence: 100,
			MatchedAt:       sql.NullTime{Time: matchedAt, Valid: true},
		}
		tx.Statement.RowsAffected = 1
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		saveCalls++
		tx.Statement.RowsAffected = 1
	})

	repo := NewSiteModelRepository(db)
	got, err := repo.UpdateCanonical(ctx, modelID, canonicalID, "auto", 100, matchedAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("UpdateCanonical unchanged returned error: %v", err)
	}
	if !got.CanonicalID.Valid || got.CanonicalID.UUID != canonicalID || saveCalls != 0 {
		t.Fatalf("unchanged UpdateCanonical saveCalls=%d got=%#v, want 0 saves", saveCalls, got)
	}

	updated, err := repo.UpdateCanonical(ctx, modelID, canonicalID, "manual", 100, matchedAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("UpdateCanonical source change returned error: %v", err)
	}
	if updated.MatchSource != "manual" || saveCalls != 1 {
		t.Fatalf("changed UpdateCanonical saveCalls=%d source=%q, want 1 save and manual", saveCalls, updated.MatchSource)
	}
}

func TestSiteModelRepositoryUpsertSkipsUnchangedSaveOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteID := uuid.New()
	modelID := uuid.New()

	db := storeRepositoryOfflineGorm(t)
	saveCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*SiteModel)
		if !ok {
			tx.AddError(errors.New("unexpected site model query destination"))
			return
		}
		*dest = SiteModel{
			ID:           modelID,
			SiteID:       siteID,
			UpstreamName: "gpt-5",
			DisplayName:  "GPT-5",
			Capabilities: JSON(`{ "b": 2, "a": 1 }`),
			Status:       "active",
		}
		tx.Statement.RowsAffected = 1
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		saveCalls++
		tx.Statement.RowsAffected = 1
	})

	repo := NewSiteModelRepository(db)
	got, err := repo.Upsert(ctx, UpsertSiteModelParams{
		SiteID:       siteID,
		UpstreamName: "gpt-5",
		DisplayName:  "GPT-5",
		Capabilities: JSON(`{"a":1,"b":2}`),
		Status:       "active",
	})
	if err != nil {
		t.Fatalf("Upsert unchanged returned error: %v", err)
	}
	if got.ID != modelID || saveCalls != 0 {
		t.Fatalf("unchanged Upsert saveCalls=%d id=%s, want 0 saves", saveCalls, got.ID)
	}

	changed, err := repo.Upsert(ctx, UpsertSiteModelParams{
		SiteID:       siteID,
		UpstreamName: "gpt-5",
		DisplayName:  "GPT-5 Updated",
		Capabilities: JSON(`{"a":1,"b":2}`),
		Status:       "active",
	})
	if err != nil {
		t.Fatalf("Upsert changed returned error: %v", err)
	}
	if changed.DisplayName != "GPT-5 Updated" || saveCalls != 1 {
		t.Fatalf("changed Upsert saveCalls=%d display=%q, want 1 save", saveCalls, changed.DisplayName)
	}
}

func TestSiteModelRepositoryMarkUnavailableExceptSkipsAlreadyUnavailableOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteID := uuid.New()
	db := storeRepositoryOfflineGorm(t)
	var savedNames []string
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*[]SiteModel)
		if !ok {
			tx.AddError(errors.New("unexpected site model list destination"))
			return
		}
		*dest = []SiteModel{
			{ID: uuid.New(), SiteID: siteID, UpstreamName: "already-unavailable", Status: "unavailable"},
			{ID: uuid.New(), SiteID: siteID, UpstreamName: "still-active", Status: "active"},
			{ID: uuid.New(), SiteID: siteID, UpstreamName: "seen-model", Status: "active"},
		}
		tx.Statement.RowsAffected = int64(len(*dest))
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		if item, ok := tx.Statement.Dest.(*SiteModel); ok {
			savedNames = append(savedNames, item.UpstreamName)
		}
		tx.Statement.RowsAffected = 1
	})

	if err := NewSiteModelRepository(db).MarkUnavailableExcept(ctx, siteID, []string{"seen-model"}); err != nil {
		t.Fatalf("MarkUnavailableExcept returned error: %v", err)
	}
	if len(savedNames) != 1 || savedNames[0] != "still-active" {
		t.Fatalf("savedNames = %#v, want only still-active", savedNames)
	}
}

func TestSiteModelRepositoryListByCanonicalIDsUsesInClauseOffline(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idA := uuid.New()
	idB := uuid.New()
	db := storeRepositoryOfflineGorm(t)
	queryCalls := 0
	var capturedValues []any
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		queryCalls++
		dest, ok := tx.Statement.Dest.(*[]SiteModel)
		if !ok {
			tx.AddError(errors.New("unexpected site model batch destination"))
			return
		}
		if where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where); ok {
			for _, expr := range where.Exprs {
				if inExpr, ok := expr.(clause.IN); ok {
					capturedValues = append([]any(nil), inExpr.Values...)
				}
			}
		}
		*dest = []SiteModel{
			{ID: uuid.New(), UpstreamName: "z-model", CanonicalID: uuid.NullUUID{UUID: idA, Valid: true}},
			{ID: uuid.New(), UpstreamName: "a-model", CanonicalID: uuid.NullUUID{UUID: idB, Valid: true}},
		}
		tx.Statement.RowsAffected = 2
	})

	repo := NewSiteModelRepository(db)
	empty, err := repo.ListByCanonicalIDs(ctx, []uuid.UUID{uuid.Nil})
	if err != nil || len(empty) != 0 || queryCalls != 0 {
		t.Fatalf("empty ListByCanonicalIDs = %v, %v, queries=%d; want empty with 0 queries", empty, err, queryCalls)
	}

	got, err := repo.ListByCanonicalIDs(ctx, []uuid.UUID{idA, idA, idB})
	if err != nil {
		t.Fatalf("ListByCanonicalIDs returned error: %v", err)
	}
	if len(got) != 2 || got[0].UpstreamName != "a-model" || queryCalls != 1 || len(capturedValues) != 2 {
		t.Fatalf("ListByCanonicalIDs got=%#v queries=%d values=%d", got, queryCalls, len(capturedValues))
	}
}
