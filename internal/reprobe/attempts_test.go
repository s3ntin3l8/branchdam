package reprobe

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

func freeze(t *testing.T, at time.Time) {
	t.Helper()
	clock.Freeze(at)
	t.Cleanup(clock.Unfreeze)
}

// pass runs one batch, which is a whole pass in these tests.
func (e *env) pass(t *testing.T) Stats {
	t.Helper()
	stats, err := e.worker.ProcessBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !stats.PassDone {
		t.Fatalf("stats = %+v, want a finished pass", stats)
	}
	return stats
}

func (e *env) attempt(t *testing.T, id int64) (sqlcgen.ReprobeAttempt, bool) {
	t.Helper()
	a, err := e.db.Reader.GetReprobeAttempt(context.Background(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return a, true
}

// goneNode indexes a file and deletes it.
func (e *env) goneNode(t *testing.T) sqlcgen.MediaNode {
	t.Helper()
	n := e.index(t, "gone.jpg", "EXIF:Make=Gone\n")
	if err := os.Remove(n.FilePath); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFailedFileBacksOff(t *testing.T) {
	e := newEnv(t)
	start := time.Unix(1_800_000_000, 0)
	freeze(t, start)
	var logs bytes.Buffer
	e.worker = NewWorker(pipeline.ScanDeps{DB: e.db, Guard: e.guard, Prober: e.prober},
		slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	n := e.goneNode(t)

	if stats := e.pass(t); stats.Failed != 1 {
		t.Fatalf("first pass = %+v, want one failure", stats)
	}
	a, ok := e.attempt(t, n.ID)
	if !ok || a.Attempts != 1 || a.RetryAt != start.Add(time.Hour).Unix() || a.LastError == "" {
		t.Fatalf("attempt = %+v, %v; want 1 attempt, retry in an hour", a, ok)
	}

	// Not opened again before retry_at.
	clock.Freeze(start.Add(time.Hour - time.Second))
	if stats := e.pass(t); stats.Failed != 0 {
		t.Fatalf("before retry_at = %+v, want the file left alone", stats)
	}
	second := start.Add(time.Hour)
	clock.Freeze(second)
	if stats := e.pass(t); stats.Failed != 1 {
		t.Fatalf("at retry_at = %+v, want it read again", stats)
	}
	a, _ = e.attempt(t, n.ID)
	if a.Attempts != 2 || a.RetryAt != second.Add(2*time.Hour).Unix() {
		t.Fatalf("attempt = %+v, want the wait doubled", a)
	}
	if warns := strings.Count(logs.String(), "level=WARN"); warns != 1 {
		t.Fatalf("%d warnings, want only the first failure:\n%s", warns, logs.String())
	}

	// A new mtime makes it a candidate at once and restarts the count.
	if _, err := e.db.ExecInTx(context.Background(),
		`UPDATE media_nodes SET mtime_unix = mtime_unix + 1 WHERE id = ?`, n.ID); err != nil {
		t.Fatal(err)
	}
	if stats := e.pass(t); stats.Failed != 1 {
		t.Fatalf("after mtime change = %+v, want it read again", stats)
	}
	if a, _ = e.attempt(t, n.ID); a.Attempts != 1 || a.MtimeUnix != n.MtimeUnix+1 {
		t.Fatalf("attempt = %+v, want a fresh count for the new mtime", a)
	}
}

func TestSuccessfulRereadDeletesTheAttempt(t *testing.T) {
	e := newEnv(t)
	start := time.Unix(1_800_000_000, 0)
	freeze(t, start)
	const content = "EXIF:Make=Gone\n"
	n := e.goneNode(t)
	e.pass(t)

	// The share comes back.
	if err := os.WriteFile(n.FilePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	mtime := time.Unix(n.MtimeUnix, 0)
	if err := os.Chtimes(n.FilePath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	clock.Freeze(start.Add(time.Hour))
	if stats := e.pass(t); stats.Refreshed != 1 {
		t.Fatalf("stats = %+v, want one refreshed", stats)
	}
	if a, ok := e.attempt(t, n.ID); ok {
		t.Fatalf("attempt survived the refresh: %+v", a)
	}
}

func TestFileThatComesBackChangedDropsTheAttempt(t *testing.T) {
	e := newEnv(t)
	start := time.Unix(1_800_000_000, 0)
	freeze(t, start)
	n := e.goneNode(t)
	e.pass(t)

	if err := os.WriteFile(n.FilePath, []byte("other bytes, another size\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clock.Freeze(start.Add(time.Hour))
	if stats := e.pass(t); stats.SkippedChanged != 1 {
		t.Fatalf("stats = %+v, want it left to the scan", stats)
	}
	if a, ok := e.attempt(t, n.ID); ok {
		t.Fatalf("attempt survived: %+v", a)
	}
}

func TestStaleAttemptIsDeleted(t *testing.T) {
	e := newEnv(t)
	freeze(t, time.Unix(1_800_000_000, 0))
	n := e.goneNode(t)
	e.pass(t)

	// Something else (a scan) re-reads the node.
	if _, err := e.db.ExecInTx(context.Background(),
		`UPDATE media_nodes SET probe_fingerprint = ? WHERE id = ?`, e.prober.Fingerprint(), n.ID); err != nil {
		t.Fatal(err)
	}
	e.pass(t)
	if a, ok := e.attempt(t, n.ID); ok {
		t.Fatalf("attempt survived: %+v", a)
	}
}

func TestBackoffIsCapped(t *testing.T) {
	for attempts, want := range map[int64]time.Duration{
		1: time.Hour, 2: 2 * time.Hour, 8: 128 * time.Hour, 9: 7 * 24 * time.Hour, 10_000: 7 * 24 * time.Hour,
	} {
		if got := backoff(attempts); got != want {
			t.Errorf("backoff(%d) = %v, want %v", attempts, got, want)
		}
	}
}
