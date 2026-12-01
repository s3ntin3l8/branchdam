package workers

import "sync"

// Deduper is an in-flight key set for a work chain that moves between two
// workers.Pools by handoff. Each Pool's own dedup only covers its own queue,
// so the two-stage ingest pipeline (internal/pipeline's hash stage and probe
// stage) shares one Deduper across both: a path stays claimed for the whole
// chain, from the hash submission until the probe result is delivered. The
// hash pool drops its own key as soon as the hash half returns, which is
// exactly when the probe half starts, and a second scan submitting the same
// path in that window must still be refused.
//
// Claim is the test-and-set a producer calls before handing work off: it
// returns false (and leaves the existing owner alone) when the key is
// already claimed. Release is idempotent, so a shutdown path and the normal
// completion path can both release the same key.
type Deduper[K comparable] struct {
	mu   sync.Mutex
	keys map[K]struct{}
}

// NewDeduper returns an empty in-flight key set.
func NewDeduper[K comparable]() *Deduper[K] {
	return &Deduper[K]{keys: make(map[K]struct{})}
}

// Claim marks key in flight. It reports false when the key was already
// claimed, without distinguishing which caller holds it.
func (d *Deduper[K]) Claim(key K) bool {
	if d == nil {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.keys[key]; ok {
		return false
	}
	d.keys[key] = struct{}{}
	return true
}

// Release frees key. It is a no-op when the key is not claimed.
func (d *Deduper[K]) Release(key K) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.keys, key)
}

// Len returns how many keys are currently claimed.
func (d *Deduper[K]) Len() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.keys)
}
