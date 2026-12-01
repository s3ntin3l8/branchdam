package pipeline

import (
	"context"
	"sync"
)

// ReadLimiter bounds how many hash-stage reads one storage location may have
// in flight at once, from storageLocations[].maxConcurrentReads. A limit of
// zero (or no entry for a location) means unlimited, which is the default.
//
// The slot is acquired by the scan's producer before it submits the file to
// the hash pool, not by the hash worker itself: a worker that blocked on the
// semaphore would still occupy one of the pool's few worker slots while it
// waited, so a deep queue for one limited location could starve every other
// location exactly as the shared pool did before. Acquiring in the producer
// (the walk callback, one goroutine per scan) throttles only that location's
// own submissions and leaves the pool free for other locations.
//
// Only the hash stage is bounded. The probe stage's concurrency is
// ingest.probeWorkers' own concern.
type ReadLimiter struct {
	mu     sync.Mutex
	limits map[int64]int           // storage_locations.id -> limit; absent or <= 0 means unlimited
	sems   map[int64]chan struct{} // lazily created, capacity == limits[id]
}

// NewReadLimiter builds a limiter from a storage_locations.id -> limit map.
// Entries with a limit <= 0 are dropped (unlimited).
func NewReadLimiter(limits map[int64]int) *ReadLimiter {
	l := &ReadLimiter{limits: make(map[int64]int, len(limits)), sems: make(map[int64]chan struct{})}
	for id, limit := range limits {
		if limit > 0 {
			l.limits[id] = limit
		}
	}
	return l
}

// Acquire blocks until a read slot for locationID is free, or returns
// (nil, false) once ctx is done. The returned release function frees the
// slot and is safe to call more than once. A nil limiter, an unknown
// location and a location with no limit all return an immediately usable
// release and true.
func (l *ReadLimiter) Acquire(ctx context.Context, locationID int64) (release func(), ok bool) {
	if l == nil {
		return func() {}, true
	}
	l.mu.Lock()
	limit := l.limits[locationID]
	if limit <= 0 {
		l.mu.Unlock()
		return func() {}, true
	}
	sem := l.sems[locationID]
	if sem == nil {
		sem = make(chan struct{}, limit)
		l.sems[locationID] = sem
	}
	l.mu.Unlock()

	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-sem }) }, true
	case <-ctx.Done():
		return nil, false
	}
}

// Limit reports the configured hash-read limit for locationID, or 0 when it
// is unlimited (or the limiter is nil).
func (l *ReadLimiter) Limit(locationID int64) int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limits[locationID]
}
