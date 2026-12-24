package transcribe

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartRemovesStaleScratchFiles(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-10 * time.Minute)
	write := func(name string, mtime time.Time) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("transcribe-x.wav", old)
	kept := []string{
		write("transcribe-fresh.wav", time.Now()),
		write("other.wav", old),
		write("transcribe-x.wav.bak", old),
	}

	w := NewWorker(nil, nil, nil, func() Config { return Config{} }, 1, nil,
		WithAudioExtractor(probeAudio{dir: dir}))
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	cancel()
	w.Wait()

	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale scratch file still there: %v", err)
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
}
