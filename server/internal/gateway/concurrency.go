package gateway

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/site"
)

const (
	// How often idle limiters are swept, and how long a limiter may sit unused
	// (with no in-flight holders) before it is evicted. Together these bound the
	// limiters map so a churn of credential/model IDs or limit changes cannot grow
	// it without limit.
	concurrencySweepInterval = time.Minute
	concurrencyIdleTTL       = 10 * time.Minute
)

var errSiteConcurrencyLimited = errors.New("site concurrency limit reached")
var errModelConcurrencyLimited = errors.New("model concurrency limit reached")
var errCredentialConcurrencyLimited = errors.New("credential concurrency limit reached")

type concurrencyScope string

const (
	concurrencyScopeSite       concurrencyScope = "site"
	concurrencyScopeModel      concurrencyScope = "site_model"
	concurrencyScopeCredential concurrencyScope = "credential"
)

type concurrencyLimiter struct {
	ch       chan struct{}
	limit    int
	lastUsed time.Time
}

type intervalPacerEntry struct {
	nextAllowed time.Time
	lastUsed    time.Time
}

type upstreamConcurrencyCache struct {
	mu        sync.Mutex
	limiters  map[string]*concurrencyLimiter
	pacers    map[string]*intervalPacerEntry
	lastSweep time.Time
	now       func() time.Time
}

func newUpstreamConcurrencyCache() *upstreamConcurrencyCache {
	return &upstreamConcurrencyCache{
		limiters: map[string]*concurrencyLimiter{},
		pacers:   map[string]*intervalPacerEntry{},
		now:      time.Now,
	}
}

// limiterKey excludes the limit so a limit change replaces the existing entry
// (see Acquire) rather than leaking a stale channel under a new key.
func limiterKey(scope concurrencyScope, id uuid.UUID) string {
	return fmt.Sprintf("%s:%s", scope, id.String())
}

// evictIdleLocked drops limiters that have no in-flight holders (channel empty)
// and have been unused past the idle TTL. Caller holds c.mu.
func (c *upstreamConcurrencyCache) evictIdleLocked(now time.Time) {
	for key, entry := range c.limiters {
		if len(entry.ch) == 0 && now.Sub(entry.lastUsed) > concurrencyIdleTTL {
			delete(c.limiters, key)
		}
	}
	for key, entry := range c.pacers {
		if !entry.nextAllowed.After(now) && now.Sub(entry.lastUsed) > concurrencyIdleTTL {
			delete(c.pacers, key)
		}
	}
}

func limiterScopeError(scope concurrencyScope) error {
	switch scope {
	case concurrencyScopeModel:
		return errModelConcurrencyLimited
	case concurrencyScopeCredential:
		return errCredentialConcurrencyLimited
	default:
		return errSiteConcurrencyLimited
	}
}

func (c *upstreamConcurrencyCache) limiterFor(scope concurrencyScope, id uuid.UUID, limit int) chan struct{} {
	key := limiterKey(scope, id)

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Sub(c.lastSweep) >= concurrencySweepInterval {
		c.evictIdleLocked(now)
		c.lastSweep = now
	}
	entry, ok := c.limiters[key]
	if !ok || entry.limit != limit {
		entry = &concurrencyLimiter{ch: make(chan struct{}, limit), limit: limit}
		c.limiters[key] = entry
	}
	entry.lastUsed = now
	return entry.ch
}

func (c *upstreamConcurrencyCache) Acquire(ctx context.Context, scope concurrencyScope, id uuid.UUID, limit int) (func(), error) {
	if c == nil || limit <= 0 {
		return func() {}, nil
	}
	limiter := c.limiterFor(scope, id, limit)

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case limiter <- struct{}{}:
		return func() {
			select {
			case <-limiter:
			default:
			}
		}, nil
	default:
		return nil, limiterScopeError(scope)
	}
}

func (c *upstreamConcurrencyCache) AcquireWithWait(ctx context.Context, scope concurrencyScope, id uuid.UUID, limit int, waitTimeout time.Duration) (func(), error) {
	if waitTimeout <= 0 {
		return c.Acquire(ctx, scope, id, limit)
	}
	if c == nil || limit <= 0 {
		return func() {}, nil
	}
	limiter := c.limiterFor(scope, id, limit)
	release := func() {
		select {
		case <-limiter:
		default:
		}
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case limiter <- struct{}{}:
		return release, nil
	default:
	}

	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case limiter <- struct{}{}:
		return release, nil
	}
}

