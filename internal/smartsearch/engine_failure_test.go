package smartsearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// flakyEncoder times out on 64 px wide images only; diesWithCall makes the
// health check fail from that call on, like a real outage.
type flakyEncoder struct {
	diesWithCall bool
	failed       bool
}

func (f *flakyEncoder) Ping(context.Context) error {
	if f.diesWithCall && f.failed {
		return fmt.Errorf("ping: %w", ErrUnavailable)
	}
	return nil
}

func (f *flakyEncoder) EncodeImage(_ context.Context, data []byte) ([]float32, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width == 64 {
		f.failed = true
		return nil, fmt.Errorf("deadline exceeded: %w", ErrUnavailable)
	}
	return []float32{1, 0, 0, 0}, nil
}

func (f *flakyEncoder) EncodeText(context.Context, string) ([]float32, error) {
	return []float32{1, 0, 0, 0}, nil
}

func TestWorkerRecordsFailedWhenEngineAnswersPing(t *testing.T) {
	e := newEnv(t)
	slow := filepath.Join(e.root, "archive", "slow.png")
	writePNG(t, slow) // 64 px wide
	small := filepath.Join(e.root, "archive", "small.png")
	f, err := os.Create(small)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	bad, good := e.node(slow, e.locID), e.node(small, e.locID)
	w := e.worker()
	enc := &flakyEncoder{}
	w.encoder = func(Config) Encoder { return enc }
	warns := &testutil.WarnLog{}
	w.log = slog.New(warns)

	for range 3 {
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	states := e.states()
	if s := states[bad]; s.State != "FAILED" || s.Attempts != 3 || s.Reason != "encode: engine timed out or returned a server error" {
		t.Fatalf("failing node %+v", s)
	}
	if s := states[good]; s.State != "DONE" {
		t.Fatalf("second node %+v", s)
	}
	// Once per failing item per pass.
	if got := warns.Nodes("engine failed on this file"); !slices.Equal(got, []int64{bad, bad, bad}) {
		t.Fatalf("warned for nodes %v, want %d once per pass", got, bad)
	}
}

func TestWorkerRecordsNothingWhenPingFailsToo(t *testing.T) {
	e := newEnv(t)
	slow := filepath.Join(e.root, "archive", "slow.png")
	writePNG(t, slow)
	e.node(slow, e.locID)
	w := e.worker()
	enc := &flakyEncoder{diesWithCall: true}
	w.encoder = func(Config) Encoder { return enc }
	warns := &testutil.WarnLog{}
	w.log = slog.New(warns)

	if _, err := w.Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if st := e.states(); len(st) != 0 {
		t.Fatalf("outage wrote %+v", st)
	}
	if got := warns.Nodes("engine failed on this file"); len(got) != 0 {
		t.Fatalf("outage warned for nodes %v", got)
	}
}

func TestClipScanWarnsOncePerItem(t *testing.T) {
	warns := &testutil.WarnLog{}
	scan := clipScan{log: slog.New(warns), node: 7}
	enc := &flakyEncoder{}
	for ms := range int64(3) {
		if err := scan.add(context.Background(), enc, &thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 64, 64))}, ms); err != nil {
			t.Fatal(err)
		}
	}
	if got := warns.Nodes("engine failed on this file"); !slices.Equal(got, []int64{7}) {
		t.Fatalf("warned for nodes %v, want one for node 7", got)
	}
}
