package clock

import (
	"sync"
	"time"
)

// Timer is the seam a background worker waits on -- a retry backoff, a
// poll interval.
//
// It is deliberately separate from Now/Unix: those answer "what time is
// it" for values that are stored, compared with a stored value, or shown,
// and they follow the server's freezable clock, while a Timer answers
// "wait for this long" for deadlines, timeouts and durations, which must
// keep advancing even when the server's clock is frozen (see this
// package's doc comment: Real vs Now).
//
// Production code uses SystemTimer. A test substitutes a FakeTimer, whose
// clock only advances when the test advances it, so a backoff schedule is
// exercised without waiting in real time.
type Timer interface {
	// After returns a channel that receives once d has elapsed.
	After(d time.Duration) <-chan time.Time
}

// SystemTimer is the production Timer: it waits on the system clock, which
// never freezes.
type SystemTimer struct{}

// After implements Timer.
func (SystemTimer) After(d time.Duration) <-chan time.Time { return time.After(d) }

// FakeTimer is a Timer whose clock only advances when a test calls
// Advance. It exists so a backoff schedule can be asserted without
// waiting in real time: the wait a worker is parked on fires only once
// the test has moved the clock past its deadline.
//
// The zero value is not usable; use NewFakeTimer.
type FakeTimer struct {
	mu      sync.Mutex
	now     time.Time
	waiters []fakeWaiter
}

type fakeWaiter struct {
	deadline time.Time
	ch       chan time.Time
}

// NewFakeTimer returns a FakeTimer whose clock starts at start.
func NewFakeTimer(start time.Time) *FakeTimer {
	return &FakeTimer{now: start}
}

// Now returns the fake clock's current instant.
func (f *FakeTimer) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// After implements Timer. The returned channel receives once the clock has
// been advanced past the deadline.
func (f *FakeTimer) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan time.Time, 1)
	f.waiters = append(f.waiters, fakeWaiter{deadline: f.now.Add(d), ch: ch})
	return ch
}

// Advance moves the fake clock forward by d and releases every wait whose
// deadline has now passed.
func (f *FakeTimer) Advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	var due []chan time.Time
	pending := f.waiters[:0]
	for _, w := range f.waiters {
		if !w.deadline.After(f.now) {
			due = append(due, w.ch)
			continue
		}
		pending = append(pending, w)
	}
	f.waiters = pending
	f.mu.Unlock()
	for _, ch := range due {
		ch <- f.now
	}
}

// Pending reports how many waits are currently outstanding.
//
// A test uses it to learn that a worker has parked on the timer before
// advancing the clock: advancing first would only move the clock, and a
// wait registered after that move would still be in the future -- the
// worker would then sit there until the next advance.
func (f *FakeTimer) Pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.waiters)
}
