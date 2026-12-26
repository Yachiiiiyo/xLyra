package router

import (
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	firstOutputWindow     = 30 * time.Minute
	firstOutputMaxSamples = 20
	firstOutputMinSamples = 3
)

type firstOutputSample struct {
	at    time.Time
	value time.Duration
}

type firstOutputTracker struct {
	mu      sync.Mutex
	samples map[uuid.UUID][]firstOutputSample
}

func (s *Service) RecordFirstOutput(siteModelID uuid.UUID, value time.Duration) {
	if s == nil {
		return
	}
	s.firstOutput.record(siteModelID, value, time.Now())
}

func (t *firstOutputTracker) record(siteModelID uuid.UUID, value time.Duration, now time.Time) {
	if siteModelID == uuid.Nil || value <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.samples == nil {
		t.samples = map[uuid.UUID][]firstOutputSample{}
	}
	items := append(freshFirstOutput(t.samples[siteModelID], now), firstOutputSample{at: now, value: value})
	if len(items) > firstOutputMaxSamples {
		items = slices.Delete(items, 0, len(items)-firstOutputMaxSamples)
	}
	t.samples[siteModelID] = items
}

func (t *firstOutputTracker) medians(now time.Time) map[uuid.UUID]time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	result := make(map[uuid.UUID]time.Duration, len(t.samples))
	for id, items := range t.samples {
		items = freshFirstOutput(items, now)
		if len(items) == 0 {
			delete(t.samples, id)
			continue
		}
		t.samples[id] = items
		if len(items) < firstOutputMinSamples {
			continue
		}
		values := make([]time.Duration, len(items))
		for index, item := range items {
			values[index] = item.value
		}
		slices.Sort(values)
		middle := len(values) / 2
		median := values[middle]
		if len(values)%2 == 0 {
			median = (values[middle-1] + values[middle]) / 2
		}
		result[id] = median
	}
	return result
}

func freshFirstOutput(items []firstOutputSample, now time.Time) []firstOutputSample {
	return slices.DeleteFunc(items, func(item firstOutputSample) bool { return now.Sub(item.at) > firstOutputWindow })
}
