package ocr

import (
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// budgetRecognizer fails a recognition that starts while the worker still
// holds part of the decode budget.
type budgetRecognizer struct{ *fakeRecognizer }

func (r budgetRecognizer) Recognize(ctx context.Context, data []byte) ([]Line, error) {
	if used := decodebudget.Default().Stats().Used; used != 0 {
		return nil, fmt.Errorf("recognizing while holding %d bytes of the decode budget", used)
	}
	return r.fakeRecognizer.Recognize(ctx, data)
}

// A real still decode takes a share and returns it before the engine call.
// Not parallel: the budget is process-wide.
func TestStillReleasesItsShareBeforeRecognition(t *testing.T) {
	budget, restore := decodebudget.SetForTest(1 << 30)
	t.Cleanup(restore)
	e := newOcrEnv(t)
	path := filepath.Join(e.root, "archive", "photo.jpg")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, 3000, 2000)), nil); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	id := e.node(path, 0)
	guard := storage.NewGuard([]storage.Location{{ID: e.locID, Name: "archive", RootPath: filepath.Dir(path), Tier: "TIER3_MASTER_ARCHIVE"}})
	w := e.worker(faces.NewMediaFrames(nil, thumbs.New(t.TempDir(), guard, nil, 0)))
	// e.worker wires e.engine; swap in the checking one.
	WithRecognizer(func(Config) Recognizer { return budgetRecognizer{e.engine} })(w)

	if _, err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.scans()[id]; got.State != "DONE" {
		t.Errorf("scan = %s %q, want DONE", got.State, got.Error)
	}
	if got := budget.Stats(); got.Used != 0 || got.Peak == 0 || got.Peak > got.Capacity {
		t.Errorf("budget = %+v", got)
	}
}
