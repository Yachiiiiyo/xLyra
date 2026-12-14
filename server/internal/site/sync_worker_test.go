package site

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestSyncWorkerNotifyWakesIdleLoopImmediately(t *testing.T) {
	t.Parallel()

	polled := make(chan time.Time, 16)
	var polls atomic.Int32
	db := siteTransactionPostgresGorm(t)
	siteReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*store.SiteSyncJob); ok {
			polls.Add(1)
			select {
			case polled <- time.Now():
			default:
			}
			return
		}
		if _, ok := tx.Statement.Dest.(*store.SiteSyncJob); ok {
			polls.Add(1)
			select {
			case polled <- time.Now():
			default:
			}
			tx.AddError(gorm.ErrRecordNotFound)
			return
		}
		tx.AddError(gorm.ErrRecordNotFound)
	})

	svc := NewService(siteStoreWithGorm(t, db), siteTestMasterKey)
	worker := NewSyncWorker(svc, nil, nil)
	worker.pollInterval = 5 * time.Second
	worker.maxPollInterval = 5 * time.Second

	var nilWorker *SyncWorker
	nilWorker.Notify()
	worker.Notify()
	worker.Notify()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.runJobLoop(ctx)
	}()

	select {
	case <-polled:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("timed out waiting for initial sync worker poll")
	}

	select {
	case <-polled:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("timed out waiting for buffered notify poll")
	}

	start := time.Now()
	svc.notifySyncJobEnqueued()

	select {
	case wakeAt := <-polled:
		if elapsed := wakeAt.Sub(start); elapsed > 500*time.Millisecond {
			cancel()
			t.Fatalf("sync worker wakeup took %s, want immediate wakeup well before %s", elapsed, worker.pollInterval)
		}
	case <-time.After(time.Second):
		cancel()
		t.Fatal("timed out waiting for immediate wakeup after notifySyncJobEnqueued")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runJobLoop did not exit on context cancellation")
	}
	if polls.Load() < 3 {
		t.Fatalf("polls = %d, want at least 3", polls.Load())
	}
}

func TestSyncWorkerIdleBackoffProgressionAndReset(t *testing.T) {
	t.Parallel()

	defaultWorker := NewSyncWorker(nil, nil, nil)
	got := []time.Duration{defaultWorker.basePollInterval()}
	cur := got[0]
	for i := 0; i < 5; i++ {
		cur = defaultWorker.nextIdlePollInterval(cur)
		got = append(got, cur)
	}
	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		10 * time.Second,
		10 * time.Second,
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("default backoff step %d = %s, want %s (all=%v)", i, got[i], want[i], got)
		}
	}

	shortWorker := NewSyncWorker(nil, nil, nil)
	shortWorker.pollInterval = 20 * time.Millisecond
	shortSeq := []time.Duration{shortWorker.basePollInterval()}
	cur = shortSeq[0]
	for i := 0; i < 5; i++ {
		cur = shortWorker.nextIdlePollInterval(cur)
		shortSeq = append(shortSeq, cur)
	}
	wantShort := []time.Duration{
		20 * time.Millisecond,
		40 * time.Millisecond,
		80 * time.Millisecond,
		160 * time.Millisecond,
		200 * time.Millisecond,
		200 * time.Millisecond,
	}
	for i := range wantShort {
		if shortSeq[i] != wantShort[i] {
			t.Fatalf("short backoff step %d = %s, want %s (all=%v)", i, shortSeq[i], wantShort[i], shortSeq)
		}
	}
}

