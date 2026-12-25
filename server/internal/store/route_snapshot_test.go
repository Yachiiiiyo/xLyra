package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

type snapshotFixture struct {
	store     *Store
	canonical []CanonicalModel
	models    []SiteModel
	sites     []Site
	creds     []SiteCredential
	bindings  []SiteAPIKeyModel
	pricings  []SiteModelPricing
	overrides []SiteModelEndpointOverride
	health    []SiteHealthState
	snapshots []HealthSnapshot
	states    []SiteAPIKeyState
	cooldowns []RouteCooldown

	mu       sync.Mutex
	queries  map[string]int
	onStatic func()
}

func (f *snapshotFixture) query(tx *gorm.DB) {
	name := tx.Statement.Schema.Name
	f.mu.Lock()
	f.queries[name]++
	hook := f.onStatic
	f.mu.Unlock()
	switch dest := tx.Statement.Dest.(type) {
	case *CanonicalModel:
		*dest = f.canonical[0]
		if hook != nil {
			hook()
		}
	case *[]SiteModel:
		*dest = slices.Clone(f.models)
	case *[]Site:
		*dest = slices.Clone(f.sites)
	case *[]SiteCredential:
		*dest = slices.Clone(f.creds)
	case *[]SiteAPIKeyModel:
		*dest = slices.Clone(f.bindings)
	case *[]SiteModelPricing:
		*dest = slices.Clone(f.pricings)
	case *[]SiteModelEndpointOverride:
		*dest = slices.Clone(f.overrides)
	case *[]SiteHealthState:
		*dest = slices.Clone(f.health)
	case *[]HealthSnapshot:
		*dest = slices.Clone(f.snapshots)
	case *[]SiteAPIKeyState:
		*dest = slices.Clone(f.states)
	case *[]RouteCooldown:
		*dest = slices.Clone(f.cooldowns)
	}
}

func (f *snapshotFixture) count(names ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for name, value := range f.queries {
		if len(names) == 0 || slices.Contains(names, name) {
			total += value
		}
	}
	return total
}

func newSnapshotFixture(t *testing.T) *snapshotFixture {
	t.Helper()

	sqlDB := sql.OpenDB(storeTransactionConnector{})
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open gorm: %v", err)
	}
	canonicalID, siteID, modelID, credentialID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	f := &snapshotFixture{
		canonical: []CanonicalModel{{ID: canonicalID, ModelKey: "m", Status: "active", PricingVariants: JSON(`[]`)}},
		models:    []SiteModel{{ID: modelID, SiteID: siteID, UpstreamName: "m", Status: "active", Capabilities: JSON(`{"supported_endpoint_types":["openai"]}`)}},
		sites:     []Site{{ID: siteID, Name: "site-a", SiteType: "openai", Status: "active", Enabled: true, Meta: JSON(`{}`)}},
		creds:     []SiteCredential{{ID: credentialID, SiteID: siteID, CredentialType: "api_key"}},
		queries:   map[string]int{},
	}
	for _, err := range []error{
		db.Callback().Query().Replace("gorm:query", f.query),
		db.Callback().Create().Replace("gorm:create", func(*gorm.DB) {}),
		db.Callback().Update().Replace("gorm:update", func(*gorm.DB) {}),
		db.Callback().Delete().Replace("gorm:delete", func(*gorm.DB) {}),
		db.Callback().Raw().Replace("gorm:raw", func(*gorm.DB) {}),
	} {
		if err != nil {
			t.Fatalf("replace callback: %v", err)
		}
	}
	routes, err := installRouteSnapshot(db)
	if err != nil {
		t.Fatal(err)
	}
	f.store = &Store{db: db, routes: routes}
	return f
}

