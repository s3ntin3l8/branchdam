// Package uploadhold makes background analysis (faces, smart search,
// on-screen text) wait while files are being uploaded. The upload handlers
// mark their requests with Begin; a worker asks Held before it starts a
// file and sleeps between passes with Sleep. State is in memory only.
package uploadhold

import (
	"context"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

const (
	// Quiet is how long after the last upload activity analysis resumes.
	Quiet = 60 * time.Second
	// MaxHold bounds one hold. Uploads less than Quiet apart belong to the
	// same hold; after MaxHold of it the workers run again, and only an
	// upload that follows a Quiet gap starts a new hold.
	MaxHold = 30 * time.Minute
)

// Clock is the time a Tracker reads and waits on (tests use a fake one).
// Durations only: it must keep advancing when internal/clock is frozen.
type Clock interface {
	Now() time.Time
	// NewTimer returns a channel that fires once after d, and a stop func.
	NewTimer(d time.Duration) (<-chan time.Time, func())
}

type realClock struct{}

func (realClock) Now() time.Time { return clock.Real() }

func (realClock) NewTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

// Tracker records upload activity. A nil Tracker never holds anything.
type Tracker struct {
	clock Clock

	mu       sync.Mutex
	inFlight int
	last     time.Time // end of the latest upload
	since    time.Time // start of the current hold
	holds    uint64    // holds started so far
	started  chan struct{}
}

// New creates a Tracker on the system clock.
func New() *Tracker { return NewWithClock(realClock{}) }

// NewWithClock creates a Tracker on c.
func NewWithClock(c Clock) *Tracker {
	return &Tracker{clock: c, started: make(chan struct{})}
}

// Begin marks an upload as in flight until the returned done func is
// called (defer it, so a failed or aborted upload is cleared too). Every
// Begin counts, even twice for one request; calling the same done again
// does nothing.
func (t *Tracker) Begin() (done func()) {
	if t == nil {
		return func() {}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock.Now()
	if t.inFlight == 0 && (t.last.IsZero() || now.Sub(t.last) >= Quiet) {
		t.since = now
		t.holds++
		close(t.started)
		t.started = make(chan struct{})
	}
	t.inFlight++
	return sync.OnceFunc(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.inFlight--
		t.last = t.clock.Now()
	})
}

// Held reports whether analysis must not start a new file now.
func (t *Tracker) Held() bool { return t.remaining() > 0 }

// remaining is how long to wait before looking again; 0 when not held.
// While an upload is in flight its end is unknown, so it is Quiet, the
// earliest the hold can end once that upload finishes.
func (t *Tracker) remaining() time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.remainingLocked()
}

func (t *Tracker) remainingLocked() time.Duration {
	if t.holds == 0 {
		return 0
	}
	now := t.clock.Now()
	wait := Quiet
	if t.inFlight == 0 {
		wait -= now.Sub(t.last)
	}
	return max(0, min(wait, MaxHold-now.Sub(t.since)))
}

// Mark is a worker's view of the holds before a pass; see Sleep.
type Mark struct {
	holds uint64
	held  bool
}

// Mark is taken before a pass and handed to Sleep after it.
func (t *Tracker) Mark() Mark {
	if t == nil {
		return Mark{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return Mark{holds: t.holds, held: t.remainingLocked() > 0}
}

// Sleep waits until a worker's next pass is due: interval has passed, kick
// fired, or a hold ended. If a hold was active at some point since mark
// (so the pass may have left files behind), or one starts during the sleep,
// Sleep returns when it ends instead of after interval. It returns false
// when ctx is done.
func (t *Tracker) Sleep(ctx context.Context, mark Mark, interval time.Duration, kick <-chan struct{}) bool {
	newTimer := realClock{}.NewTimer
	var started <-chan struct{}
	missed := false
	if t != nil {
		newTimer = t.clock.NewTimer
		t.mu.Lock()
		started = t.started
		missed = mark.held || mark.holds != t.holds || t.remainingLocked() > 0
		t.mu.Unlock()
	}
	if !missed {
		timer, stop := newTimer(interval)
		defer stop()
		select {
		case <-ctx.Done():
			return false
		case <-kick:
			return true
		case <-timer:
			return true
		case <-started:
		}
	}
	for {
		wait := t.remaining()
		if wait <= 0 {
			return ctx.Err() == nil
		}
		timer, stop := newTimer(wait)
		select {
		case <-ctx.Done():
			stop()
			return false
		case <-kick:
			stop()
			return true
		case <-timer:
		}
	}
}