func TestSyncWorkerRunJobLoopBacksOffWhenIdleAndResetsOnNotify(t *testing.T) {
	t.Parallel()

	polled := make(chan time.Time, 32)
	db := siteTransactionPostgresGorm(t)
	siteReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*store.SiteSyncJob); ok {
			select {
			case polled <- time.Now():
			default:
			}
			return
		}
		if _, ok := tx.Statement.Dest.(*store.SiteSyncJob); ok {
			select {
			case polled <- time.Now():
			default:
			}
		}
		tx.AddError(gorm.ErrRecordNotFound)
	})

	svc := NewService(siteStoreWithGorm(t, db), siteTestMasterKey)
	worker := NewSyncWorker(svc, nil, nil)
	worker.pollInterval = 25 * time.Millisecond
	worker.maxPollInterval = 150 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.runJobLoop(ctx)
	}()

	times := make([]time.Time, 0, 4)
	for len(times) < 4 {
		select {
		case ts := <-polled:
			times = append(times, ts)
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("timed out collecting idle polls, got %d", len(times))
		}
	}
	firstGap := times[1].Sub(times[0])
	thirdGap := times[3].Sub(times[2])
	if thirdGap <= firstGap {
		cancel()
		t.Fatalf("expected idle poll interval to back off: firstGap=%s thirdGap=%s", firstGap, thirdGap)
	}

	worker.Notify()
	var wakeTime time.Time
	select {
	case wakeTime = <-polled:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("timed out waiting for notify poll")
	}
	var afterResetTime time.Time
	select {
	case afterResetTime = <-polled:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("timed out waiting for post-reset poll")
	}
	resetGap := afterResetTime.Sub(wakeTime)
	if resetGap > 100*time.Millisecond {
		cancel()
		t.Fatalf("expected backoff to reset after notify: resetGap=%s", resetGap)
	}

	cancel()
	<-done
}

