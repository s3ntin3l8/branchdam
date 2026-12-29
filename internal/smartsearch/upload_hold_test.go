package smartsearch

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

type countingEncoder struct {
	Encoder
	onFile func()
}

func (c countingEncoder) EncodeImage(ctx context.Context, jpeg []byte) ([]float32, error) {
	c.onFile()
	return c.Encoder.EncodeImage(ctx, jpeg)
}

func TestWorkerUploadHold(t *testing.T) {
	testutil.RunUploadHoldTests(t, func(t *testing.T, hold *uploadhold.Tracker, onFile func()) testutil.HoldWorker {
		e := newEnv(t)
		for _, name := range []string{"a.png", "b.png"} {
			path := filepath.Join(e.root, "exports", name)
			writePNG(t, path)
			e.node(path, e.expID)
		}
		w := e.worker()
		WithUploadHold(hold)(w)
		base := w.encoder
		w.encoder = func(c Config) Encoder { return countingEncoder{base(c), onFile} }
		return testutil.HoldWorker{Start: func(ctx context.Context) { w.Start(ctx, time.Hour) }, Wait: w.Wait}
	})
}
