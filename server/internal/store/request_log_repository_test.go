package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
)

func TestRequestLogListRecentCacheObservationsSelectsValidColumnsAndDeduplicates(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	apiKeyID := uuid.New()
	canonicalModelID := uuid.New()
	sharedID := uuid.New()
	legacyOlderID := uuid.New()
	legacyNewerID := uuid.New()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := since.Add(1 * time.Minute)
	t2 := since.Add(2 * time.Minute)
	t3 := since.Add(3 * time.Minute)

	db := storeRepositoryOfflineGorm(t)
	var requestLogsSQL string
	cacheQueries := 0
	requestLogQueries := 0

	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		callbacks.BuildQuerySQL(tx)
		switch dest := tx.Statement.Dest.(type) {
		case *[]CacheObservation:
			cacheQueries++
			*dest = []CacheObservation{{
				RequestLogID:     sharedID,
				APIKeyID:         apiKeyID,
				CanonicalModelID: canonicalModelID,
				Success:          true,
				PrefixHash:       "prefix-from-cache-table",
				SessionHash:      "session-from-cache-table",
				CacheDomainHash:  "domain-from-cache-table",
				CacheFingerprint: "fp-from-cache-table",
				LineageDepth:     2,
				ExpiresAt:        t2.Add(time.Hour),
				CreatedAt:        t2,
			}}
			tx.Statement.RowsAffected = 1
		case *[]requestLogEmbeddedCacheObservation:
			requestLogQueries++
			requestLogsSQL = tx.Statement.SQL.String()
			*dest = []requestLogEmbeddedCacheObservation{
				{
					ID:        legacyNewerID,
					Success:   true,
					Metadata:  JSON(`{"cache_observation":{"prefix_hash":"legacy-newer"}}`),
					CreatedAt: t3,
				},
				{
					ID:        sharedID,
					Success:   true,
					Metadata:  JSON(`{"cache_observation":{"prefix_hash":"duplicate-should-skip"}}`),
					CreatedAt: t2,
				},
				{
					ID:        legacyOlderID,
					Success:   true,
					Metadata:  JSON(`{"cache_observation":{"prefix_hash":"legacy-older"}}`),
					CreatedAt: t1,
				},
			}
			tx.Statement.RowsAffected = int64(len(*dest))
		default:
			tx.AddError(errors.New("unexpected query destination"))
		}
	})

	items, err := NewRequestLogRepository(db).ListRecentCacheObservations(ctx, apiKeyID, canonicalModelID, since, 5)
	if err != nil {
		t.Fatalf("ListRecentCacheObservations returned error: %v", err)
	}
	if cacheQueries != 1 || requestLogQueries != 1 {
		t.Fatalf("queries = (cache=%d, request_logs=%d), want (1, 1)", cacheQueries, requestLogQueries)
	}

	lowerSQL := strings.ToLower(requestLogsSQL)
	for _, wantCol := range []string{`"request_logs"."id"`, `"request_logs"."success"`, `"request_logs"."metadata"`, `"request_logs"."created_at"`, `from "request_logs"`} {
		if !strings.Contains(lowerSQL, wantCol) {
			t.Fatalf("generated request_logs query %q missing %q", requestLogsSQL, wantCol)
		}
	}
	for _, forbiddenCol := range []string{"request_log_id", "prefix_hash", "session_hash", "cache_domain_hash", "cache_fingerprint", "lineage_depth", "expires_at"} {
		if strings.Contains(lowerSQL, forbiddenCol) {
			t.Fatalf("generated request_logs query %q unexpectedly selected non-existent column %q", requestLogsSQL, forbiddenCol)
		}
	}

	if len(items) != 3 {
		t.Fatalf("len(items) = %d, want 3 (deduplicated): %#v", len(items), items)
	}
	if items[0].RequestLogID != legacyNewerID || !items[0].Success || string(items[0].Metadata) != `{"cache_observation":{"prefix_hash":"legacy-newer"}}` {
		t.Fatalf("items[0] = %#v, want legacy newer observation", items[0])
	}
	if items[1].RequestLogID != sharedID || items[1].PrefixHash != "prefix-from-cache-table" || items[1].LineageDepth != 2 {
		t.Fatalf("items[1] = %#v, want preserved cache_observations entry", items[1])
	}
	if items[2].RequestLogID != legacyOlderID || !items[2].Success || string(items[2].Metadata) != `{"cache_observation":{"prefix_hash":"legacy-older"}}` {
		t.Fatalf("items[2] = %#v, want legacy older observation", items[2])
	}
}

