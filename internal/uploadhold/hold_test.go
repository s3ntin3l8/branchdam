package uploadhold_test

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

func TestHeld(t *testing.T) {
	c := testutil.NewFakeClock()
	tr := uploadhold.NewWithClock(c)
	held := func(want bool, when string) {
		t.Helper()
		if got := tr.Held(); got != want {
			t.Fatalf("%s: Held = %v, want %v", when, got, want)
		}
	}
	held(false, "before any upload")

	first, second := tr.Begin(), tr.Begin()
	c.Advance(10 * time.Minute)
	held(true, "during a long upload")
	first()
	first() // a second call must not release the other upload
	c.Advance(2 * time.Minute)
	held(true, "one upload still in flight")
	second()
	c.Advance(uploadhold.Quiet - time.Second)
	held(true, "inside the quiet period")
	c.Advance(time.Second)
	held(false, "after the quiet period")
}

func TestMaxHoldThenNewHold(t *testing.T) {
	c := testutil.NewFakeClock()
	tr := uploadhold.NewWithClock(c)
	// A continuous import: gaps shorter than the quiet period.
	for c2 := time.Duration(0); c2 < uploadhold.MaxHold; c2 += 30 * time.Second {
		if !tr.Held() && c2 > 0 {
			t.Fatalf("released after %v", c2)
		}
		tr.Begin()()
		c.Advance(30 * time.Second)
	}
	for range 100 {
		tr.Begin()()
		if tr.Held() {
			t.Fatal("a continuing import was held again after the maximum")
		}
		c.Advance(30 * time.Second)
	}
	c.Advance(uploadhold.Quiet)
	defer tr.Begin()()
	if !tr.Held() {
		t.Fatal("a later import was not held")
	}
}

// An idle worker is woken by an upload and runs again when the hold ends,
// not at its next interval.
func TestSleepIdleWorkerResumesAfterUpload(t *testing.T) {
	c := testutil.NewFakeClock()
	tr := uploadhold.NewWithClock(c)
	woke := make(chan bool, 1)
	mark := tr.Mark()
	go func() { woke <- tr.Sleep(context.Background(), mark, time.Hour, nil) }()
	c.AwaitTimer(t, time.Hour)
	tr.Begin()()
	c.AwaitTimer(t, uploadhold.Quiet)
	c.Advance(uploadhold.Quiet)
	select {
	case ok := <-woke:
		if !ok {
			t.Fatal("Sleep = false")
		}
	case <-time.After(testutil.Timeout(t, 10*time.Second)):
		t.Fatal("not woken")
	}
}

// A hold that began and ended during the pass leaves no time to sleep, and
// is not reported again by the next mark.
func TestSleepAfterMissedHold(t *testing.T) {
	c := testutil.NewFakeClock()
	tr := uploadhold.NewWithClock(c)
	mark := tr.Mark()
	tr.Begin()()
	c.Advance(uploadhold.Quiet)
	if !tr.Sleep(context.Background(), mark, time.Hour, nil) {
		t.Fatal("Sleep = false")
	}
	kick := make(chan struct{}, 1)
	kick <- struct{}{}
	if !tr.Sleep(context.Background(), tr.Mark(), time.Hour, kick) {
		t.Fatal("Sleep = false on a kick")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if tr.Sleep(ctx, tr.Mark(), time.Hour, nil) {
		t.Fatal("Sleep = true with a done context")
	}
}

func TestNilTracker(t *testing.T) {
	var tr *uploadhold.Tracker
	tr.Begin()()
	if tr.Held() {
		t.Fatal("nil tracker held")
	}
	kick := make(chan struct{}, 1)
	kick <- struct{}{}
	if !tr.Sleep(context.Background(), tr.Mark(), time.Hour, kick) {
		t.Fatal("Sleep = false")
	}
}
