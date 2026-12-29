package faces

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

type countingDetector struct {
	Detector
	onFile func()
}

func (d countingDetector) Detect(ctx context.Context, jpeg []byte) ([]Detection, error) {
	d.onFile()
	return d.Detector.Detect(ctx, jpeg)
}

func TestWorkerUploadHold(t *testing.T) {
	testutil.RunUploadHoldTests(t, func(t *testing.T, hold *uploadhold.Tracker, onFile func()) testutil.HoldWorker {
		e := newEnv(t)
		e.node(".jpg", e.locID, []int{1})
		e.node(".jpg", e.locID, []int{2})
		w := e.worker(WithUploadHold(hold),
			WithDetector(func(Config) Detector { return countingDetector{e.world, onFile} }))
		return testutil.HoldWorker{Start: func(ctx context.Context) { w.Start(ctx, time.Hour) }, Wait: w.Wait}
	})
}
