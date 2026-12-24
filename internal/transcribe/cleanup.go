package transcribe

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// staleScratchAge is how old a scratch WAV must be before the startup
// cleanup removes it.
const staleScratchAge = time.Minute

// removeStaleScratch deletes the scratch WAVs an earlier process left behind:
// the scan removes its own only if it lives long enough to return. The
// directory is app state on /data, outside storage.Guard.
func (w *Worker) removeStaleScratch() {
	a, ok := w.audio.(probeAudio)
	if !ok {
		return
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.log.Warn("transcribe: read audio temp dir", "dir", a.dir, "err", err)
		}
		return
	}
	// Real time: it is compared with file mtimes, which no frozen clock sets.
	cutoff := clock.Real().Add(-staleScratchAge)
	removed := 0
	for _, e := range entries {
		// The pattern is the one probe.Prober.ExtractAudio creates.
		if ok, _ := filepath.Match("transcribe-*.wav", e.Name()); !ok || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		path := filepath.Join(a.dir, e.Name())
		if err := os.Remove(path); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				w.log.Warn("transcribe: remove leftover audio temp file", "path", path, "err", err)
			}
			continue
		}
		removed++
	}
	if removed > 0 {
		w.log.Info("transcribe: removed leftover audio temp files", "count", removed)
	}
}
