package store

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type cooldownTable struct {
	mu    sync.Mutex
	items []RouteCooldown
}

func (c *cooldownTable) repository(t *testing.T) RouteCooldownRepository {
	t.Helper()

	db := storeTransactionGorm(t, "route cooldown activate")
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		destination, ok := tx.Statement.Dest.(*[]RouteCooldown)
		if !ok {
			return
		}
		c.mu.Lock()
		*destination = append([]RouteCooldown(nil), c.items...)
		c.mu.Unlock()
		time.Sleep(time.Millisecond)
	})
	storeReplaceCreateCallback(t, db, func(tx *gorm.DB) {
		item := tx.Statement.Dest.(*RouteCooldown)
		item.ID = uuid.New()
		c.mu.Lock()
		c.items = append(c.items, *item)
		c.mu.Unlock()
	})
	requireStoreCallback(t, "update", db.Callback().Update().Replace("gorm:update", func(*gorm.DB) {
		c.mu.Lock()
		defer c.mu.Unlock()
		for index := range c.items {
			c.items[index].ClearedAt = sql.NullTime{Time: time.Now(), Valid: true}
		}
	}))
	return NewRouteCooldownRepository(db)
}

func (c *cooldownTable) active() []RouteCooldown {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []RouteCooldown
	for _, item := range c.items {
		if !item.ClearedAt.Valid {
			out = append(out, item)
		}
	}
	return out
}

func TestActivateKeepsTheLongerGatewayCooldown(t *testing.T) {
	t.Parallel()

	now := time.Now()
	siteID, modelID := uuid.New(), uuid.New()
	cases := []struct {
		name           string
		source         string
		existingReason string
		reason         string
		next           time.Duration
		keep           bool
	}{
		{"shorter gateway", "gateway", "upstream_failed", "upstream_failed", time.Minute, true},
		{"longer gateway", "gateway", "upstream_failed", "upstream_failed", 2 * time.Hour, false},
		{"shorter manual", "manual", "cooldown", "cooldown", time.Minute, false},
		{"shorter quota probe", "quota_probe", CooldownReasonCodingPlanQuotaExhausted, CooldownReasonCodingPlanQuotaExhausted, time.Minute, false},
		{"other reason beside subscription limit", "gateway", CooldownReasonUpstreamSubscriptionLimitExceeded, "upstream_failed", time.Minute, false},
		{"shorter subscription limit", "gateway", CooldownReasonUpstreamSubscriptionLimitExceeded, CooldownReasonUpstreamSubscriptionLimitExceeded, time.Minute, true},
	}
	for _, tc := range cases {
		existing := RouteCooldown{ID: uuid.New(), SiteID: siteID, SiteModelID: uuid.NullUUID{UUID: modelID, Valid: true}, Source: tc.source, Reason: tc.existingReason, ActiveUntil: now.Add(time.Hour)}
		table := &cooldownTable{items: []RouteCooldown{existing}}
		got, err := table.repository(t).Activate(context.Background(), ActivateRouteCooldownParams{SiteID: siteID, SiteModelID: modelID, Source: tc.source, Reason: tc.reason, ActiveUntil: now.Add(tc.next)})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if kept := got.ID == existing.ID; kept != tc.keep {
			t.Fatalf("%s: kept = %v, want %v", tc.name, kept, tc.keep)
		}
		if tc.keep && len(table.items) != 1 {
			t.Fatalf("%s: rows = %d, want no new row", tc.name, len(table.items))
		}
	}
}

func TestActivateConcurrentGatewayCooldownsKeepTheLongest(t *testing.T) {
	t.Parallel()

	now := time.Now()
	siteID, modelID := uuid.New(), uuid.New()
	table := &cooldownTable{}
	repo := table.repository(t)
	var wg sync.WaitGroup
	for i := 1; i <= 20; i++ {
		wg.Add(1)
		go func(minutes int) {
			defer wg.Done()
			if _, err := repo.Activate(context.Background(), ActivateRouteCooldownParams{SiteID: siteID, SiteModelID: modelID, Source: "gateway", ActiveUntil: now.Add(time.Duration(minutes) * time.Minute)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	active := table.active()
	if len(active) != 1 || !active[0].ActiveUntil.Equal(now.Add(20*time.Minute)) {
		t.Fatalf("active = %#v, want only the longest", active)
	}
}
