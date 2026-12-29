// Package decodebudget is the process-wide memory budget for image decodes
// (#1846). A decode takes a share sized from the image header before it
// allocates, and returns it once the decoded image and its scaling scratch are
// gone.
//
// One rule keeps it free of deadlock: never acquire a share while holding
// one. Shares are only taken by probe.DecodeBounded, so release the previous
// image before decoding the next. Nothing may wait for a share inside a
// database write transaction either.
//
// The budget covers live memory in this process. The heap can grow past it
// before the garbage collector runs, and exiftool and ffmpeg use their own.
package decodebudget

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
)

// DefaultMB is the budget when the configuration leaves it unset.
const DefaultMB = 1024

// backgroundTurn is how many foreground grants may pass a waiting background
// decode before it is served next, so a long import cannot starve it.
const backgroundTurn = 4

// Budget is a weighted semaphore with two priority classes. Waiters of one
// class are served in order, and the next in line is never skipped for a
// smaller one behind it, so a large image is not starved either.
type Budget struct {
	mu       sync.Mutex
	capacity int64
	used     int64
	peak     int64
	fg, bg   []*waiter
	passed   int // foreground grants since a background one, while one waited
}

type waiter struct {
	n       int64
	ready   chan struct{}
	granted bool
}

// New returns a Budget of capacity bytes (at least 1).
func New(capacity int64) *Budget { return &Budget{capacity: max(capacity, 1)} }

var process atomic.Pointer[Budget]

func init() { Configure(0) }

// Default is the budget every decode in this process shares.
func Default() *Budget { return process.Load() }

// Configure replaces the process budget with one of mb megabytes; mb <= 0 is
// DefaultMB. Call it at startup, before anything decodes.
func Configure(mb int) {
	if mb <= 0 {
		mb = DefaultMB
	}
	process.Store(New(int64(mb) << 20))
}

// SetForTest replaces the process budget with one of capacity bytes and
// returns it with a func restoring the previous one.
func SetForTest(capacity int64) (*Budget, func()) {
	b := New(capacity)
	prev := process.Swap(b)
	return b, func() { process.Store(prev) }
}

type backgroundKey struct{}

// Background marks ctx as background work: its decodes wait behind uploads,
// scans and interactive requests. An unmarked ctx is foreground.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

// Share is a held part of a Budget. A nil Share is valid and holds nothing.
type Share struct {
	b    *Budget
	n    int64
	once sync.Once
}

// Release returns the share. It is safe to call more than once.
func (s *Share) Release() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.b.mu.Lock()
		defer s.b.mu.Unlock()
		s.b.used -= s.n
		s.b.dispatch()
	})
}

// Acquire waits for n bytes. A request larger than the whole budget is cut to
// it, so that image runs alone instead of waiting forever. The wait ends with
// ctx's error when ctx ends; time spent waiting does not count against a
// deadline made by WithTimeout.
func (b *Budget) Acquire(ctx context.Context, n int64) (*Share, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	background := ctx.Value(backgroundKey{}) != nil

	b.mu.Lock()
	w := &waiter{n: min(max(n, 1), b.capacity), ready: make(chan struct{})}
	if background {
		b.bg = append(b.bg, w)
	} else {
		b.fg = append(b.fg, w)
	}
	b.dispatch()
	granted := w.granted
	b.mu.Unlock()
	if granted {
		return &Share{b: b, n: w.n}, nil
	}

	resume := pause(ctx)
	defer resume()
	select {
	case <-w.ready:
		return &Share{b: b, n: w.n}, nil
	case <-ctx.Done():
		b.mu.Lock()
		defer b.mu.Unlock()
		if w.granted {
			b.used -= w.n
		} else {
			same := func(x *waiter) bool { return x == w }
			b.fg = slices.DeleteFunc(b.fg, same)
			b.bg = slices.DeleteFunc(b.bg, same)
		}
		// Leaving the head of a queue can let the ones behind it in.
		b.dispatch()
		return nil, ctx.Err()
	}
}

// dispatch grants waiters while the next in line fits. b.mu is held.
func (b *Budget) dispatch() {
	for {
		queue := &b.fg
		if len(b.bg) > 0 && (len(b.fg) == 0 || b.passed >= backgroundTurn) {
			queue = &b.bg
		}
		if len(*queue) == 0 {
			return
		}
		w := (*queue)[0]
		if b.used+w.n > b.capacity {
			return
		}
		*queue = slices.Delete(*queue, 0, 1)
		if queue == &b.fg && len(b.bg) > 0 {
			b.passed++
		} else {
			b.passed = 0
		}
		b.used += w.n
		b.peak = max(b.peak, b.used)
		w.granted = true
		close(w.ready)
	}
}

// Stats is a snapshot of a Budget.
type Stats struct {
	Capacity, Used, Peak int64
	Waiting              int
}

// Stats returns a snapshot.
func (b *Budget) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Stats{Capacity: b.capacity, Used: b.used, Peak: b.peak, Waiting: len(b.fg) + len(b.bg)}
}
