package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

func TestApplySiteSyncJobFinishRequeuesRequestedRerun(t *testing.T) {
	activeKey := "api_key_refresh:site:credential"
	job := SiteSyncJob{
		ID:             uuid.New(),
		Status:         SiteSyncJobStatusRunning,
		ActiveKey:      &activeKey,
		RerunRequested: true,
		StartedAt:      sql.NullTime{Time: time.Now(), Valid: true},
	}

	applySiteSyncJobFinish(&job, SiteSyncJobStatusSucceeded, "", time.Now())

	if job.Status != SiteSyncJobStatusQueued || job.ActiveKey == nil || *job.ActiveKey != activeKey {
		t.Fatalf("rerun job = %#v", job)
	}
	if job.RerunRequested || job.StartedAt.Valid || job.FinishedAt.Valid || job.Error.Valid {
		t.Fatalf("rerun job retained terminal fields = %#v", job)
	}
}

func TestApplySiteSyncJobFinishCompletesWithoutRerun(t *testing.T) {
	activeKey := "site_refresh:site"
	finishedAt := time.Now()
	job := SiteSyncJob{
		ID:        uuid.New(),
		Status:    SiteSyncJobStatusRunning,
		ActiveKey: &activeKey,
	}

	applySiteSyncJobFinish(&job, SiteSyncJobStatusFailed, "upstream unavailable", finishedAt)

	if job.Status != SiteSyncJobStatusFailed || job.ActiveKey != nil {
		t.Fatalf("finished job = %#v", job)
	}
	if !job.Error.Valid || job.Error.String != "upstream unavailable" || !job.FinishedAt.Valid || !job.FinishedAt.Time.Equal(finishedAt) {
		t.Fatalf("finished job fields = %#v", job)
	}
}

type siteSyncTxStats struct {
	begins    atomic.Int64
	commits   atomic.Int64
	rollbacks atomic.Int64
}

type siteSyncTxConnector struct {
	stats *siteSyncTxStats
}

func (c siteSyncTxConnector) Connect(context.Context) (driver.Conn, error) {
	return siteSyncTxConn{stats: c.stats}, nil
}

func (siteSyncTxConnector) Driver() driver.Driver {
	return siteSyncTxDriver{}
}

type siteSyncTxDriver struct{}

func (siteSyncTxDriver) Open(string) (driver.Conn, error) {
	return siteSyncTxConn{stats: &siteSyncTxStats{}}, nil
}

type siteSyncTxConn struct {
	stats *siteSyncTxStats
}

func (siteSyncTxConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("site sync test driver only tracks transactions")
}

func (siteSyncTxConn) Close() error {
	return nil
}

func (c siteSyncTxConn) Begin() (driver.Tx, error) {
	c.stats.begins.Add(1)
	return siteSyncTx{stats: c.stats}, nil
}

func (c siteSyncTxConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.stats.begins.Add(1)
	return siteSyncTx{stats: c.stats}, nil
}

type siteSyncTx struct {
	stats *siteSyncTxStats
}

func (t siteSyncTx) Commit() error {
	t.stats.commits.Add(1)
	return nil
}

func (t siteSyncTx) Rollback() error {
	t.stats.rollbacks.Add(1)
	return nil
}

func newSiteSyncTrackedGorm(t *testing.T) (*gorm.DB, *siteSyncTxStats) {
	t.Helper()

	stats := &siteSyncTxStats{}
	sqlDB := sql.OpenDB(siteSyncTxConnector{stats: stats})
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open site sync tracked gorm db: %v", err)
	}
	return db, stats
}

func TestSiteSyncJobClaimNextEmptyQueueSkipsTransactionAndRollback(t *testing.T) {
	t.Parallel()

	db, stats := newSiteSyncTrackedGorm(t)
	probeCalls := 0
	claimCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]siteSyncJobProbe:
			probeCalls++
			*dest = nil
			tx.Statement.RowsAffected = 0
		case *SiteSyncJob:
			claimCalls++
			tx.AddError(gorm.ErrRecordNotFound)
		default:
			tx.AddError(errors.New("unexpected site sync job query destination"))
		}
	})

	claimed, ok, err := NewSiteSyncJobRepository(db).ClaimNext(t.Context(), time.Now())
	if err != nil {
		t.Fatalf("ClaimNext returned error: %v", err)
	}
	if ok || !reflect.DeepEqual(claimed, SiteSyncJob{}) {
		t.Fatalf("ClaimNext = (%#v, %v), want zero and false", claimed, ok)
	}
	if probeCalls != 1 || claimCalls != 0 {
		t.Fatalf("calls = (probe=%d, claim=%d), want (1, 0)", probeCalls, claimCalls)
	}
	if stats.begins.Load() != 0 || stats.commits.Load() != 0 || stats.rollbacks.Load() != 0 {
		t.Fatalf("tx stats = (begins=%d, commits=%d, rollbacks=%d), want (0, 0, 0)",
			stats.begins.Load(), stats.commits.Load(), stats.rollbacks.Load())
	}
}