func (f *snapshotFixture) load(t *testing.T) []RouteCandidateRow {
	t.Helper()
	rows, _, err := f.store.RouteCandidates(context.Background(), f.canonical[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

var snapshotStaticNames = []string{"CanonicalModel", "SiteModel", "Site", "SiteCredential", "SiteAPIKeyModel", "SiteModelPricing", "SiteModelEndpointOverride"}

func TestRouteSnapshotHitReadsOnlyDynamicData(t *testing.T) {
	t.Parallel()

	f := newSnapshotFixture(t)
	first := f.load(t)
	if got := f.count(); got != 11 {
		t.Fatalf("miss queries = %d, want 11", got)
	}
	second := f.load(t)
	if got := f.count(); got != 15 || f.count(snapshotStaticNames...) != 7 {
		t.Fatalf("queries after hit = %d, static = %d", got, f.count(snapshotStaticNames...))
	}
	if len(first) != 1 || !reflect.DeepEqual(first, second) {
		t.Fatalf("rows differ: %#v %#v", first, second)
	}
	second[0].SiteMeta[0], second[0].PricingVariants[0], second[0].SiteModelCapabilities[0] = 'x', 'x', 'x'
	second[0].SupportedEndpointTypes[0] = "x"
	if third := f.load(t); !reflect.DeepEqual(first, third) {
		t.Fatalf("cached data was mutated: %#v", third)
	}
}

func TestRouteSnapshotInvalidatedByEveryCachedTable(t *testing.T) {
	t.Parallel()

	writes := map[string]func(*gorm.DB) error{
		"create canonical": func(db *gorm.DB) error { return db.Create(&CanonicalModel{}).Error },
		"upsert site model": func(db *gorm.DB) error {
			return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&SiteModel{}).Error
		},
		"update site": func(db *gorm.DB) error {
			return db.Model(&Site{ID: uuid.New()}).UpdateColumns(map[string]any{"name": "n"}).Error
		},
		"delete credential": func(db *gorm.DB) error { return db.Delete(&SiteCredential{}, uuid.New()).Error },
		"save binding":      func(db *gorm.DB) error { return db.Save(&SiteAPIKeyModel{ID: uuid.New()}).Error },
		"map table create": func(db *gorm.DB) error {
			return db.Table("site_model_pricings").Create([]map[string]any{{"currency": "x"}}).Error
		},
		"delete override": func(db *gorm.DB) error { return db.Delete(&SiteModelEndpointOverride{}, uuid.New()).Error },
		"raw truncate":    func(db *gorm.DB) error { return db.Exec(`TRUNCATE TABLE "sites" CASCADE`).Error },
		"committed transaction": func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error { return tx.Create(&Site{}).Error })
		},
	}
	for name, write := range writes {
		f := newSnapshotFixture(t)
		f.load(t)
		if err := write(f.store.db); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.load(t)
		if got := f.count("CanonicalModel"); got != 2 {
			t.Errorf("%s: static loads = %d, want 2", name, got)
		}
	}

	unrelated := newSnapshotFixture(t)
	unrelated.load(t)
	db := unrelated.store.db
	for _, err := range []error{
		db.Create(&HealthSnapshot{}).Error,
		db.Create(&RouteCooldown{}).Error,
		db.Model(&SiteAPIKeyState{SiteCredentialID: uuid.New()}).UpdateColumns(map[string]any{"enabled": true}).Error,
		db.Model(&APIKey{ID: uuid.New()}).UpdateColumn("sort_order", 1).Error,
		db.Exec(`delete from site_credential_refresh_leases`).Error,
		db.Transaction(func(tx *gorm.DB) error { return tx.Create(&RequestLog{}).Error }),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	unrelated.load(t)
	if got := unrelated.count("CanonicalModel"); got != 1 {
		t.Fatalf("unrelated writes reloaded static data %d times", got)
	}
}

func TestRouteSnapshotTransactionalWriteRaceAndRollback(t *testing.T) {
	t.Parallel()

	f := newSnapshotFixture(t)
	f.load(t)
	db := f.store.db
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&Site{}).Error; err != nil {
			return err
		}
		f.store.routes.mu.Lock()
		clear(f.store.routes.entries)
		f.store.routes.mu.Unlock()
		f.load(t)
		f.sites[0].Name = "after-commit"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rows := f.load(t); rows[0].SiteName != "after-commit" {
		t.Fatalf("pre-commit snapshot survived commit: %s", rows[0].SiteName)
	}

	before := f.store.routes.revision.Load()
	rollback := errors.New("rollback")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&Site{}).Error; err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if got := f.store.routes.revision.Load(); got != before {
		t.Fatalf("revision after rollback = %d, want %d", got, before)
	}
	if _, err := db.DB(); err != nil {
		t.Fatalf("DB() through wrapper: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { _, err := tx.DB(); return err }); err != nil {
		t.Fatalf("DB() through wrapped transaction: %v", err)
	}
}

func TestRouteSnapshotDiscardsLoadOverlappingAWriteAndExpires(t *testing.T) {
	t.Parallel()

	f := newSnapshotFixture(t)
	f.onStatic = func() { f.store.routes.invalidate() }
	f.load(t)
	f.onStatic = nil
	f.load(t)
	if got := f.count("CanonicalModel"); got != 2 {
		t.Fatalf("overlapped load was cached: %d loads", got)
	}

	now := time.Now()
	f.store.routes.now = func() time.Time { return now }
	f.load(t)
	now = now.Add(routeSnapshotTTL - time.Second)
	f.load(t)
	loads := f.count("CanonicalModel")
	now = now.Add(2 * time.Second)
	f.load(t)
	if got := f.count("CanonicalModel"); got != loads+1 {
		t.Fatalf("loads after TTL = %d, want %d", got, loads+1)
	}
}

func TestRouteSnapshotConcurrentMissesAndCancellation(t *testing.T) {
	t.Parallel()

	f := newSnapshotFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.onStatic = func() {
		once.Do(func() { close(started) })
		<-release
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() {
		_, _, err := f.store.RouteCandidates(ctx, f.canonical[0].ID)
		cancelled <- err
	}()
	<-started
	var group sync.WaitGroup
	var failures atomic.Int32
	for range 20 {
		group.Add(1)
		go func() {
			defer group.Done()
			rows, _, err := f.store.RouteCandidates(context.Background(), f.canonical[0].ID)
			if err != nil || len(rows) != 1 {
				failures.Add(1)
			}
		}()
	}
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller error = %v", err)
	}
	close(release)
	group.Wait()
	if failures.Load() != 0 {
		t.Fatalf("%d waiters failed", failures.Load())
	}
	if got := f.count("CanonicalModel"); got != 1 {
		t.Fatalf("static loads = %d, want 1", got)
	}
}