func TestServiceSyncJobEnqueueInvokesWakeupHookAfterCommit(t *testing.T) {
	t.Parallel()

	siteID := uuid.New()
	credentialID := uuid.New()
	encryptedSecret, maskedSecret, err := siteServiceWithoutStore().credentials.Encrypt("sk-existing")
	if err != nil {
		t.Fatalf("encrypt fixture secret: %v", err)
	}

	t.Run("create site with queue sync notifies once", func(t *testing.T) {
		t.Parallel()

		db := siteTransactionPostgresGorm(t)
		siteReplaceCreateCallback(t, db, func(tx *gorm.DB) {
			if s, ok := tx.Statement.Dest.(*store.Site); ok && s.ID == uuid.Nil {
				s.ID = siteID
			}
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})
		siteReplaceQueryCallback(t, db, func(tx *gorm.DB) {
			tx.AddError(gorm.ErrRecordNotFound)
		})
		siteReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})

		svc := NewService(siteStoreWithGorm(t, db), siteTestMasterKey)
		var calls atomic.Int32
		svc.SetOnSyncJobEnqueued(func() {
			calls.Add(1)
		})

		if _, _, err := svc.Create(t.Context(), CreateSiteParams{
			Name:      "Queued Site",
			Slug:      "queued-site",
			SiteType:  "openai",
			BaseURL:   "https://api.example.com",
			Enabled:   true,
			QueueSync: true,
		}); err != nil {
			t.Fatalf("Create(QueueSync=true) error = %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("notify calls after Create(QueueSync=true) = %d, want 1", calls.Load())
		}

		if _, _, err := svc.Create(t.Context(), CreateSiteParams{
			Name:      "No Queue Site",
			Slug:      "no-queue-site",
			SiteType:  "openai",
			BaseURL:   "https://api.example.com",
			Enabled:   true,
			QueueSync: false,
		}); err != nil {
			t.Fatalf("Create(QueueSync=false) error = %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("notify calls after Create(QueueSync=false) = %d, want 1", calls.Load())
		}
	})

	t.Run("create api key with queue sync notifies once", func(t *testing.T) {
		t.Parallel()

		var createdCred store.SiteCredential
		db := siteTransactionPostgresGorm(t)
		siteReplaceQueryCallback(t, db, func(tx *gorm.DB) {
			switch dest := tx.Statement.Dest.(type) {
			case *store.Site:
				*dest = store.Site{ID: siteID, Name: "Key Site", Slug: "key-site", SiteType: "openai", BaseURL: "https://api.example.com", Enabled: true}
				tx.RowsAffected = 1
				tx.Statement.RowsAffected = 1
			case *store.SiteCredential:
				if createdCred.ID != uuid.Nil {
					*dest = createdCred
					tx.RowsAffected = 1
					tx.Statement.RowsAffected = 1
					return
				}
				tx.AddError(gorm.ErrRecordNotFound)
			case *[]store.SiteCredential:
				*dest = []store.SiteCredential{}
			case *[]store.SiteModel:
				*dest = []store.SiteModel{}
			default:
				tx.AddError(gorm.ErrRecordNotFound)
			}
		})
		siteReplaceCreateCallback(t, db, func(tx *gorm.DB) {
			if cred, ok := tx.Statement.Dest.(*store.SiteCredential); ok {
				if cred.ID == uuid.Nil {
					cred.ID = credentialID
				}
				createdCred = *cred
			}
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})
		siteReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
			if cred, ok := tx.Statement.Dest.(*store.SiteCredential); ok {
				createdCred = *cred
			}
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})

		svc := NewService(siteStoreWithGorm(t, db), siteTestMasterKey)
		var calls atomic.Int32
		svc.SetOnSyncJobEnqueued(func() {
			calls.Add(1)
		})

		if _, err := svc.CreateAPIKey(t.Context(), siteID, CreateAPIKeyInput{
			APIKey:    "sk-new-key",
			QueueSync: true,
		}); err != nil {
			t.Fatalf("CreateAPIKey(QueueSync=true) error = %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("notify calls after CreateAPIKey(QueueSync=true) = %d, want 1", calls.Load())
		}
	})

	t.Run("set api key secret notifies on commit and skips on tx error", func(t *testing.T) {
		t.Parallel()

		failEnqueue := false
		db := siteTransactionPostgresGorm(t)
		siteReplaceQueryCallback(t, db, func(tx *gorm.DB) {
			switch dest := tx.Statement.Dest.(type) {
			case *store.SiteCredential:
				*dest = store.SiteCredential{
					ID:              credentialID,
					SiteID:          siteID,
					CredentialType:  defaultCredentialType,
					EncryptedSecret: encryptedSecret,
					MaskedSecret:    maskedSecret,
					Meta:            store.JSON(`{"enabled":true}`),
				}
				tx.RowsAffected = 1
				tx.Statement.RowsAffected = 1
			case *store.Site:
				*dest = store.Site{ID: siteID, Name: "Key Site", Slug: "key-site", SiteType: "openai", BaseURL: "https://api.example.com", Enabled: true}
				tx.RowsAffected = 1
				tx.Statement.RowsAffected = 1
			default:
				tx.AddError(gorm.ErrRecordNotFound)
			}
		})
		siteReplaceCreateCallback(t, db, func(tx *gorm.DB) {
			if _, ok := tx.Statement.Dest.(*store.SiteSyncJob); ok && failEnqueue {
				tx.AddError(errors.New("enqueue failed"))
				return
			}
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})
		siteReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
			tx.RowsAffected = 1
			tx.Statement.RowsAffected = 1
		})

		svc := NewService(siteStoreWithGorm(t, db), siteTestMasterKey)
		var calls atomic.Int32
		svc.SetOnSyncJobEnqueued(func() {
			calls.Add(1)
		})

		failEnqueue = true
		if _, err := svc.SetAPIKeySecret(t.Context(), siteID, credentialID, "sk-updated"); err == nil {
			t.Fatal("expected SetAPIKeySecret to fail when enqueue fails")
		}
		if calls.Load() != 0 {
			t.Fatalf("notify calls on failed tx = %d, want 0", calls.Load())
		}

		failEnqueue = false
		if _, err := svc.SetAPIKeySecret(t.Context(), siteID, credentialID, "sk-updated"); err != nil {
			t.Fatalf("SetAPIKeySecret error = %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("notify calls after SetAPIKeySecret = %d, want 1", calls.Load())
		}
	})
}
