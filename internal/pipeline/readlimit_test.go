package pipeline

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadLimiterNilIsUnlimited(t *testing.T) {
	t.Parallel()
	var l *ReadLimiter
	for i := 0; i < 5; i++ {
		release, ok := l.Acquire(context.Background(), 1)
		if !ok {
			t.Fatalf("nil limiter Acquire #%d = false, want true", i)
		}
		defer release()
	}
	if l.Limit(1) != 0 {
		t.Errorf("nil limiter Limit(1) = %d, want 0", l.Limit(1))
	}
}

func TestReadLimiterBoundsOneLocationOnly(t *testing.T) {
	// Serial: asserts against a wall-clock limit.
	l := NewReadLimiter(map[int64]int{1: 1})
	if l.Limit(1) != 1 {
		t.Fatalf("Limit(1) = %d, want 1", l.Limit(1))
	}
	if l.Limit(2) != 0 {
		t.Fatalf("Limit(2) = %d, want 0 (unlimited)", l.Limit(2))
	}

	releaseA, ok := l.Acquire(context.Background(), 1)
	if !ok {
		t.Fatal("first Acquire(1) refused")
	}

	// A second slot for the limited location must wait.
	blocked := make(chan struct{})
	go func() {
		release, ok := l.Acquire(context.Background(), 1)
		if ok {
			release()
		}
		close(blocked)
	}()
	select {
	case <-blocked:
		t.Fatal("second Acquire(1) completed while the first slot was held")
	case <-time.After(50 * time.Millisecond):
	}

	// A different, unlimited location proceeds immediately.
	releaseB, ok := l.Acquire(context.Background(), 2)
	if !ok {
		t.Fatal("Acquire(2) refused, want unlimited")
	}
	releaseB()

	releaseA()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("second Acquire(1) never completed after the first slot was released")
	}
}

func TestReadLimiterAcquireHonorsContext(t *testing.T) {
	t.Parallel()
	l := NewReadLimiter(map[int64]int{1: 1})
	release, ok := l.Acquire(context.Background(), 1)
	if !ok {
		t.Fatal("first Acquire(1) refused")
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := l.Acquire(ctx, 1); ok {
		t.Fatal("Acquire(1) with a cancelled context = true, want false")
	}
}

func TestReadLimiterReleaseIsIdempotent(t *testing.T) {
	// Serial: asserts against a wall-clock limit.
	l := NewReadLimiter(map[int64]int{1: 1})
	release, ok := l.Acquire(context.Background(), 1)
	if !ok {
		t.Fatal("Acquire(1) refused")
	}
	release()
	release() // a shutdown path and the normal path may both call it

	var acquired atomic.Bool
	done := make(chan struct{})
	go func() {
		r, ok := l.Acquire(context.Background(), 1)
		if ok {
			acquired.Store(true)
			r()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Acquire(1) blocked after a double release -- the semaphore was over-released")
	}
	if !acquired.Load() {
		t.Fatal("Acquire(1) refused after release")
	}
}
