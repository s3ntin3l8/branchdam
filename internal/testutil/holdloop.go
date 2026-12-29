package testutil

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

// HoldWorker is a background worker under RunUploadHoldTests.
type HoldWorker struct {
	// Start starts the worker's own loop with an interval of an hour.
	Start func(ctx context.Context)
	Wait  func()
}

// RunUploadHoldTests checks that a worker's loop honours an upload hold.
// setup builds a worker on hold with exactly two files to process, one at a
// time, calling onFile when it starts on each.
func RunUploadHoldTests(t *testing.T, setup func(t *testing.T, hold *uploadhold.Tracker, onFile func()) HoldWorker) {
	t.Helper()
	type run struct {
		clock  *FakeClock
		hold   *uploadhold.Tracker
		files  atomic.Int64
		hook   func()
		w      HoldWorker
		ctx    context.Context
		cancel context.CancelFunc
	}
	newRun := func(t *testing.T) *run {
		r := &run{clock: NewFakeClock()}
		r.hold = uploadhold.NewWithClock(r.clock)
		r.w = setup(t, r.hold, func() {
			if r.files.Add(1) == 1 && r.hook != nil {
				r.hook()
			}
		})
		r.ctx, r.cancel = context.WithCancel(context.Background())
		return r
	}
	start := func(t *testing.T, r *run) {
		r.w.Start(r.ctx)
		t.Cleanup(func() { r.cancel(); r.w.Wait() })
	}
	files := func(t *testing.T, r *run, want int64) {
		t.Helper()
		WaitFor(t, "files processed", func() bool { return r.files.Load() == want })
	}

	t.Run("held during an upload, resumes after the quiet period", func(t *testing.T) {
		r := newRun(t)
		done := r.hold.Begin()
		start(t, r)
		r.clock.AwaitTimer(t, uploadhold.Quiet)
		files(t, r, 0)
		done()
		r.clock.Advance(uploadhold.Quiet - time.Second)
		if d, ok := r.clock.NextTimer(); !ok || d != time.Second {
			t.Fatalf("next timer = %v, %v; want 1s", d, ok)
		}
		files(t, r, 0)
		r.clock.Advance(time.Second)
		files(t, r, 2)
	})

	t.Run("released after the maximum hold", func(t *testing.T) {
		r := newRun(t)
		defer r.hold.Begin()() // still in flight at the end
		start(t, r)
		for range int(uploadhold.MaxHold / uploadhold.Quiet) {
			r.clock.AwaitTimer(t, uploadhold.Quiet)
			if n := r.files.Load(); n != 0 {
				t.Fatalf("%d files started during the hold", n)
			}
			r.clock.Advance(uploadhold.Quiet)
		}
		files(t, r, 2)
	})

	t.Run("an upload arriving mid-pass holds the remaining files", func(t *testing.T) {
		r := newRun(t)
		var once sync.Once
		var done func()
		r.hook = func() { once.Do(func() { done = r.hold.Begin() }) }
		start(t, r)
		r.clock.AwaitTimer(t, uploadhold.Quiet)
		files(t, r, 1)
		done()
		r.clock.Advance(uploadhold.Quiet)
		files(t, r, 2)
	})

	t.Run("shutdown while held returns promptly", func(t *testing.T) {
		r := newRun(t)
		defer r.hold.Begin()()
		r.w.Start(r.ctx)
		r.clock.AwaitTimer(t, uploadhold.Quiet)
		r.cancel()
		stopped := make(chan struct{})
		go func() { r.w.Wait(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(Timeout(t, 10*time.Second)):
			t.Fatal("Wait did not return")
		}
		if n := r.files.Load(); n != 0 {
			t.Fatalf("%d files started while held", n)
		}
	})
}

// WaitFor polls until ok, failing the test after a scaled deadline.
func WaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := clock.Real().Add(Timeout(t, 10*time.Second))
	for !ok() {
		if clock.Real().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}
