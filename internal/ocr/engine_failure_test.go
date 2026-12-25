package ocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"path/filepath"
	"testing"
)

// flakyRecognizer times out on 8x8 video frames only; diesWithCall makes the
// health check fail from that call on, like a real outage.
type flakyRecognizer struct {
	*fakeRecognizer
	diesWithCall bool
	failed       bool
}

func (f *flakyRecognizer) Ping(context.Context) error {
	if f.diesWithCall && f.failed {
		return fmt.Errorf("ping: %w", ErrUnavailable)
	}
	return nil
}

func (f *flakyRecognizer) Recognize(ctx context.Context, data []byte) ([]Line, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width == 8 {
		f.failed = true
		return nil, fmt.Errorf("%w: Post \"http://ocr.internal/ocr\": deadline exceeded", ErrUnavailable)
	}
	return f.fakeRecognizer.Recognize(ctx, data)
}

func TestWorkerRecordsFailedWhenEngineAnswersPing(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "long.mp4")
	still := filepath.Join(e.root, "archive", "still.jpg")
	e.write(clip)
	e.write(still)
	bad, good := e.node(clip, 0.4), e.node(still, 0)
	w := e.worker(e.frames)
	flaky := &flakyRecognizer{fakeRecognizer: e.engine}
	w.engine = func(Config) Recognizer { return flaky }

	for range 3 {
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	scans := e.scans()
	if s := scans[bad]; s.State != "FAILED" || s.Attempts != 3 || s.Error != "recognize: engine timed out or returned a server error" {
		t.Fatalf("failing node scan %+v", s)
	}
	if s := scans[good]; s.State != "DONE" {
		t.Fatalf("second node scan %+v", s)
	}
}

func TestWorkerRecordsNothingWhenPingFailsToo(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "long.mp4")
	e.write(clip)
	e.node(clip, 0.4)
	w := e.worker(e.frames)
	flaky := &flakyRecognizer{fakeRecognizer: e.engine, diesWithCall: true}
	w.engine = func(Config) Recognizer { return flaky }

	if _, err := w.Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(e.scans()) != 0 {
		t.Fatalf("outage wrote %+v", e.scans())
	}
}
