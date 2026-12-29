package decodebudget

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// WithTimeout is context.WithTimeout for work that decodes: the clock stops
// while Acquire waits for a share, so a busy server does not time a file out.
// A plain context.WithTimeout between this one and the decode is not paused.
// Its Deadline method reports only the parent's deadline, because this one
// moves: do not use it to size anything.
func WithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	inner, cancel := context.WithCancelCause(parent)
	t := &timer{left: d, started: clock.Real()}
	t.outer, _ = parent.Value(timerKey{}).(*timer)
	t.timer = time.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
	c := &deadlineContext{Context: inner, timer: t, done: make(chan struct{})}
	// A done channel of its own makes contexts derived from c ask c.Err, so
	// they see DeadlineExceeded too.
	context.AfterFunc(inner, func() { close(c.done) })
	return c, func() {
		t.timer.Stop()
		cancel(context.Canceled)
	}
}

type timerKey struct{}

type timer struct {
	mu      sync.Mutex
	timer   *time.Timer
	left    time.Duration
	started time.Time
	paused  int
	outer   *timer // the enclosing WithTimeout, paused with this one
}

type deadlineContext struct {
	context.Context
	timer *timer
	done  chan struct{}
}

func (c *deadlineContext) Done() <-chan struct{} { return c.done }

func (c *deadlineContext) Err() error {
	if c.Context.Err() == nil {
		return nil
	}
	// done is closed by a goroutine of its own: wait for it, so that Err is
	// set as soon as a parent is cancelled and never before Done is closed.
	<-c.done
	if errors.Is(context.Cause(c.Context), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

func (c *deadlineContext) Value(key any) any {
	if key == (timerKey{}) {
		return c.timer
	}
	return c.Context.Value(key)
}

// pause stops the clock of every WithTimeout above ctx until the returned
// func is called.
func pause(ctx context.Context) (resume func()) {
	first, _ := ctx.Value(timerKey{}).(*timer)
	for t := first; t != nil; t = t.outer {
		t.mu.Lock()
		// A timer that already fired stays expired.
		if t.paused == 0 && t.timer.Stop() {
			t.left -= clock.Real().Sub(t.started)
			t.paused = 1
		} else if t.paused > 0 {
			t.paused++
		}
		t.mu.Unlock()
	}
	return func() {
		for t := first; t != nil; t = t.outer {
			t.mu.Lock()
			if t.paused > 0 {
				if t.paused--; t.paused == 0 {
					t.started = clock.Real()
					t.timer.Reset(max(t.left, 0))
				}
			}
			t.mu.Unlock()
		}
	}
}