func TestRouteRowsMatchLegacyLoaderOnRandomData(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(3, 4))
	f := newSnapshotFixture(t)
	f.store.routes = nil
	canonicalID := f.canonical[0].ID
	now := time.Now()
	for iteration := range 500 {
		f.sites, f.models, f.creds, f.bindings, f.pricings, f.health, f.snapshots, f.states, f.cooldowns, f.overrides = nil, nil, nil, nil, nil, nil, nil, nil, nil, nil
		for s := range 1 + r.IntN(4) {
			site := Site{ID: uuid.New(), Name: fmt.Sprintf("site-%d", r.IntN(3)), SiteType: []string{"openai", "newapi"}[r.IntN(2)], Status: []string{"active", "active", SiteStatusDeleted}[r.IntN(3)], Enabled: s%3 != 2, Meta: JSON(`{}`)}
			f.sites = append(f.sites, site)
			if r.IntN(2) == 0 {
				f.health = append(f.health, SiteHealthState{SiteID: site.ID, Status: "healthy", ConsecutiveFailures: r.IntN(3)})
			}
			var credentials []uuid.UUID
			for range r.IntN(3) {
				credential := SiteCredential{ID: uuid.New(), SiteID: site.ID, CredentialType: "api_key", RoutingPriority: float64(r.IntN(3))}
				credentials = append(credentials, credential.ID)
				f.creds = append(f.creds, credential)
				if r.IntN(2) == 0 {
					f.states = append(f.states, SiteAPIKeyState{SiteCredentialID: credential.ID, SiteID: site.ID, Enabled: r.IntN(4) != 0, GroupName: sql.NullString{String: "g", Valid: true}})
				}
				if r.IntN(5) == 0 {
					f.cooldowns = append(f.cooldowns, RouteCooldown{SiteID: site.ID, SiteCredentialID: uuid.NullUUID{UUID: credential.ID, Valid: true}})
				}
			}
			for m := range 1 + r.IntN(2) {
				model := SiteModel{ID: uuid.New(), SiteID: site.ID, UpstreamName: fmt.Sprintf("m-%d", m), Status: "active", Capabilities: JSON(`{"supported_endpoint_types":["openai"]}`)}
				f.models = append(f.models, model)
				for _, id := range credentials {
					if r.IntN(2) == 0 {
						f.bindings = append(f.bindings, SiteAPIKeyModel{SiteID: site.ID, SiteCredentialID: id, SiteModelID: uuid.NullUUID{UUID: model.ID, Valid: true}, Available: r.IntN(4) != 0, Enabled: true})
					}
				}
				for range r.IntN(3) {
					f.pricings = append(f.pricings, SiteModelPricing{SiteModelID: uuid.NullUUID{UUID: model.ID, Valid: true}, GroupName: []string{"", "g", "default"}[r.IntN(3)], InputValue: sql.NullFloat64{Float64: float64(r.IntN(5)), Valid: true}})
				}
				for range r.IntN(3) {
					f.snapshots = append(f.snapshots, HealthSnapshot{SiteModelID: uuid.NullUUID{UUID: model.ID, Valid: true}, Scope: "model", Source: "gateway", Success: r.IntN(2) == 0, CheckedAt: now.Add(-time.Duration(r.IntN(2)*48) * time.Hour), LatencyMS: sql.NullInt64{Int64: int64(r.IntN(1000)), Valid: true}})
				}
			}
		}
		legacy, err := NewRouteCandidateRepository(f.store.db).ListByCanonicalModel(context.Background(), canonicalID)
		if err != nil {
			t.Fatal(err)
		}
		current, _, err := f.store.RouteCandidates(context.Background(), canonicalID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(legacy, current) {
			t.Fatalf("iteration %d: legacy %#v current %#v", iteration, legacy, current)
		}
	}
}

func TestRouteSnapshotInstallsOnDSNConnectionAndBuildsTypedPredicates(t *testing.T) {
	t.Parallel()

	db := storeRepositoryOfflineGorm(t)
	if _, err := installRouteSnapshot(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB(); err != nil {
		t.Fatal(err)
	}
	var statements []string
	if err := db.Callback().Query().After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}); err != nil {
		t.Fatal(err)
	}
	static := routeStatic{siteModels: []SiteModel{{ID: uuid.New(), SiteID: uuid.New()}}}
	if _, err := NewRouteCandidateRepository(db.Session(&gorm.Session{DryRun: true})).loadDynamic(context.Background(), static); err != nil {
		t.Fatal(err)
	}
	if len(statements) != 4 {
		t.Fatalf("statements = %q", statements)
	}
	for _, column := range []string{`"site_model_id"`, `"scope"`, `"source"`, `"checked_at"`} {
		if !strings.Contains(statements[1], column) {
			t.Fatalf("snapshot statement %q is missing %s", statements[1], column)
		}
	}
}
