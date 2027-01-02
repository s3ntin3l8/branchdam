package probe

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func guardForRoot(t *testing.T, root string) *storage.Guard {
	t.Helper()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		t.Fatalf("filepath.Abs(%q): %v", root, err)
	}
	return storage.NewGuard([]storage.Location{{
		ID:       1,
		Name:     "media",
		RootPath: absRoot,
		Tier:     "TIER1_CACHE",
	}})
}

func TestExtractPHashRefusesSymlinkEscapeAndNilGuard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	target := filepath.Join(outside, "escape.png")
	if err := os.WriteFile(target, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(root, "link.png")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	guard := guardForRoot(t, root)
	p := (&Prober{}).WithGuard(guard)

	var unknown *storage.ErrUnknownLocation
	if _, err := p.ExtractPHashWithOrientation(t.Context(), link, 1); !errors.As(err, &unknown) {
		t.Fatalf("ExtractPHashWithOrientation(symlink escape) err = %v; want *storage.ErrUnknownLocation", err)
	}

	if _, err := (&Prober{}).ExtractPHashWithOrientation(t.Context(), target, 1); !errors.Is(err, ErrNoGuard) {
		t.Fatalf("ExtractPHashWithOrientation(nil guard) err = %v; want ErrNoGuard", err)
	}
}

func TestOwnedSidecarRefusesSymlinkEscapeAndNilGuard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()

	xmp := []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
  <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
    <rdf:Description xmlns:bd="https://branchdam.local/ns/1.0/"
      bd:Marker="branchdam-sidecar-v1"
      bd:NodeId="42"
      bd:NodeUuid="00000000-0000-7000-8000-000000000042"
      bd:OwnedFields="rating"/>
  </rdf:RDF>
</x:xmpmeta>`)

	target := filepath.Join(outside, "escape.xmp")
	if err := os.WriteFile(target, xmp, 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(root, "link.xmp")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	guard := guardForRoot(t, root)
	p := (&Prober{}).WithGuard(guard)

	if _, ok := p.ownedSidecar(link); ok {
		t.Fatal("ownedSidecar accepted symlink escaping storage root; want refused")
	}
	if _, ok := (&Prober{}).ownedSidecar(target); ok {
		t.Fatal("ownedSidecar accepted nil guard; want refused")
	}
}
