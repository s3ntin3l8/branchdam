package probe

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

// taggedTool writes a fake exiftool that answers each preview tag with its own
// bytes, and prints nothing for a tag that is not given.
func taggedTool(t *testing.T, previews map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for tag, data := range previews {
		out := filepath.Join(dir, tag)
		if err := os.WriteFile(out, data, 0o600); err != nil {
			t.Fatal(err)
		}
		script += "*-" + tag + "*) exec cat '" + out + "' ;;\n"
	}
	tool := filepath.Join(dir, "tool")
	if err := os.WriteFile(tool, []byte(script+"esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestExtractLargestPreviewJPEG(t *testing.T) {
	var large bytes.Buffer
	if err := jpeg.Encode(&large, image.NewGray(image.Rect(0, 0, 64, 48)), nil); err != nil {
		t.Fatal(err)
	}

	p := &Prober{exiftoolPath: taggedTool(t, map[string][]byte{
		"PreviewImage": smallJPEG(t), "JpgFromRaw": large.Bytes(),
	})}
	got, err := p.ExtractLargestPreviewJPEG(t.Context(), rawFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !bytes.Equal(got.Data, large.Bytes()) || got.Width != 64 || got.Height != 48 {
		t.Fatalf("preview = %+v, want the 64x48 JpgFromRaw", got)
	}

	p = &Prober{exiftoolPath: taggedTool(t, map[string][]byte{"JpgFromRaw": probetest.OverLimitJPEG(t)})}
	if got, err := p.ExtractLargestPreviewJPEG(t.Context(), rawFile(t)); got != nil || !errors.Is(err, ErrPreviewOverLimit) {
		t.Fatalf("preview = %+v, %v; want ErrPreviewOverLimit", got, err)
	}
}
