package decodebudget

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"slices"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func acquire(t *testing.T, b *Budget, ctx context.Context, n int64) *Share {
	t.Helper()
	s, err := b.Acquire(ctx, n)
	if err != nil {
		t.Fatalf("Acquire(%d): %v", n, err)
	}
	return s
}

// queue starts an Acquire that must wait and returns once it is queued.
func queue(t *testing.T, b *Budget, ctx context.Context, n int64) <-chan *Share {
	t.Helper()
	before := b.Stats().Waiting
	got := make(chan *Share, 1)
	go func() {
		s, err := b.Acquire(ctx, n)
		if err != nil {
			close(got)
			return
		}
		got <- s
	}()
	waitFor(t, func() bool { return b.Stats().Waiting == before+1 })
	return got
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(testutil.Timeout(t, 5*time.Second))
	for !cond() {
		select {
		case <-deadline:
			t.Fatal("condition never became true")
		case <-time.After(time.Millisecond):
		}
	}
}

func receive(t *testing.T, ch <-chan *Share) *Share {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(testutil.Timeout(t, 5*time.Second)):
		t.Fatal("waiter was never granted")
		return nil
	}
}

func TestOversizedRunsAlone(t *testing.T) {
	b := New(100)
	ctx := context.Background()
	small := acquire(t, b, ctx, 10)
	big := queue(t, b, ctx, 1000)
	// Nothing may slip in past the oversized image while it waits.
	later := queue(t, b, ctx, 10)
	small.Release()
	s := receive(t, big)
	if got := b.Stats(); got.Used != 100 || got.Waiting != 1 {
		t.Errorf("stats = %+v, want the oversized share alone", got)
	}
	s.Release()
	receive(t, later).Release()
}

func TestReleaseIsIdempotentAndNilSafe(t *testing.T) {
	b := New(100)
	s := acquire(t, b, context.Background(), 60)
	s.Release()
	s.Release()
	(*Share)(nil).Release()
	if got := b.Stats().Used; got != 0 {
		t.Errorf("used = %d, want 0", got)
	}
}

func TestCancelledWaiterReleasesNothing(t *testing.T) {
	b := New(100)
	held := acquire(t, b, context.Background(), 80)
	ctx, cancel := context.WithCancel(context.Background())
	head := queue(t, b, ctx, 50)
	behind := queue(t, b, context.Background(), 20)
	cancel()
	// The waiter behind the cancelled head fits, so it is let in.
	s := receive(t, behind)
	if _, ok := <-head; ok {
		t.Fatal("cancelled waiter was granted")
	}
	if got := b.Stats().Used; got != 100 {
		t.Errorf("used = %d, want 100: the two real holders", got)
	}
	s.Release()
	held.Release()
	if got := b.Stats().Used; got != 0 {
		t.Errorf("used = %d, want 0", got)
	}
	if _, err := b.Acquire(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("Acquire with a cancelled ctx = %v", err)
	}
}

// grantOrder queues one waiter per entry ('f' or 'b') behind a full budget,
// each as big as the whole budget, and returns the order they are served in.
func grantOrder(t *testing.T, classes string) string {
	t.Helper()
	b := New(1)
	held := acquire(t, b, context.Background(), 1)
	order := make(chan byte, len(classes))
	for i := range classes {
		class := classes[i]
		ctx := context.Background()
		if class == 'b' {
			ctx = Background(ctx)
		}
		ch := queue(t, b, ctx, 1)
		go func() {
			s := <-ch
			order <- class
			s.Release()
		}()
	}
	held.Release()
	var got []byte
	for range classes {
		select {
		case c := <-order:
			got = append(got, c)
		case <-time.After(testutil.Timeout(t, 5*time.Second)):
			t.Fatal("waiter was never granted")
		}
	}
	return string(got)
}

func TestForegroundOvertakesBackground(t *testing.T) {
	if got := grantOrder(t, "bbff"); got != "ffbb" {
		t.Errorf("order = %s, want ffbb", got)
	}
}

func TestBackgroundIsNotStarved(t *testing.T) {
	got := grantOrder(t, "bbffffffffff")
	if want := "ffffbffffbff"; got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
}

