package testutil

import (
	"math"
	"testing"
	"time"
)

func TestScaled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		scale string
		want  time.Duration
		ok    bool
	}{
		{"", time.Second, true},
		{"3", 3 * time.Second, true},
		{"0.5", 500 * time.Millisecond, true},
		{"1e300", math.MaxInt64, true},
		{"0", 0, false},
		{"-1", 0, false},
		{"NaN", 0, false},
		{"fast", 0, false},
	} {
		got, err := scaled(time.Second, tc.scale)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("scaled(1s, %q) = %v, %v; want %v, ok=%v", tc.scale, got, err, tc.want, tc.ok)
		}
	}
}

func TestCapped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ d, remaining, want time.Duration }{
		{time.Second, time.Minute, time.Second},
		{time.Hour, time.Minute, 59 * time.Second},
		{time.Hour, 5 * time.Second, 4500 * time.Millisecond},
	} {
		if got := capped(tc.d, tc.remaining); got != tc.want {
			t.Errorf("capped(%v, %v) = %v, want %v", tc.d, tc.remaining, got, tc.want)
		}
	}
}

// Not parallel: t.Setenv forbids it.
func TestTimeoutAppliesScale(t *testing.T) {
	t.Setenv(TimeoutScaleEnv, "3")
	if got := Timeout(t, time.Second); got != 3*time.Second {
		t.Errorf("Timeout(1s) at scale 3 = %v, want 3s", got)
	}
}

func TestTimeoutCapsAtTestDeadline(t *testing.T) {
	t.Setenv(TimeoutScaleEnv, "")
	deadline, ok := t.Deadline()
	if !ok {
		t.Skip("no test deadline (-timeout 0)")
	}
	before := time.Until(deadline)
	if got := Timeout(t, before+time.Hour); got >= before {
		t.Errorf("Timeout = %v, want under the %v left before the test deadline", got, before)
	}
}