func TestRequestLogListRecentCacheObservationsSkipsFallbackWhenLimitSatisfied(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	apiKeyID := uuid.New()
	canonicalModelID := uuid.New()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	db := storeRepositoryOfflineGorm(t)
	requestLogQueries := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]CacheObservation:
			*dest = []CacheObservation{
				{RequestLogID: uuid.New(), Success: true, PrefixHash: "p1", CreatedAt: since.Add(2 * time.Minute)},
				{RequestLogID: uuid.New(), Success: true, PrefixHash: "p2", CreatedAt: since.Add(1 * time.Minute)},
			}
			tx.Statement.RowsAffected = 2
		case *[]requestLogEmbeddedCacheObservation:
			requestLogQueries++
		default:
			tx.AddError(errors.New("unexpected query destination"))
		}
	})

	items, err := NewRequestLogRepository(db).ListRecentCacheObservations(ctx, apiKeyID, canonicalModelID, since, 2)
	if err != nil {
		t.Fatalf("ListRecentCacheObservations returned error: %v", err)
	}
	if requestLogQueries != 0 {
		t.Fatalf("requestLogQueries = %d, want 0", requestLogQueries)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
}

func TestRequestLogSiteIDsWithRequestsUsesSingleDistinctBatchQuery(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	siteA := uuid.New()
	siteB := uuid.New()
	siteC := uuid.New()

	db := storeRepositoryOfflineGorm(t)
	queryCalls := 0
	var capturedSQL string
	var capturedVars []any

	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		callbacks.BuildQuerySQL(tx)
		queryCalls++
		capturedSQL = tx.Statement.SQL.String()
		capturedVars = append([]any(nil), tx.Statement.Vars...)
		dest, ok := tx.Statement.Dest.(*[]requestLogSiteIDRow)
		if !ok {
			tx.AddError(errors.New("unexpected SiteIDsWithRequests query destination"))
			return
		}
		*dest = []requestLogSiteIDRow{
			{SiteID: uuid.NullUUID{UUID: siteA, Valid: true}},
			{SiteID: uuid.NullUUID{UUID: siteC, Valid: true}},
			{SiteID: uuid.NullUUID{Valid: false}},
		}
		tx.Statement.RowsAffected = int64(len(*dest))
	})

	repo := NewRequestLogRepository(db)

	emptyResult, err := repo.SiteIDsWithRequests(ctx, []uuid.UUID{uuid.Nil, uuid.Nil})
	if err != nil {
		t.Fatalf("SiteIDsWithRequests empty returned error: %v", err)
	}
	if len(emptyResult) != 0 || queryCalls != 0 {
		t.Fatalf("empty input result=%#v queryCalls=%d, want empty and 0", emptyResult, queryCalls)
	}

	got, err := repo.SiteIDsWithRequests(ctx, []uuid.UUID{uuid.Nil, siteA, siteB, siteA, siteC, siteB})
	if err != nil {
		t.Fatalf("SiteIDsWithRequests returned error: %v", err)
	}
	if queryCalls != 1 {
		t.Fatalf("queryCalls = %d, want 1", queryCalls)
	}
	if len(capturedVars) != 3 {
		t.Fatalf("captured vars len = %d, want 3 unique site ids", len(capturedVars))
	}
	lowerSQL := strings.ToLower(capturedSQL)
	for _, wantPart := range []string{`distinct "site_id"`, `from "request_logs"`, `"site_id" in (`} {
		if !strings.Contains(lowerSQL, wantPart) {
			t.Fatalf("generated SiteIDsWithRequests query %q missing %q", capturedSQL, wantPart)
		}
	}
	if len(got) != 2 || !got[siteA] || got[siteB] || !got[siteC] {
		t.Fatalf("SiteIDsWithRequests result = %#v, want {%s:true, %s:true}", got, siteA, siteC)
	}
}

func TestRequestLogSiteIDsWithRequestsChunksLargeInput(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ids := make([]uuid.UUID, 505)
	for i := range ids {
		ids[i] = uuid.New()
	}

	db := storeRepositoryOfflineGorm(t)
	var batchSizes []int
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		callbacks.BuildQuerySQL(tx)
		batchSizes = append(batchSizes, len(tx.Statement.Vars))
		dest, ok := tx.Statement.Dest.(*[]requestLogSiteIDRow)
		if !ok {
			tx.AddError(errors.New("unexpected SiteIDsWithRequests query destination"))
			return
		}
		if len(batchSizes) == 1 {
			*dest = []requestLogSiteIDRow{{SiteID: uuid.NullUUID{UUID: ids[0], Valid: true}}}
		} else {
			*dest = []requestLogSiteIDRow{{SiteID: uuid.NullUUID{UUID: ids[504], Valid: true}}}
		}
		tx.Statement.RowsAffected = int64(len(*dest))
	})

	got, err := NewRequestLogRepository(db).SiteIDsWithRequests(ctx, ids)
	if err != nil {
		t.Fatalf("SiteIDsWithRequests chunked returned error: %v", err)
	}
	if len(batchSizes) != 2 || batchSizes[0] != 500 || batchSizes[1] != 5 {
		t.Fatalf("batchSizes = %#v, want [500 5]", batchSizes)
	}
	if len(got) != 2 || !got[ids[0]] || !got[ids[504]] {
		t.Fatalf("chunked result = %#v, want first and last site ids", got)
	}
}
