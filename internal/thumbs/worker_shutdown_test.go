package thumbs

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// recordingHandler collects the messages of Warn and Error records.
type recordingHandler struct {
	mu   sync.Mutex
	msgs []string
}

func (h *recordingHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Level.String()+" "+r.Message)
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingHandler) messages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.msgs...)
}

func TestWorkerShutdownDuringGenerationIsNotAFailure(t *testing.T) {
	for _, state := range []string{"PENDING", "READY"} {
		t.Run(state, func(t *testing.T) {
			// A fake ffmpeg that signals it has started, then blocks until
			// the cancelled ctx kills it.
			bin := t.TempDir()
			started := filepath.Join(t.TempDir(), "started")
			script := "#!/bin/sh\n: > \"$FFMPEG_STARTED\"\nexec sleep 600\n"
			if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o755); err != nil {
				t.Fatalf("write fake ffmpeg: %v", err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FFMPEG_STARTED", started)

			database := openWorkerTestDB(t)
			locDir := t.TempDir()
			locationID := seedTestLocation(t, database, locDir)
			videoPath := filepath.Join(locDir, "clip.mp4")
			if err := os.WriteFile(videoPath, []byte("video"), 0o644); err != nil {
				t.Fatalf("write video: %v", err)
			}
			node := seedTestNode(t, database, locationID, "d1", videoPath)
			if state == "READY" {
				// An outdated version sends the node down the regeneration path.
				if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
					return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
						ID: node.ID, ThumbState: "READY", ThumbVersion: "0",
					})
				}); err != nil {
					t.Fatalf("SetThumbState: %v", err)
				}
			}
			before, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
			if err != nil {
				t.Fatalf("GetMediaNodeByID before: %v", err)
			}

			logs := &recordingHandler{}
			cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
			w := NewWorker(database, cache, slog.New(logs))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var stats Stats
			var passErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				stats, passErr = w.ProcessPending(ctx)
			}()

			deadline := time.After(testutil.Timeout(t, 10*time.Second))
			for {
				if _, err := os.Stat(started); err == nil {
					break
				}
				select {
				case <-done:
					t.Fatalf("pass returned before generation started: %+v, %v", stats, passErr)
				case <-deadline:
					t.Fatal("generation did not start")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			select {
			case <-done:
			case <-time.After(testutil.Timeout(t, 10*time.Second)):
				t.Fatal("pass did not return after cancel")
			}

			if passErr != nil || stats != (Stats{Claimed: 1}) {
				t.Errorf("pass = %+v, %v; want only Claimed=1", stats, passErr)
			}
			if msgs := logs.messages(); len(msgs) != 0 {
				t.Errorf("logged %q, want nothing", msgs)
			}
			after, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
			if err != nil {
				t.Fatalf("GetMediaNodeByID after: %v", err)
			}
			if after.ThumbState != before.ThumbState || after.ThumbAttempts != before.ThumbAttempts {
				t.Errorf("thumb_state/attempts = %q/%d, want unchanged %q/%d",
					after.ThumbState, after.ThumbAttempts, before.ThumbState, before.ThumbAttempts)
			}
		})
	}
}
