// Package probetest holds image fixtures for tests of bounded decoding.
package probetest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"runtime"
	"testing"
)

// overLimitEdge squared is just above probe.MaxDecodePixels.
const overLimitEdge = 13000

// maxRefusalAlloc is far below what decoding an over-limit image allocates
// (at least one byte per pixel) and far above what refusing one needs.
const maxRefusalAlloc = 32 << 20

// OverLimitJPEG returns a small JPEG whose header declares more pixels than
// probe.MaxDecodePixels.
func OverLimitJPEG(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sof := bytes.Index(data, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("encoded JPEG has no baseline frame header")
	}
	binary.BigEndian.PutUint16(data[sof+5:], overLimitEdge)
	binary.BigEndian.PutUint16(data[sof+7:], overLimitEdge)
	return data
}

// RequireSmallAlloc fails t when fn allocates as if it had decoded an
// over-limit image. The counter is process-wide, so callers must not run in
// parallel with other tests.
func RequireSmallAlloc(t testing.TB, fn func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > maxRefusalAlloc {
		t.Errorf("allocated %d MiB, want at most %d MiB", got>>20, maxRefusalAlloc>>20)
	}
}

// HEICFixtureSize is the stitched edge length of the HEIC fixture
// internal/probe/testdata/heic_grid.heic: a 2x2 grid of 512px HEVC tiles.
const HEICFixtureSize = 1024

// The fixture's stored pixels are four flat quadrants (red, green, blue,
// white in reading order). It carries EXIF Orientation = 3 and the matching
// 180-degree irot property, as an iPhone shot upside down does, so upright it
// reads white, blue, green, red. It was made on macOS with:
//
//	ffmpeg -f lavfi -i color=red:s=512x512,format=rgb24 \
//	  -f lavfi -i color=lime:s=512x512,format=rgb24 \
//	  -f lavfi -i color=blue:s=512x512,format=rgb24 \
//	  -f lavfi -i color=white:s=512x512,format=rgb24 \
//	  -filter_complex '[0][1]hstack[t];[2][3]hstack[b];[t][b]vstack' \
//	  -frames:v 1 q.png
//	sips -s format jpeg -s formatOptions 100 q.png --out s.jpg
//	exiftool -overwrite_original -n -Orientation=3 s.jpg
//	sips -s format heic -s formatOptions low s.jpg --out heic_grid.heic
//
// heic_grid_irot.heic is the same picture stating its turn only in the
// container, 90 degrees clockwise with no EXIF orientation, so upright it reads
// blue, red, white, green. It was made with ExifTool 13.68 (raw irot 3):
//
//	exiftool -o heic_grid_irot.heic -n -EXIF:Orientation= \
//	  -QuickTime:Rotation=3 heic_grid.heic

// RequireHEIC skips t unless exiftool is installed and ffmpeg can stitch a
// HEIC tile grid (7.1 or newer). With BRANCHDAM_REQUIRE_PROBE_TOOLS set (the
// CI test job) it fails instead. fixture is the path of heic_grid.heic.
func RequireHEIC(t testing.TB, fixture string) {
	t.Helper()
	fail := t.Skipf
	if os.Getenv("BRANCHDAM_REQUIRE_PROBE_TOOLS") != "" {
		fail = t.Fatalf
	}
	if _, err := exec.LookPath("exiftool"); err != nil {
		fail("exiftool not installed")
	}
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-i", fixture,
		"-frames:v", "1", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1").Output()
	if err != nil {
		fail("ffmpeg cannot decode HEIC: %v", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != HEICFixtureSize {
		fail("ffmpeg does not stitch HEIC tile grids (got width %d, err %v)", cfg.Width, err)
	}
}

// RequireColor fails t unless the pixel at x, y is close to want, allowing
// for HEVC and JPEG loss.
func RequireColor(t testing.TB, img image.Image, x, y int, want color.RGBA) {
	t.Helper()
	b := img.Bounds()
	r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
	near := func(got uint32, want uint8) bool {
		d := int(got>>8) - int(want)
		return d > -40 && d < 40
	}
	if !near(r, want.R) || !near(g, want.G) || !near(bl, want.B) {
		t.Errorf("pixel (%d,%d) = %d,%d,%d; want %d,%d,%d", x, y, r>>8, g>>8, bl>>8, want.R, want.G, want.B)
	}
}
