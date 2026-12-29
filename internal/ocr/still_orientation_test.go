package ocr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// seenRecognizer keeps the frame it was asked to read.
type seenRecognizer struct{ frame []byte }

func (*seenRecognizer) Ping(context.Context) error { return nil }

func (r *seenRecognizer) Recognize(_ context.Context, data []byte) ([]Line, error) {
	r.frame = data
	return nil, nil
}

func TestRotatedStillReachesRecognizerUpright(t *testing.T) {
	for o := 1; o <= 8; o++ {
		t.Run(fmt.Sprint(o), func(t *testing.T) {
			e := newOcrEnv(t)
			path := filepath.Join(e.root, "archive", "photo.jpg")
			e.write(path)
			if err := os.WriteFile(path, probetest.OrientedJPEG(t, probetest.Quadrants(2400, 1600), o), 0o600); err != nil {
				t.Fatal(err)
			}
			e.node(path, 0)
			guard := storage.NewGuard([]storage.Location{{ID: e.locID, Name: "archive", RootPath: filepath.Dir(path), Tier: "TIER3_MASTER_ARCHIVE"}})
			rec := &seenRecognizer{}
			w := NewWorker(e.db, guard, faces.NewMediaFrames(nil, thumbs.New(t.TempDir(), guard, nil, 0)),
				e.config, 1, nil, WithRecognizer(func(Config) Recognizer { return rec }))
			if _, err := w.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			probetest.RequireUpright(t, rec.frame, o, frameMaxPx, 1280)
		})
	}
}
