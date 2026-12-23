package thumbs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

func TestGenerateRefusesOverLimitPreview(t *testing.T) {
	for _, tc := range []struct{ tool, file string }{
		{"exiftool", "shot.arw"},
		{"ffmpeg", "clip.mp4"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			dir := t.TempDir()
			preview := filepath.Join(dir, "preview.jpg")
			if err := os.WriteFile(preview, probetest.OverLimitJPEG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nexec /bin/cat '" + preview + "'\n"
			if err := os.WriteFile(filepath.Join(dir, tc.tool), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte("source"), 0o600); err != nil {
				t.Fatal(err)
			}
			c := New(t.TempDir(), tempDirGuard(t), probe.New(), 500)
			probetest.RequireSmallAlloc(t, func() {
				_, err := c.Generate(t.Context(), path)
				if !errors.Is(err, ErrUnsupported) || !errors.Is(err, probe.ErrPreviewOverLimit) {
					t.Errorf("Generate = %v, want ErrUnsupported with ErrPreviewOverLimit", err)
				}
			})
		})
	}
}
