package probe

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// TestAudioExtractArgs pins the shape the transcription worker depends on:
// mono 16 kHz WAV, video dropped, and the source path only ever an -i value.
func TestAudioExtractArgs(t *testing.T) {
	got := strings.Join(audioExtractArgs("/mnt/footage/clip.mp4", "/data/tmp/a.wav"), " ")
	for _, want := range []string{"-vn", "-ac 1", "-ar 16000", "-c:a pcm_s16le", "-f wav", "-i /mnt/footage/clip.mp4"} {
		if !strings.Contains(got, want) {
			t.Errorf("args %q missing %q", got, want)
		}
	}
	for _, forbidden := range []string{"-overwrite_original", "-y /mnt/footage"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("args %q contain %q", got, forbidden)
		}
	}
}

func TestExtractAudioRealFile(t *testing.T) {
	requireTool(t, "ffmpeg")
	path := makeFixtureMP4(t, t.TempDir())
	dir := t.TempDir()

	p := New()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 30*time.Second))
	defer cancel()

	out, err := p.ExtractAudio(ctx, path, dir)
	if err != nil {
		t.Fatalf("ExtractAudio: %v", err)
	}
	defer func() { _ = os.Remove(out) }()
	if filepath.Dir(out) != dir {
		t.Errorf("temp file %q outside %q", out, dir)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		t.Fatalf("extracted audio is not a WAV: %q", data[:min(12, len(data))])
	}
}

func TestExtractAudioNoAudioStream(t *testing.T) {
	requireTool(t, "ffmpeg")
	path := filepath.Join(t.TempDir(), "silent.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi",
		"-i", "testsrc=size=64x64:rate=5:duration=1", "-pix_fmt", "yuv420p", "-c:v", "libx264", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make silent clip: %v\n%s", err, out)
	}
	dir := t.TempDir()
	p := New()
	if _, err := p.ExtractAudio(context.Background(), path, dir); err == nil {
		t.Fatal("ExtractAudio on a video without audio succeeded")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed extraction left %d temp files", len(entries))
	}
}

func TestExtractAudioNoFFmpeg(t *testing.T) {
	p := &Prober{}
	_, err := p.ExtractAudio(context.Background(), "/x.mp4", t.TempDir())
	if !errors.Is(err, ErrToolUnavailable) {
		t.Fatalf("err = %v, want ErrToolUnavailable", err)
	}
}

func TestExtractAudioRespectsContext(t *testing.T) {
	requireTool(t, "ffmpeg")
	path := makeFixtureMP4(t, t.TempDir())
	p := New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.ExtractAudio(ctx, path, t.TempDir()); err == nil {
		t.Fatal("cancelled extraction succeeded")
	}
}
