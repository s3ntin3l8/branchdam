package httpapi

import (
	"context"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

// timedOutEngine answers its health check but times out every real call, for
// all four engine interfaces.
type timedOutEngine struct{}

func (timedOutEngine) Ping(context.Context) error { return nil }

func (timedOutEngine) Recognize(context.Context, []byte) ([]ocr.Line, error) {
	return nil, ocr.ErrUnavailable
}

func (timedOutEngine) Detect(context.Context, []byte) ([]faces.Detection, error) {
	return nil, faces.ErrUnavailable
}

func (timedOutEngine) EncodeImage(context.Context, []byte) ([]float32, error) {
	return nil, smartsearch.ErrUnavailable
}

func (timedOutEngine) EncodeText(context.Context, string) ([]float32, error) {
	return nil, smartsearch.ErrUnavailable
}

type timedOutTranscriber struct{ timedOutEngine }

func (timedOutTranscriber) Transcribe(context.Context, io.Reader, string, string, string, bool, bool) (transcribe.Result, error) {
	return transcribe.Result{}, transcribe.ErrUnavailable
}

type stubMedia struct{ dir string }

func (stubMedia) Duration(context.Context, string) float64 { return 0 }
func (stubMedia) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return nil, nil
}
func (stubMedia) Still(context.Context, string, int) (thumbs.Still, error) {
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 16, 16))}, nil
}
func (stubMedia) Probe(context.Context, string) (transcribe.MediaInfo, error) {
	return transcribe.MediaInfo{HasAudio: true, DurationSeconds: 5}, nil
}
func (m stubMedia) ExtractAudio(context.Context, string) (string, error) {
	path := filepath.Join(m.dir, "audio.wav")
	return path, os.WriteFile(path, []byte("wav"), 0o600)
}

// A per-file engine failure reaches the Processing failures list with its
// reason, for every engine-backed worker.
func TestProcessingFailuresListShowsEngineTimeouts(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	ctx := context.Background()
	media := stubMedia{dir: t.TempDir()}
	node := func(name, ext string) int64 {
		f.seq++
		var id int64
		f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198abcd-0000-7000-8000-%012d", f.seq), StorageLocationID: f.loc,
				FilePath: f.root + "/" + name, FileName: name, FileExt: ext, SizeBytes: 100, MtimeUnix: 200,
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			id = n.ID
			return err
		})
		return id
	}
	still, audio := node("still.jpg", ".jpg"), node("talk.wav", ".wav")

	cases := []struct {
		worker, reason string
		node           int64
		run            func() error
	}{
		{db.WorkerOCR, "recognize: engine timed out or returned a server error", still, func() error {
			cfg := ocr.Config{Enabled: true, URL: "http://ocr.invalid", MaxFramesPerClip: 1}
			_, err := ocr.NewWorker(f.srv.db, nil, media, func() ocr.Config { return cfg }, 1, nil,
				ocr.WithRecognizer(func(ocr.Config) ocr.Recognizer { return timedOutEngine{} })).Run(ctx)
			return err
		}},
		{db.WorkerFaces, "detect: engine timed out or returned a server error", still, func() error {
			cfg := faces.Config{Enabled: true, MLURL: "http://ml.invalid", Model: "face", FrameMaxPx: 640, MaxFramesPerClip: 1, FrameIntervalSec: 10}
			_, err := faces.NewWorker(f.srv.db, nil, nil, nil, nil, func() faces.Config { return cfg }, 1, nil,
				faces.WithFrameSource(media),
				faces.WithDetector(func(faces.Config) faces.Detector { return timedOutEngine{} })).Run(ctx)
			return err
		}},
		{db.WorkerSmartSearch, "encode: engine timed out or returned a server error", still, func() error {
			cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid", Model: "clip", MaxFramesPerClip: 1, FrameIntervalSec: 10}
			_, err := smartsearch.NewWorker(f.srv.db, nil, nil, nil, smartsearch.NewIndex(), func() smartsearch.Config { return cfg }, 1, nil,
				smartsearch.WithFrameSource(media),
				smartsearch.WithEncoder(func(smartsearch.Config) smartsearch.Encoder { return timedOutEngine{} })).Run(ctx)
			return err
		}},
		{db.WorkerTranscription, "transcribe: engine timed out or returned a server error", audio, func() error {
			cfg := transcribe.Config{Enabled: true, URL: "http://whisper.invalid", Model: "whisper", MaxDurationMin: 10}
			_, err := transcribe.NewWorker(f.srv.db, nil, nil, func() transcribe.Config { return cfg }, 1, nil,
				transcribe.WithTranscriber(func(transcribe.Config) transcribe.Transcriber { return timedOutTranscriber{} }),
				transcribe.WithMediaProbe(media), transcribe.WithAudioExtractor(media)).Run(ctx)
			return err
		}},
	}
	for _, c := range cases {
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.worker, err)
		}
		got := f.list("?worker=" + c.worker)
		if len(got.Items) != 1 || got.Items[0].AssetID != c.node || got.Items[0].Error != c.reason {
			t.Fatalf("%s failures = %+v", c.worker, got.Items)
		}
	}
}
