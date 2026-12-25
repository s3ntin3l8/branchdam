package transcribe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// hungMedia blocks its probe or extraction (block is "probe" or "extract")
// until ctx ends.
type hungMedia struct {
	block   string
	started chan struct{}
}

func (h hungMedia) wait(ctx context.Context) error {
	if h.started != nil {
		h.started <- struct{}{}
	}
	<-ctx.Done()
	return ctx.Err()
}

func (h hungMedia) Probe(ctx context.Context, _ string) (MediaInfo, error) {
	if h.block == "probe" {
		return MediaInfo{}, h.wait(ctx)
	}
	return MediaInfo{DurationSeconds: 0.05, HasAudio: true}, nil
}

func (h hungMedia) ExtractAudio(ctx context.Context, _ string) (string, error) {
	return "", h.wait(ctx)
}

func hungNode(t *testing.T) (*env, int64) {
	t.Helper()
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e, e.node(clip, MediaInfo{})
}

func hungWorker(e *env, h hungMedia, opts ...Option) *Worker {
	opts = append([]Option{
		WithTranscriber(func(Config) Transcriber { return e.engine }),
		WithMediaProbe(h),
		WithAudioExtractor(h),
	}, opts...)
	return NewWorker(e.db, nil, nil, e.config, 1, nil, opts...)
}

func TestHungMediaCallFailsTheTranscription(t *testing.T) {
	for block, reason := range map[string]string{
		"probe":   "probe: timed out after",
		"extract": "extract audio: timed out after",
	} {
		t.Run(block, func(t *testing.T) {
			e, id := hungNode(t)
			// The probed 50 ms clip is added to the extraction floor.
			w := hungWorker(e, hungMedia{block: block}, WithMediaTimeouts(50*time.Millisecond, 10*time.Millisecond))
			ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
			defer cancel()
			s, err := w.Run(ctx)
			if err != nil || s.Failed != 1 {
				t.Fatalf("run = %+v, %v", s, err)
			}
			tr := e.transcripts()[id]
			if tr.State != "FAILED" || tr.Attempts != 1 || !strings.Contains(tr.Error, reason) {
				t.Fatalf("transcript = %+v", tr)
			}
		})
	}
}

func TestShutdownDuringMediaCallRecordsNothing(t *testing.T) {
	for _, block := range []string{"probe", "extract"} {
		t.Run(block, func(t *testing.T) {
			e, id := hungNode(t)
			started := make(chan struct{}, 1)
			w := hungWorker(e, hungMedia{block: block, started: started})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-started
				cancel()
			}()
			if _, err := w.Run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("run err = %v", err)
			}
			if tr, ok := e.transcripts()[id]; ok {
				t.Fatalf("shutdown recorded %+v", tr)
			}
		})
	}
}

func TestAudioExtractTimeoutScalesWithTheClip(t *testing.T) {
	if got := audioExtractTimeout(audioExtractFloor, 0); got != 35*time.Minute {
		t.Errorf("unknown length = %v", got)
	}
	if got := audioExtractTimeout(audioExtractFloor, time.Hour); got != 65*time.Minute {
		t.Errorf("one hour = %v", got)
	}
}