func TestWithTimeoutStopsWhileWaiting(t *testing.T) {
	b := New(1)
	held := acquire(t, b, context.Background(), 1)
	const limit = 200 * time.Millisecond
	outer, cancelOuter := WithTimeout(context.Background(), limit)
	defer cancelOuter()
	ctx, cancel := WithTimeout(outer, limit)
	defer cancel()
	ch := queue(t, b, ctx, 1)
	time.Sleep(2 * limit)
	if err := errors.Join(ctx.Err(), outer.Err()); err != nil {
		t.Fatalf("deadline ran while waiting: %v", err)
	}
	held.Release()
	receive(t, ch).Release()

	// It runs again afterwards, and derived contexts see DeadlineExceeded.
	child, cancelChild := context.WithCancel(ctx)
	defer cancelChild()
	select {
	case <-child.Done():
	case <-time.After(testutil.Timeout(t, 5*time.Second)):
		t.Fatal("deadline never fired")
	}
	for name, c := range map[string]context.Context{"ctx": ctx, "child": child} {
		if !errors.Is(c.Err(), context.DeadlineExceeded) {
			t.Errorf("%s.Err() = %v, want DeadlineExceeded", name, c.Err())
		}
	}
	if _, err := b.Acquire(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Acquire after expiry = %v", err)
	}
}

func TestWithTimeoutCancel(t *testing.T) {
	ctx, cancel := WithTimeout(context.Background(), time.Hour)
	cancel()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Errorf("Err = %v, want Canceled", ctx.Err())
	}
}

func TestWithTimeoutSeesACancelledParentAtOnce(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel := WithTimeout(parent, time.Hour)
	defer cancel()
	cancelParent()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Errorf("Err = %v, want Canceled", ctx.Err())
	}
}

func TestCost(t *testing.T) {
	photo := image.Config{ColorModel: color.YCbCrModel, Width: 7952, Height: 5304}
	const mb = 1 << 20
	for _, tc := range []struct {
		name     string
		use      Use
		min, max int64
	}{
		{"decode only", Use{}, 120 * mb, 125 * mb},
		{"thumbnail", Use{MaxEdge: 512}, 200 * mb, 220 * mb},
		{"frame", Use{MaxEdge: 1600}, 390 * mb, 420 * mb},
		{"phash", Use{PHash: true}, 260 * mb, 290 * mb},
	} {
		if got := Cost(photo, tc.use, JPEGFrame{}); got < tc.min || got > tc.max {
			t.Errorf("%s: cost = %d MB, want %d-%d", tc.name, got/mb, tc.min/mb, tc.max/mb)
		}
	}
	// The scratch grows with the source height, whichever edge is longer.
	portrait := image.Config{ColorModel: color.YCbCrModel, Width: 5304, Height: 7952}
	if a, b := Cost(portrait, Use{MaxEdge: 1600}, JPEGFrame{}), Cost(photo, Use{MaxEdge: 1600}, JPEGFrame{}); slices.Min([]int64{a, b}) < 390*mb {
		t.Errorf("portrait = %d, landscape = %d", a/mb, b/mb)
	}
}

// A baseline 4:2:0 header from Go's encoder, and the same marked
// progressive.
func TestReadJPEGFrame(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewYCbCr(image.Rect(0, 0, 64, 48), image.YCbCrSubsampleRatio420), nil); err != nil {
		t.Fatal(err)
	}
	baseline := buf.Bytes()
	progressive := bytes.Replace(baseline, []byte{0xff, 0xc0}, []byte{0xff, 0xc2}, 1)
	for _, tc := range []struct {
		data []byte
		want JPEGFrame
	}{
		{baseline, JPEGFrame{Samples: 6, Per: 4}},
		{progressive, JPEGFrame{Progressive: true, Samples: 6, Per: 4}},
		{baseline[:20], JPEGFrame{}},
		{[]byte("not a jpeg"), JPEGFrame{}},
	} {
		if got := ReadJPEGFrame(bytes.NewReader(tc.data)); got != tc.want {
			t.Errorf("ReadJPEGFrame = %+v, want %+v", got, tc.want)
		}
	}
	// A progressive 4:4:4 photo holds 12 bytes per pixel of coefficients
	// beside its pixels.
	cfg := image.Config{ColorModel: color.YCbCrModel, Width: 1000, Height: 1000}
	if got := Cost(cfg, Use{}, JPEGFrame{Progressive: true, Samples: 3, Per: 1}); got != 15_000_000 {
		t.Errorf("progressive 4:4:4 cost = %d, want 15000000", got)
	}
}