func (c *upstreamConcurrencyCache) WaitInterval(ctx context.Context, scope concurrencyScope, id uuid.UUID, interval time.Duration, maxWait time.Duration) error {
	if c == nil || interval <= 0 || id == uuid.Nil {
		return nil
	}
	key := limiterKey(scope, id)

	c.mu.Lock()
	now := c.now()
	if now.Sub(c.lastSweep) >= concurrencySweepInterval {
		c.evictIdleLocked(now)
		c.lastSweep = now
	}
	if c.pacers == nil {
		c.pacers = map[string]*intervalPacerEntry{}
	}
	entry, ok := c.pacers[key]
	if !ok {
		entry = &intervalPacerEntry{}
		c.pacers[key] = entry
	}
	slot := now
	if entry.nextAllowed.After(now) {
		slot = entry.nextAllowed
	}
	wait := slot.Sub(now)
	if maxWait > 0 && wait > maxWait {
		c.mu.Unlock()
		return context.DeadlineExceeded
	}
	if deadline, ok := ctx.Deadline(); ok && slot.After(deadline) {
		c.mu.Unlock()
		return context.DeadlineExceeded
	}
	next := slot.Add(interval)
	entry.nextAllowed = next
	entry.lastUsed = now
	c.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		if entry.nextAllowed.Equal(next) {
			entry.nextAllowed = slot
		}
		c.mu.Unlock()
		return ctx.Err()
	}
}

func effectiveConcurrencyWaitTimeout(ctx context.Context, configuredMS *int) time.Duration {
	if configuredMS == nil || *configuredMS <= 0 {
		return 0
	}
	wait := time.Duration(*configuredMS) * time.Millisecond
	if deadline, ok := ctx.Value(failoverDeadlineContextKey{}).(time.Time); ok {
		remaining := time.Until(deadline) - failoverMinAttemptBudget
		if remaining <= 0 {
			return 0
		}
		if wait > remaining {
			return remaining
		}
	}
	return wait
}

func (h Handler) acquireUpstreamConcurrency(
	ctx context.Context,
	candidate routeengine.Candidate,
	credentialID uuid.UUID,
	cfg *site.GatewayConfig,
) (func(), error) {
	return h.acquireUpstreamConcurrencyWithFailover(ctx, candidate, credentialID, cfg, false)
}

func (h Handler) acquireUpstreamConcurrencyWithFailover(
	ctx context.Context,
	candidate routeengine.Candidate,
	credentialID uuid.UUID,
	cfg *site.GatewayConfig,
	hasNextCredential bool,
) (func(), error) {
	if cfg == nil {
		return func() {}, nil
	}

	waitTimeout := effectiveConcurrencyWaitTimeout(ctx, cfg.ConcurrencyWaitTimeoutMS)
	releases := make([]func(), 0, 3)
	releaseAll := func() {
		for index := len(releases) - 1; index >= 0; index-- {
			releases[index]()
		}
	}

	acquire := func(scope concurrencyScope, id uuid.UUID, limit *int, wait time.Duration) error {
		if limit == nil || *limit <= 0 || id == uuid.Nil {
			return nil
		}
		release, err := h.limits.AcquireWithWait(ctx, scope, id, *limit, wait)
		if err != nil {
			releaseAll()
			return err
		}
		releases = append(releases, release)
		return nil
	}

	if err := acquire(concurrencyScopeSite, candidate.Site.ID, cfg.MaxConcurrency, waitTimeout); err != nil {
		return nil, err
	}
	if err := acquire(concurrencyScopeModel, candidate.Model.SiteModelID, cfg.MaxModelConcurrency, waitTimeout); err != nil {
		return nil, err
	}
	credentialWait := waitTimeout
	if hasNextCredential {
		credentialWait = 0
	}
	if err := acquire(concurrencyScopeCredential, credentialID, cfg.MaxCredentialConcurrency, credentialWait); err != nil {
		return nil, err
	}

	if cfg.MinRequestIntervalMS != nil && *cfg.MinRequestIntervalMS > 0 {
		interval := time.Duration(*cfg.MinRequestIntervalMS) * time.Millisecond
		paceMaxWait := waitTimeout
		if paceMaxWait <= 0 {
			paceMaxWait = min(30*time.Second, interval*4)
		}
		if deadline, ok := ctx.Value(failoverDeadlineContextKey{}).(time.Time); ok {
			remaining := time.Until(deadline) - failoverMinAttemptBudget
			if remaining < paceMaxWait {
				paceMaxWait = max(remaining, time.Nanosecond)
			}
		}
		paceScope := concurrencyScopeSite
		paceID := candidate.Site.ID
		if credentialID != uuid.Nil {
			paceScope = concurrencyScopeCredential
			paceID = credentialID
		}
		if err := h.limits.WaitInterval(ctx, paceScope, paceID, interval, paceMaxWait); err != nil {
			releaseAll()
			return nil, err
		}
	}

	return releaseAll, nil
}
