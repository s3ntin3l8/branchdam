package ocr

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

type countingRecognizer struct {
	Recognizer
	onFile func()
}

func (r countingRecognizer) Recognize(ctx context.Context, jpeg []byte) ([]Line, error) {
	r.onFile()
	return r.Recognizer.Recognize(ctx, jpeg)
}

func TestWorkerUploadHold(t *testing.T) {
	testutil.RunUploadHoldTests(t, func(t *testing.T, hold *uploadhold.Tracker, onFile func()) testutil.HoldWorker {
		e := newOcrEnv(t)
		for _, name := range []string{"a.jpg", "b.jpg"} {
			path := filepath.Join(e.root, "archive", name)
			e.write(path)
			e.node(path, 0)
		}
		w := e.worker(e.frames, WithUploadHold(hold))
		// e.worker installs its own recognizer after the options.
		base := w.engine
		w.engine = func(c Config) Recognizer { return countingRecognizer{base(c), onFile} }
		return testutil.HoldWorker{Start: func(ctx context.Context) { w.Start(ctx, time.Hour) }, Wait: w.Wait}
	})
}
