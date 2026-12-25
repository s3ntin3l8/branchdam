package transcribe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// namedAudio writes the source's base name as the audio, so an engine fake
// can tell the clips apart.
type namedAudio struct{ dir string }

func (a namedAudio) ExtractAudio(_ context.Context, path string) (string, error) {
	f, err := os.CreateTemp(a.dir, "audio-*.wav")
	if err != nil {
		return "", err
	}
	_, _ = f.WriteString(filepath.Base(path))
	return f.Name(), f.Close()
}

// flakyTranscriber times out on long.mp4 only; diesWithCall makes the health
// check fail from that call on, like a real outage.
type flakyTranscriber struct {
	*fakeEngine
	diesWithCall bool
	failed       bool
}

func (f *flakyTranscriber) Ping(context.Context) error {
	if f.diesWithCall && f.failed {
		return fmt.Errorf("ping: %w", ErrUnavailable)
	}
	return nil
}

func (f *flakyTranscriber) Transcribe(ctx context.Context, audio io.Reader, filename, model, language string, words, speechFilter bool) (Result, error) {
	data, err := io.ReadAll(audio)
	if err != nil {
		return Result{}, err
	}
	if string(data) == "long.mp4" {
		f.failed = true
		return Result{}, fmt.Errorf("deadline exceeded: %w", ErrUnavailable)
	}
	return f.fakeEngine.Transcribe(ctx, strings.NewReader(string(data)), filename, model, language, words, speechFilter)
}

func flakyClip(t *testing.T, e *env, name string) int64 {
	t.Helper()
	clip := filepath.Join(e.root, "archive", name)
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
}

func flakyWorker(e *env, f *flakyTranscriber) *Worker {
	w := e.worker()
	w.engine = func(Config) Transcriber { return f }
	w.audio = namedAudio{dir: e.audio.dir}
	return w
}

func TestWorkerRecordsFailedWhenEngineAnswersPing(t *testing.T) {
	e := newEnv(t)
	bad, good := flakyClip(t, e, "long.mp4"), flakyClip(t, e, "short.mp4")
	w := flakyWorker(e, &flakyTranscriber{fakeEngine: e.engine})
	warns := &testutil.WarnLog{}
	w.log = slog.New(warns)

	for range 3 {
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	rows := e.transcripts()
	if r := rows[bad]; r.State != "FAILED" || r.Attempts != 3 || r.Error != "transcribe: engine timed out or returned a server error" {
		t.Fatalf("failing node %+v", r)
	}
	if r := rows[good]; r.State != "DONE" {
		t.Fatalf("second node %+v", r)
	}
	// Once per failing item per pass.
	if got := warns.Nodes("engine failed on this file"); !slices.Equal(got, []int64{bad, bad, bad}) {
		t.Fatalf("warned for nodes %v, want %d once per pass", got, bad)
	}
}

func TestWorkerRecordsNothingWhenPingFailsToo(t *testing.T) {
	e := newEnv(t)
	flakyClip(t, e, "long.mp4")
	w := flakyWorker(e, &flakyTranscriber{fakeEngine: e.engine, diesWithCall: true})
	warns := &testutil.WarnLog{}
	w.log = slog.New(warns)

	if _, err := w.Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if rows := e.transcripts(); len(rows) != 0 {
		t.Fatalf("outage wrote %+v", rows)
	}
	if got := warns.Nodes("engine failed on this file"); len(got) != 0 {
		t.Fatalf("outage warned for nodes %v", got)
	}
}
