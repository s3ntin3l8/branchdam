package workers

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestDeduperClaimRelease(t *testing.T) {
	d := NewDeduper[string]()
	if !d.Claim("a") {
		t.Fatal("first Claim(a) = false, want true")
	}
	if d.Claim("a") {
		t.Fatal("second Claim(a) = true, want false while a is in flight")
	}
	if d.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", d.Len())
	}
	d.Release("a")
	if !d.Claim("a") {
		t.Fatal("Claim(a) after Release = false, want true")
	}
	// Release is idempotent: a shutdown drain and a finishing worker may both
	// release the same key.
	d.Release("a")
	d.Release("a")
	if d.Len() != 0 {
		t.Fatalf("Len() after Release = %d, want 0", d.Len())
	}
}

func TestDeduperConcurrentClaimOnlyOneWins(t *testing.T) {
	d := NewDeduper[int]()
	const n = 64
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if d.Claim(7) {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("concurrent Claim(7) winners = %d, want exactly 1", got)
	}
}

func TestDeduperNilIsUsable(t *testing.T) {
	var d *Deduper[string]
	if !d.Claim("a") {
		t.Fatal("nil Deduper Claim = false, want true (no dedup configured)")
	}
	d.Release("a") // must not panic
	if d.Len() != 0 {
		t.Fatalf("nil Deduper Len() = %d, want 0", d.Len())
	}
}