func TestSiteSyncJobClaimNextRaceLostCommitsWithoutRollback(t *testing.T) {
	t.Parallel()

	db, stats := newSiteSyncTrackedGorm(t)
	probeID := uuid.New()
	probeCalls := 0
	claimCalls := 0
	updateCalls := 0
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]siteSyncJobProbe:
			probeCalls++
			*dest = []siteSyncJobProbe{{ID: probeID}}
			tx.Statement.RowsAffected = 1
		case *SiteSyncJob:
			claimCalls++
			lockClause, ok := tx.Statement.Clauses[clause.Locking{}.Name()]
			if !ok {
				tx.AddError(errors.New("expected locking clause on claim"))
				return
			}
			locking, ok := lockClause.Expression.(clause.Locking)
			if !ok || locking.Strength != clause.LockingStrengthUpdate || locking.Options != clause.LockingOptionsSkipLocked {
				tx.AddError(errors.New("unexpected locking options on claim"))
				return
			}
			tx.AddError(gorm.ErrRecordNotFound)
		default:
			tx.AddError(errors.New("unexpected site sync job query destination"))
		}
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		updateCalls++
		tx.Statement.RowsAffected = 1
	})

	claimed, ok, err := NewSiteSyncJobRepository(db).ClaimNext(t.Context(), time.Now())
	if err != nil {
		t.Fatalf("ClaimNext race-lost returned error: %v", err)
	}
	if ok || !reflect.DeepEqual(claimed, SiteSyncJob{}) {
		t.Fatalf("ClaimNext race-lost = (%#v, %v), want zero and false", claimed, ok)
	}
	if probeCalls != 1 || claimCalls != 1 || updateCalls != 0 {
		t.Fatalf("calls = (probe=%d, claim=%d, update=%d), want (1, 1, 0)", probeCalls, claimCalls, updateCalls)
	}
	if stats.begins.Load() != 1 || stats.commits.Load() != 1 || stats.rollbacks.Load() != 0 {
		t.Fatalf("tx stats = (begins=%d, commits=%d, rollbacks=%d), want (1, 1, 0)",
			stats.begins.Load(), stats.commits.Load(), stats.rollbacks.Load())
	}
}

func TestSiteSyncJobClaimNextClaimsQueuedJobAndCommits(t *testing.T) {
	t.Parallel()

	db, stats := newSiteSyncTrackedGorm(t)
	jobID := uuid.New()
	siteID := uuid.New()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	var saved SiteSyncJob

	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]siteSyncJobProbe:
			*dest = []siteSyncJobProbe{{ID: jobID}}
			tx.Statement.RowsAffected = 1
		case *SiteSyncJob:
			*dest = SiteSyncJob{
				ID:         jobID,
				Kind:       SiteSyncJobKindSiteRefresh,
				SiteID:     siteID,
				Status:     SiteSyncJobStatusQueued,
				Attempts:   1,
				FinishedAt: sql.NullTime{Time: now.Add(-time.Minute), Valid: true},
				Error:      sql.NullString{String: "prior error", Valid: true},
			}
			tx.Statement.RowsAffected = 1
		default:
			tx.AddError(errors.New("unexpected site sync job query destination"))
		}
	})
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*SiteSyncJob)
		if !ok {
			tx.AddError(errors.New("unexpected site sync job update destination"))
			return
		}
		saved = *dest
		tx.Statement.RowsAffected = 1
	})

	claimed, ok, err := NewSiteSyncJobRepository(db).ClaimNext(t.Context(), now)
	if err != nil {
		t.Fatalf("ClaimNext returned error: %v", err)
	}
	if !ok || claimed.ID != jobID || claimed.Status != SiteSyncJobStatusRunning || claimed.Attempts != 2 {
		t.Fatalf("claimed = (%#v, %v), want running job with attempts=2", claimed, ok)
	}
	if !claimed.StartedAt.Valid || !claimed.StartedAt.Time.Equal(now) || claimed.FinishedAt.Valid || claimed.Error.Valid {
		t.Fatalf("claimed timestamps/error = %#v", claimed)
	}
	if saved.ID != jobID || saved.Status != SiteSyncJobStatusRunning || saved.Attempts != 2 {
		t.Fatalf("saved job = %#v", saved)
	}
	if stats.begins.Load() != 1 || stats.commits.Load() != 1 || stats.rollbacks.Load() != 0 {
		t.Fatalf("tx stats = (begins=%d, commits=%d, rollbacks=%d), want (1, 1, 0)",
			stats.begins.Load(), stats.commits.Load(), stats.rollbacks.Load())
	}
}
