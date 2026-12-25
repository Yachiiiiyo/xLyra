package gateway

import (
	"math/rand"
	"sync"
	"time"

	"github.com/google/uuid"
)

const cooldownJitterRatio = 0.2

type cooldownJitter struct {
	random func() float64
}

func newCooldownJitter() *cooldownJitter {
	return &cooldownJitter{random: rand.Float64}
}

func (j *cooldownJitter) apply(duration time.Duration) time.Duration {
	if j == nil || j.random == nil {
		return duration
	}
	return duration + time.Duration((j.random()*2-1)*cooldownJitterRatio*float64(duration))
}

type recentSuccesses struct {
	mu          sync.Mutex
	siteModels  map[uuid.UUID]time.Time
	credentials map[uuid.UUID]time.Time
}

func newRecentSuccesses() *recentSuccesses {
	return &recentSuccesses{siteModels: map[uuid.UUID]time.Time{}, credentials: map[uuid.UUID]time.Time{}}
}

func (s *recentSuccesses) record(siteModelID, credentialID uuid.UUID) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if siteModelID != uuid.Nil {
		s.siteModels[siteModelID] = now
	}
	if credentialID != uuid.Nil {
		s.credentials[credentialID] = now
	}
}

func (s *recentSuccesses) siteModel(id uuid.UUID) time.Time {
	if s == nil {
		return time.Time{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.siteModels[id]
}

func (s *recentSuccesses) credential(id uuid.UUID) time.Time {
	if s == nil {
		return time.Time{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.credentials[id]
}
