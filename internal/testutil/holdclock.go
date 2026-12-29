package testutil

import (
	"sync"
	"testing"
	"time"
)

// FakeClock is a manually advanced clock for uploadhold.Tracker: timers fire
// only when Advance passes them.
type FakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers map[chan time.Time]time.Time
}

// NewFakeClock creates a FakeClock at an arbitrary instant.
func NewFakeClock() *FakeClock {
	return &FakeClock{
		now:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		timers: map[chan time.Time]time.Time{},
	}
}

// Now is the fake instant.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer arms a timer that fires once Advance reaches d from now.
func (c *FakeClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch, func() {}
	}
	c.timers[ch] = c.now.Add(d)
	return ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.timers, ch)
	}
}

// Advance moves the clock on and fires the timers that are due.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for ch, at := range c.timers {
		if !at.After(c.now) {
			ch <- c.now
			delete(c.timers, ch)
		}
	}
}

// NextTimer is how far ahead the earliest armed timer is; false when none
// is. A test waits for it to know a worker has gone to sleep.
func (c *FakeClock) NextTimer() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var next time.Duration
	found := false
	for _, at := range c.timers {
		if d := at.Sub(c.now); !found || d < next {
			next, found = d, true
		}
	}
	return next, found
}

// AwaitTimer waits until the earliest armed timer is exactly d ahead.
func (c *FakeClock) AwaitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	WaitFor(t, "a timer "+d.String()+" ahead", func() bool {
		next, ok := c.NextTimer()
		return ok && next == d
	})
}
