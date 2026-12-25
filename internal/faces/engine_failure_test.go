package faces

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"testing"
)

// flakyDetector times out on the first node's images only; diesWithCall makes
// the health check fail from that call on, like a real outage.
type flakyDetector struct {
	*world
	diesWithCall bool
	failed       bool
}

func (f *flakyDetector) Ping(context.Context) error {
	if f.diesWithCall && f.failed {
		return ErrUnavailable
	}
	return nil
}

func (f *flakyDetector) Detect(ctx context.Context, data []byte) ([]Detection, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width == 100 { // world index 0
		f.failed = true
		return nil, ErrUnavailable
	}
	return f.world.Detect(ctx, data)
}

func TestWorkerRecordsFailedWhenEngineAnswersPing(t *testing.T) {
	e := newEnv(t)
	bad, _ := e.node(".jpg", e.locID, []int{1})
	good, _ := e.node(".jpg", e.locID, []int{2})
	flaky := &flakyDetector{world: e.world}
	w := e.worker(WithDetector(func(Config) Detector { return flaky }))

	for range 3 {
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	s, err := e.db.Reader.GetFaceScanState(context.Background(), bad)
	if err != nil || s.State != "FAILED" || s.Attempts != 3 || s.Reason != "detect: engine timed out or returned a server error" {
		t.Fatalf("failing node state %+v, %v", s, err)
	}
	if s, err := e.db.Reader.GetFaceScanState(context.Background(), good); err != nil || s.State != "DONE" {
		t.Fatalf("second node state %+v, %v", s, err)
	}
}

func TestWorkerRecordsNothingWhenPingFailsToo(t *testing.T) {
	e := newEnv(t)
	e.node(".jpg", e.locID, []int{1})
	flaky := &flakyDetector{world: e.world, diesWithCall: true}
	w := e.worker(WithDetector(func(Config) Detector { return flaky }))

	if _, err := w.Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if n, err := e.db.Reader.CountFaceScanStates(context.Background()); err != nil || len(n) != 0 {
		t.Fatalf("outage wrote %v, %v", n, err)
	}
}
