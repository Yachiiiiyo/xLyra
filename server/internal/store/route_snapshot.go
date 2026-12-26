package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

const (
	routeSnapshotTTL         = 30 * time.Second
	routeSnapshotLoadTimeout = 10 * time.Second
	routeSnapshotMaxEntries  = 4096
)

var routeSnapshotTables = regexp.MustCompile(`\b(canonical_models|site_models|sites|site_api_key_models|site_credentials|site_model_pricings|site_model_endpoint_overrides|route_groups|route_group_members|route_group_rules)\b`)

type routeSnapshot struct {
	revision atomic.Uint64
	now      func() time.Time
	flights  singleflight.Group

	mu      sync.Mutex
	entries map[uuid.UUID]routeSnapshotEntry
}

type routeSnapshotEntry struct {
	data     any
	revision uint64
	loadedAt time.Time
}

func newRouteSnapshot() *routeSnapshot {
	return &routeSnapshot{now: time.Now, entries: map[uuid.UUID]routeSnapshotEntry{}}
}

func (s *Store) RouteCandidates(ctx context.Context, canonicalModelID uuid.UUID) ([]RouteCandidateRow, []RouteCooldown, error) {
	repo := NewRouteCandidateRepository(s.db)
	var static routeStatic
	var err error
	if s.routes == nil {
		static, err = repo.loadStatic(ctx, canonicalModelID)
	} else {
		static, err = loadSnapshot(ctx, s.routes, canonicalModelID, repo.loadStatic)
	}
	if err != nil {
		return nil, nil, err
	}
	dynamic, err := repo.loadDynamic(ctx, static)
	if err != nil {
		return nil, nil, err
	}
	rows, err := buildRouteCandidateRows(static, dynamic, time.Now())
	if err != nil {
		return nil, nil, err
	}
	return rows, dynamic.cooldowns, nil
}

func loadSnapshot[T any](ctx context.Context, cache *routeSnapshot, id uuid.UUID, loader func(context.Context, uuid.UUID) (T, error)) (T, error) {
	var zero T
	value, err := cache.load(ctx, id, func(ctx context.Context, id uuid.UUID) (any, error) {
		return loader(ctx, id)
	})
	if err != nil {
		return zero, err
	}
	data, ok := value.(T)
	if !ok {
		return zero, fmt.Errorf("load route snapshot: unexpected entry %T", value)
	}
	return data, nil
}

func (c *routeSnapshot) lookup(id uuid.UUID, revision uint64) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[id]
	if !ok || entry.revision != revision || c.now().Sub(entry.loadedAt) >= routeSnapshotTTL {
		return nil, false
	}
	return entry.data, true
}

func (c *routeSnapshot) load(ctx context.Context, id uuid.UUID, loader func(context.Context, uuid.UUID) (any, error)) (any, error) {
	revision := c.revision.Load()
	if data, ok := c.lookup(id, revision); ok {
		return data, nil
	}
	result := c.flights.DoChan(fmt.Sprintf("%s/%d", id, revision), func() (value any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("load route snapshot: panic: %v", recovered)
			}
		}()
		if data, ok := c.lookup(id, revision); ok {
			return data, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeSnapshotLoadTimeout)
		defer cancel()
		loadedAt := c.now()
		data, err := loader(loadCtx, id)
		if err != nil {
			return nil, err
		}
		c.store(id, routeSnapshotEntry{data: data, revision: revision, loadedAt: loadedAt})
		return data, nil
	})
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("list route candidates: %w", ctx.Err())
	case loaded := <-result:
		if loaded.Err != nil {
			return nil, loaded.Err
		}
		return loaded.Val, nil
	}
}

func (c *routeSnapshot) store(id uuid.UUID, entry routeSnapshotEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.revision.Load()
	if entry.revision != current {
		return
	}
	for key, existing := range c.entries {
		if existing.revision != current || c.now().Sub(existing.loadedAt) >= routeSnapshotTTL {
			delete(c.entries, key)
		}
	}
	if len(c.entries) >= routeSnapshotMaxEntries {
		clear(c.entries)
	}
	c.entries[id] = entry
}

func (c *routeSnapshot) invalidate() {
	c.revision.Add(1)
}

func installRouteSnapshot(db *gorm.DB) (*routeSnapshot, error) {
	sqlDB, ok := db.ConnPool.(*sql.DB)
	if !ok {
		return nil, fmt.Errorf("install route snapshot: unexpected connection pool %T", db.ConnPool)
	}
	cache := newRouteSnapshot()
	pool := routeSnapshotPool{DB: sqlDB, cache: cache}
	db.ConnPool = pool
	db.Statement.ConnPool = pool

	const name = "xlyra:route_snapshot"
	callbacks := db.Callback()
	for _, err := range []error{
		callbacks.Create().After("gorm:create").Register(name, cache.observeModelWrite),
		callbacks.Update().After("gorm:update").Register(name, cache.observeModelWrite),
		callbacks.Delete().After("gorm:delete").Register(name, cache.observeModelWrite),
		callbacks.Raw().After("gorm:raw").Register(name, cache.observeRawWrite),
		callbacks.Row().After("gorm:row").Register(name, cache.observeRawWrite),
	} {
		if err != nil {
			return nil, fmt.Errorf("install route snapshot: %w", err)
		}
	}
	return cache, nil
}

func (c *routeSnapshot) observeModelWrite(db *gorm.DB) {
	stmt := db.Statement
	if db.DryRun {
		return
	}
	if routeSnapshotTables.MatchString(stmt.Table) || (stmt.TableExpr != nil && routeSnapshotTables.MatchString(stmt.TableExpr.SQL)) {
		c.markWrite(stmt)
	}
}

func (c *routeSnapshot) observeRawWrite(db *gorm.DB) {
	if db.DryRun {
		return
	}
	text := strings.ToLower(strings.TrimSpace(db.Statement.SQL.String()))
	if strings.HasPrefix(text, "select") {
		return
	}
	if strings.HasPrefix(text, "truncate") || routeSnapshotTables.MatchString(text) {
		c.markWrite(db.Statement)
	}
}

func (c *routeSnapshot) markWrite(stmt *gorm.Statement) {
	if tx, ok := stmt.ConnPool.(*routeSnapshotTx); ok {
		tx.dirty.Store(true)
		return
	}
	c.invalidate()
}

type routeSnapshotPool struct {
	*sql.DB
	cache *routeSnapshot
}

func (p routeSnapshotPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &routeSnapshotTx{Tx: tx, db: p.DB, cache: p.cache}, nil
}

func (p routeSnapshotPool) GetDBConn() (*sql.DB, error) {
	return p.DB, nil
}

type routeSnapshotTx struct {
	*sql.Tx
	db    *sql.DB
	cache *routeSnapshot
	dirty atomic.Bool
}

func (t *routeSnapshotTx) Commit() error {
	err := t.Tx.Commit()
	if t.dirty.Load() {
		t.cache.invalidate()
	}
	return err
}

func (t *routeSnapshotTx) GetDBConn() (*sql.DB, error) {
	return t.db, nil
}
