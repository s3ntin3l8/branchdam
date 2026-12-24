// Package testutil holds helpers shared by the tests of several packages.
package testutil

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"testing"
	"time"
)

// TimeoutScaleEnv multiplies every deadline taken from Timeout. Raise it on a
// loaded machine or under -race.
const TimeoutScaleEnv = "BRANCHDAM_TEST_TIMEOUT_SCALE"

// Timeout returns base scaled by TimeoutScaleEnv (default 1), capped just short
// of t's own deadline so the caller's failure message still gets printed.
func Timeout(t *testing.T, base time.Duration) time.Duration {
	t.Helper()
	d, err := scaled(base, os.Getenv(TimeoutScaleEnv))
	if err != nil {
		t.Fatal(err)
	}
	if deadline, ok := t.Deadline(); ok {
		d = capped(d, time.Until(deadline))
	}
	return d
}

func scaled(base time.Duration, scale string) (time.Duration, error) {
	if scale == "" {
		return base, nil
	}
	f, err := strconv.ParseFloat(scale, 64)
	// The negated comparison also rejects NaN.
	if err != nil || !(f > 0) {
		return 0, fmt.Errorf("%s=%q: want a number above 0", TimeoutScaleEnv, scale)
	}
	if d := float64(base) * f; d < math.MaxInt64 {
		return time.Duration(d), nil
	}
	return math.MaxInt64, nil
}

// capped limits d to remaining, less a margin of a tenth of it (at most 1s).
func capped(d, remaining time.Duration) time.Duration {
	return min(d, remaining-min(remaining/10, time.Second))
}
