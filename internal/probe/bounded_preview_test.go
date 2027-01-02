package probe

import (
	"bufio"
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// fakeTool writes an executable that prints data and returns its path.
func fakeTool(t *testing.T, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "out"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(dir, "tool")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexec cat '"+filepath.Join(dir, "out")+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return tool
}

func rawFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shot.arw")
	if err := os.WriteFile(path, []byte("raw"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func smallJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOverLimitPreviewIsNotDecoded(t *testing.T) {
	tool := fakeTool(t, probetest.OverLimitJPEG(t))
	path := rawFile(t)
	p := (&Prober{exiftoolPath: tool, ffmpegPath: tool}).WithGuard(storage.NewGuard([]storage.Location{{
		ID: 1, Name: "test", RootPath: filepath.Dir(path), Tier: "TIER1_CACHE",
	}}))
	ctx := t.Context()

	t.Run("preview", func(t *testing.T) {
		probetest.RequireSmallAlloc(t, func() {
			if got, err := p.ExtractPreviewJPEG(ctx, path); got != nil || err != nil {
				t.Errorf("ExtractPreviewJPEG = %d bytes, %v; want nil, nil", len(got), err)
			}
		})
	})
	t.Run("phash", func(t *testing.T) {
		probetest.RequireSmallAlloc(t, func() {
			if got, err := p.ExtractPHashWithOrientation(ctx, path, 1); got != nil || err != nil {
				t.Errorf("ExtractPHashWithOrientation = %v, %v; want nil, nil", got, err)
			}
		})
	})
	t.Run("video poster", func(t *testing.T) {
		probetest.RequireSmallAlloc(t, func() {
			if got, err := p.ExtractVideoPoster(ctx, path); got != nil || err != nil {
				t.Errorf("ExtractVideoPoster = %d bytes, %v; want nil, nil", len(got), err)
			}
		})
	})
}

func TestOneShotExiftoolOutputLimit(t *testing.T) {
	data := smallJPEG(t)
	p := &Prober{exiftoolPath: fakeTool(t, data), maxExiftoolOutput: len(data)}
	path := rawFile(t)
	if got, err := p.ExtractPreviewJPEG(t.Context(), path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("preview at the limit = %d bytes, %v", len(got), err)
	}

	p.maxExiftoolOutput--
	if _, err := p.readExiftool(t.Context(), previewImageArgs(path)); !errors.Is(err, ErrExiftoolOutputTooLarge) {
		t.Fatalf("readExiftool = %v, want ErrExiftoolOutputTooLarge", err)
	}
	// An oversized preview counts as absent, so callers do not retry it.
	if got, err := p.ExtractPreviewJPEG(t.Context(), path); got != nil || err != nil {
		t.Fatalf("ExtractPreviewJPEG = %d bytes, %v; want nil, nil", len(got), err)
	}
	if _, err := p.Exif(t.Context(), path); !errors.Is(err, ErrExiftoolOutputTooLarge) {
		t.Fatalf("Exif = %v, want ErrExiftoolOutputTooLarge", err)
	}
}

// The tool keeps writing far more than the limit and a pipe buffer.
func TestOneShotExiftoolOutputLimitStopsTool(t *testing.T) {
	p := &Prober{exiftoolPath: fakeTool(t, make([]byte, 4<<20)), maxExiftoolOutput: 1024}
	if _, err := p.readExiftool(t.Context(), previewImageArgs(rawFile(t))); !errors.Is(err, ErrExiftoolOutputTooLarge) {
		t.Fatalf("readExiftool = %v, want ErrExiftoolOutputTooLarge", err)
	}
}

func TestStayOpenOutputLimitReplacesProcess(t *testing.T) {
	requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	ctx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	var processes []*exec.Cmd
	p.exiftoolPool.onStart = func(cmd *exec.Cmd) { processes = append(processes, cmd) }

	p.maxExiftoolOutput = 64
	if _, err := p.Exif(ctx, path); !errors.Is(err, ErrExiftoolOutputTooLarge) {
		t.Fatalf("Exif = %v, want ErrExiftoolOutputTooLarge", err)
	}
	assertExiftoolReaped(t, processes[0])

	// The fixture gets a thumbnail over the limit; it counts as absent.
	thumb := filepath.Join(t.TempDir(), "thumb.jpg")
	if err := os.WriteFile(thumb, smallJPEG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(p.exiftoolPath, "-overwrite_original", "-ThumbnailImage<="+thumb, "--", path).CombinedOutput(); err != nil {
		t.Fatalf("embed thumbnail: %v\n%s", err, out)
	}
	if got, err := p.ExtractPreviewJPEG(ctx, path); got != nil || err != nil {
		t.Fatalf("ExtractPreviewJPEG = %d bytes, %v; want nil, nil", len(got), err)
	}

	p.maxExiftoolOutput = 0
	if got, err := p.ExtractPreviewJPEG(ctx, path); len(got) == 0 || err != nil {
		t.Fatalf("ExtractPreviewJPEG after an oversized response = %d bytes, %v", len(got), err)
	}
	if len(processes) != 3 {
		t.Fatalf("started %d processes, want 3", len(processes))
	}
}

func TestReadExiftoolOutputLimit(t *testing.T) {
	trailer := []byte("marker\n{ready1}\n")
	for _, tc := range []struct {
		name string
		size int
		want error
	}{
		{"at limit", 10_000, nil},
		{"over limit", 10_001, ErrExiftoolOutputTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(strings.Repeat("x", tc.size) + string(trailer)))
			got, err := readExiftoolOutput(r, trailer, 10_000)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil && len(got) != tc.size {
				t.Fatalf("got %d bytes, want %d", len(got), tc.size)
			}
		})
	}
}

func TestExiftoolOutputLimitByReadKind(t *testing.T) {
	for _, args := range [][]string{previewImageArgs("a"), exiftoolArgs("a"), exiftoolArgs("-ee3")} {
		if got := exiftoolOutputLimit(exiftoolReadArgs(args)); got != MaxToolOutputBytes {
			t.Errorf("limit for %v = %d, want the default limit", args, got)
		}
	}
	if got := exiftoolOutputLimit(exiftoolReadArgs(djiTelemetryExiftoolArgs("a"))); got != MaxTelemetryOutputBytes {
		t.Errorf("limit for a telemetry read = %d, want the telemetry limit", got)
	}
}

func TestVideoFrameOutputLimit(t *testing.T) {
	data := smallJPEG(t)
	p := &Prober{ffmpegPath: fakeTool(t, data), maxFrameOutput: len(data)}
	path := rawFile(t)
	if got, err := p.ExtractVideoFrame(t.Context(), path, 0); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("frame at the limit = %d bytes, %v", len(got), err)
	}
	p.maxFrameOutput--
	if got, err := p.ExtractVideoFrame(t.Context(), path, 0); got != nil || err != nil {
		t.Errorf("ExtractVideoFrame = %d bytes, %v; want nil, nil", len(got), err)
	}
	if got, err := p.ExtractVideoPoster(t.Context(), path); got != nil || err != nil {
		t.Errorf("ExtractVideoPoster = %d bytes, %v; want nil, nil", len(got), err)
	}
}
