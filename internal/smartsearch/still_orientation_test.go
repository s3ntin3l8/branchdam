package smartsearch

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

// seenEncoder keeps the frame it was asked to encode.
type seenEncoder struct{ frame []byte }

func (*seenEncoder) Ping(context.Context) error { return nil }

func (e *seenEncoder) EncodeImage(_ context.Context, data []byte) ([]float32, error) {
	e.frame = data
	return []float32{1, 0}, nil
}

func (*seenEncoder) EncodeText(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}

func TestRotatedStillReachesEncoderUpright(t *testing.T) {
	for o := 1; o <= 8; o++ {
		t.Run(fmt.Sprint(o), func(t *testing.T) {
			e := newEnv(t)
			path := filepath.Join(e.root, "archive", "photo.jpg")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, probetest.OrientedJPEG(t, probetest.Quadrants(1200, 800), o), 0o600); err != nil {
				t.Fatal(err)
			}
			id := e.node(path, e.locID)
			guard := storage.NewGuard([]storage.Location{{ID: e.locID, Name: "archive", RootPath: filepath.Dir(path), Tier: "TIER3_MASTER_ARCHIVE"}})
			enc := &seenEncoder{}
			w := NewWorker(e.db, guard, nil, nil, e.idx, e.config, 1, nil,
				WithFrameSource(faces.NewMediaFrames(nil, thumbs.New(t.TempDir(), guard, nil, 0))),
				WithEncoder(func(Config) Encoder { return enc }))
			if _, err := w.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if st := e.states()[id]; st.State != "DONE" {
				t.Fatalf("scan state %+v, want DONE", st)
			}
			probetest.RequireUpright(t, enc.frame, o, FrameMaxPx, 298)
		})
	}
}
