package geotag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func failingReader(path string) *fakeTelemetryReader {
	return &fakeTelemetryReader{errByPath: map[string]error{path: errors.New("exiftool failed")}}
}

func (e *env) failure(node int64) (telemetryFailure, bool) {
	e.t.Helper()
	v, ok := e.internalMeta(node, djiTrackErrorKey)
	var f telemetryFailure
	if ok {
		if err := json.Unmarshal([]byte(v), &f); err != nil {
			e.t.Fatal(err)
		}
	}
	return f, ok
}

// pastBackoff moves the clock beyond the longest retry wait.
func pastBackoff(t *testing.T) {
	t.Helper()
	clock.Freeze(clock.Now().Add(telemetryBackoffMax + time.Hour))
	t.Cleanup(clock.Unfreeze)
}

func TestTelemetryBackoff(t *testing.T) {
	for attempts, want := range map[int64]time.Duration{
		1: time.Hour, 2: 2 * time.Hour, 3: 4 * time.Hour, 8: 128 * time.Hour,
		9: 7 * 24 * time.Hour, 1000: 7 * 24 * time.Hour,
	} {
		if got := telemetryBackoff(attempts); got != want {
			t.Errorf("telemetryBackoff(%d) = %s, want %s", attempts, got, want)
		}
	}
}

func TestDJITelemetryFailureBacksOff(t *testing.T) {
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	clock.Freeze(start)
	t.Cleanup(clock.Unfreeze)
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0200", ".mp4")
	path := filepath.Join(e.root, "DJI_0200.mp4")
	reader := failingReader(path)
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	e.run1(w)
	clock.Freeze(start.Add(time.Hour - time.Second))
	e.run1(w)
	if reader.calls != 1 {
		t.Fatalf("calls inside the window = %d, want 1", reader.calls)
	}
	clock.Freeze(start.Add(time.Hour))
	e.run1(w)
	if reader.calls != 2 {
		t.Fatalf("calls at retryAt = %d, want 2", reader.calls)
	}
	want := start.Add(3 * time.Hour).Unix()
	if f, _ := e.failure(vid); f.Attempts != 2 || f.RetryAt != want {
		t.Fatalf("failure = %+v, want 2 attempts and retryAt %d", f, want)
	}

	// A changed mtime makes it a candidate at once, counting from one again.
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "fedcba9876543210"
		return q.RefreshMediaNodeAfterInPlaceWrite(context.Background(), sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: vid, SizeBytes: 1, MtimeUnix: 1_700_000_001, FastHash: &hash,
		})
	})
	e.run1(w)
	if reader.calls != 3 {
		t.Fatalf("calls after mtime change = %d, want 3", reader.calls)
	}
	if f, _ := e.failure(vid); f.Attempts != 1 {
		t.Fatalf("failure = %+v, want 1 attempt on the new stamp", f)
	}

	// A read that succeeds drops the marker.
	delete(reader.errByPath, path)
	clock.Freeze(start.Add(48 * time.Hour))
	e.run1(w)
	if f, ok := e.failure(vid); ok {
		t.Fatalf("failure = %+v, want removed", f)
	}
	if _, ok := e.internalMeta(vid, djiTrackStampKey); !ok {
		t.Fatalf("%s not set", djiTrackStampKey)
	}
}

func TestDJITelemetryMissingToolIsNotAFailure(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0201", ".mp4")
	reader := &fakeTelemetryReader{errByPath: map[string]error{
		filepath.Join(e.root, "DJI_0201.mp4"): probe.ErrToolUnavailable,
	}}
	e.run1(NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader)))
	if f, ok := e.failure(vid); ok {
		t.Fatalf("failure = %+v, want none", f)
	}
}

func TestSRTReadFailureBacksOff(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0202", ".mp4")
	srt := e.nodeNamed("DJI_0202", ".srt")
	e.edge(vid, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	reader := &fakeTelemetryReader{}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	e.run1(w) // the .srt is not on disk
	e.run1(w)
	if reader.calls != 1 {
		t.Fatalf("calls = %d, want 1", reader.calls)
	}
	if f, ok := e.failure(vid); !ok || f.Attempts != 1 {
		t.Fatalf("failure = %+v, %v; want 1 attempt", f, ok)
	}
}

func TestSRTReadError(t *testing.T) {
	e := newEnv(t)
	// A directory opens but cannot be read.
	path := filepath.Join(e.root, "DJI_0203.srt")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(e.db, e.guard, nil)
	if _, _, err := w.readSRT(context.Background(), path); err == nil {
		t.Fatal("readSRT of an unreadable file returned no error")
	}
}

// blockingReader blocks until its context ends, after reporting each call.
type blockingReader struct{ started chan struct{} }

func (b *blockingReader) ReadDJITelemetry(ctx context.Context, _ string) ([]probe.DJITelemetryFrame, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestDJITelemetryReadTimeout(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0204", ".mp4")
	reader := &blockingReader{started: make(chan struct{}, 2)}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithReadTimeout(20*time.Millisecond))

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
	defer cancel()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if f, ok := e.failure(vid); !ok || f.Attempts != 1 {
		t.Fatalf("failure = %+v, %v; want 1 attempt", f, ok)
	}
}

func TestDJITelemetryCancelRecordsNothing(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0205", ".mp4")
	reader := &blockingReader{started: make(chan struct{}, 1)}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-reader.started
		cancel()
	}()
	if _, err := w.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if f, ok := e.failure(vid); ok {
		t.Fatalf("failure = %+v, want none", f)
	}
}
