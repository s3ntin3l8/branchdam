//go:build unix

package geotag

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// blockingSRT pairs a video with a .srt that is a FIFO, so reading it blocks.
// The cleanup opens the write end, which releases the goroutine readSRT left
// behind.
func blockingSRT(t *testing.T, e *env, stem string) (vid int64, path string) {
	t.Helper()
	vid = e.nodeNamed(stem, ".mp4")
	srt := e.nodeNamed(stem, ".srt")
	e.edge(vid, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	path = filepath.Join(e.root, stem+".srt")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	return vid, path
}

func TestSRTReadTimeout(t *testing.T) {
	e := newEnv(t)
	vid, _ := blockingSRT(t, e, "DJI_0206")
	w := NewWorker(e.db, e.guard, nil, WithReadTimeout(20*time.Millisecond))

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
	defer cancel()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if f, ok := e.failure(vid); !ok || f.Attempts != 1 {
		t.Fatalf("failure = %+v, %v; want 1 attempt", f, ok)
	}
}

func TestSRTReadCancelRecordsNothing(t *testing.T) {
	e := newEnv(t)
	vid, path := blockingSRT(t, e, "DJI_0207")
	w := NewWorker(e.db, e.guard, nil)

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := w.Run(ctx)
		done <- err
	}()
	// A non-blocking open of the write end succeeds only once the read side
	// is being opened.
	var writer *os.File
	for writer == nil {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		switch {
		case err == nil:
			writer = f
		case !errors.Is(err, syscall.ENXIO) || ctx.Err() != nil:
			t.Fatalf("open write end: %v", err)
		default:
			time.Sleep(time.Millisecond)
		}
	}
	defer func() { _ = writer.Close() }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if f, ok := e.failure(vid); ok {
		t.Fatalf("failure = %+v, want none", f)
	}
}
