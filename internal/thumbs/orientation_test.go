package thumbs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// minimalWebP is a valid 4x4 lossless VP8L WebP image (36 bytes).
var minimalWebP = []byte{
	0x52, 0x49, 0x46, 0x46, 0x1c, 0x00, 0x00, 0x00,
	0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x4c,
	0x0f, 0x00, 0x00, 0x00, 0x2f, 0x03, 0xc0, 0x00,
	0x00, 0x07, 0x10, 0xf5, 0x8f, 0xfe, 0x07, 0x22,
	0xa2, 0xff, 0x01, 0x00,
}

func writeOrientation6JPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	raw := jpegBuf.Bytes()

	// Build minimal APP1 Exif segment with Orientation = 6.
	var tiffBuf bytes.Buffer
	tiffBuf.WriteString("II")
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0x002a))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(3))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(6))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0))

	var out bytes.Buffer
	out.Write(raw[:2])
	out.Write([]byte{0xff, 0xe1})
	_ = binary.Write(&out, binary.BigEndian, uint16(2+6+tiffBuf.Len()))
	out.WriteString("Exif\x00\x00")
	out.Write(tiffBuf.Bytes())
	out.Write(raw[2:])

	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestWorkerProcessPendingAppliesExifOrientation(t *testing.T) {
	database := openWorkerTestDB(t)
	locDir := t.TempDir()
	locationID := seedTestLocation(t, database, locDir)

	imgPath := filepath.Join(locDir, "portrait-orient6.jpg")
	writeOrientation6JPEG(t, imgPath, 200, 100)
	node := seedTestNode(t, database, locationID, "66", imgPath)

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewWorker(database, cache, nil)

	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	if stats.Generated != 1 {
		t.Fatalf("stats.Generated = %d, want 1", stats.Generated)
	}

	thumbBytes, err := os.ReadFile(cache.Path(node.NodeUuid))
	if err != nil {
		t.Fatalf("read thumbnail: %v", err)
	}
	thumbImg, _, err := image.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	b := thumbImg.Bounds()
	if b.Dy() <= b.Dx() {
		t.Errorf("thumbnail dimensions = %dx%d, want taller than wide (Dy > Dx) for orientation 6", b.Dx(), b.Dy())
	}
}

func TestCacheFrameAppliesExifOrientation(t *testing.T) {
	dir := t.TempDir()
	guard := tempDirGuard(t)
	imgPath := filepath.Join(dir, "portrait-orient6.jpg")
	writeOrientation6JPEG(t, imgPath, 200, 100)

	cache := New(t.TempDir(), guard, probe.New(), 0)
	frame, err := cache.Frame(context.Background(), imgPath, 1600)
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	if frame.Orientation != 6 {
		t.Errorf("orientation = %d, want 6", frame.Orientation)
	}
	// The stored pixels stay as they are until the consumer asks for them.
	if b := frame.Image.Bounds(); b.Dx() != 200 || b.Dy() != 100 {
		t.Errorf("decoded = %dx%d, want 200x100", b.Dx(), b.Dy())
	}
	if b := frame.Oriented(1600).Bounds(); b.Dx() != 100 || b.Dy() != 200 {
		t.Errorf("oriented = %dx%d, want 100x200", b.Dx(), b.Dy())
	}
}

func TestCacheGenerateWebPTIFFBMP(t *testing.T) {
	dir := t.TempDir()
	guard := tempDirGuard(t)
	cache := New(t.TempDir(), guard, probe.New(), 0)

	src := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x * 15), G: uint8(y * 20), B: 90, A: 255})
		}
	}

	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, src, nil); err != nil {
		t.Fatalf("tiff.Encode: %v", err)
	}
	var bmpBuf bytes.Buffer
	if err := bmp.Encode(&bmpBuf, src); err != nil {
		t.Fatalf("bmp.Encode: %v", err)
	}

	fixtures := []struct {
		name string
		data []byte
	}{
		{name: "sample.webp", data: minimalWebP},
		{name: "sample.tiff", data: tiffBuf.Bytes()},
		{name: "sample.bmp", data: bmpBuf.Bytes()},
	}

	for _, fx := range fixtures {
		path := filepath.Join(dir, fx.name)
		if err := os.WriteFile(path, fx.data, 0o644); err != nil {
			t.Fatalf("write %s: %v", fx.name, err)
		}
		thumbData, err := cache.Generate(context.Background(), path)
		if err != nil {
			t.Fatalf("Generate(%s): %v", fx.name, err)
		}
		if _, _, err := image.Decode(bytes.NewReader(thumbData)); err != nil {
			t.Fatalf("decode generated thumb for %s: %v", fx.name, err)
		}
	}
}

func TestGenerateSkipsNativeDecodeForDNG(t *testing.T) {
	dir := t.TempDir()

	// Uncompressed TIFF-encoded .dng (16x16) that x/image/tiff would decode if
	// decodeStill did not gate native decoding on !mediatype.IsRaw.
	dngPath := filepath.Join(dir, "sample.dng")
	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatalf("tiff.Encode: %v", err)
	}
	if err := os.WriteFile(dngPath, tiffBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write dng: %v", err)
	}

	// Empty PATH so exiftool is unavailable: if native TIFF decode were attempted
	// it would succeed, whereas the RAW gate must fall through to ErrUnsupported.
	t.Setenv("PATH", t.TempDir())

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	_, err := cache.Generate(context.Background(), dngPath)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Generate(dng) = %v, want ErrUnsupported (must not natively decode RAW as TIFF)", err)
	}
}

func TestCacheFrameOversizedExifOrientation(t *testing.T) {
	orig := probe.MaxOrientationPixels
	probe.MaxOrientationPixels = 10_000
	t.Cleanup(func() { probe.MaxOrientationPixels = orig })

	dir := t.TempDir()
	guard := tempDirGuard(t)
	imgPath := filepath.Join(dir, "oversized-orient6.jpg")
	writeOrientation6JPEG(t, imgPath, 200, 100) // 20,000 px > 10,000

	cache := New(t.TempDir(), guard, probe.New(), 0)
	frame, err := cache.Frame(context.Background(), imgPath, 1600)
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	// A consumer edge above the rotation cap still gets an upright frame.
	if b := frame.Oriented(1000).Bounds(); b.Dx() != 100 || b.Dy() != 200 {
		t.Errorf("oriented = %dx%d, want 100x200", b.Dx(), b.Dy())
	}
}

func TestCacheGenerateScalesBeforeRotating(t *testing.T) {
	orig := probe.MaxOrientationPixels
	probe.MaxOrientationPixels = 10_000
	t.Cleanup(func() { probe.MaxOrientationPixels = orig })

	dir := t.TempDir()
	guard := tempDirGuard(t)
	imgPath := filepath.Join(dir, "oversized-thumb-orient6.jpg")
	writeOrientation6JPEG(t, imgPath, 200, 100) // 20,000 px > 10,000

	cache := New(t.TempDir(), guard, probe.New(), 80)
	thumbBytes, err := cache.Generate(context.Background(), imgPath)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	thumbImg, _, err := image.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	b := thumbImg.Bounds()
	if b.Dy() <= b.Dx() || b.Dy() > 80 {
		t.Errorf("thumbnail dimensions = %dx%d, want portrait with Dy <= 80", b.Dx(), b.Dy())
	}
}
