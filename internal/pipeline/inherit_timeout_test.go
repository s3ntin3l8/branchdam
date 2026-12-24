package pipeline

import (
	"testing"
	"time"
)

func TestInheritWriteTimeoutScalesWithSize(t *testing.T) {
	t.Parallel()
	if got := inheritWriteTimeout(0); got != InheritWriteTimeout {
		t.Fatalf("size 0: got %v", got)
	}
	if got := inheritWriteTimeout(100); got != InheritWriteTimeout {
		t.Fatalf("small file: got %v", got)
	}
	got := inheritWriteTimeout(20 << 30)
	if got < 10*time.Minute {
		t.Fatalf("20 GiB deadline too short: %v", got)
	}
}
