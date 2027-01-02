package probe

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// minimalWebP is a valid 4x4 lossless VP8L WebP image (36 bytes).
var minimalWebP = []byte{
	0x52, 0x49, 0x46, 0x46, 0x1c, 0x00, 0x00, 0x00,
	0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x4c,
	0x0f, 0x00, 0x00, 0x00, 0x2f, 0x03, 0xc0, 0x00,
	0x00, 0x07, 0x10, 0xf5, 0x8f, 0xfe, 0x07, 0x22,
	0xa2, 0xff, 0x01, 0x00,
}

func makeTIFFWithOrientation(order binary.ByteOrder, orientation uint16) []byte {
	var buf bytes.Buffer
	if order == binary.LittleEndian {
		buf.WriteString("II")
	} else {
		buf.WriteString("MM")
	}
	var b2 [2]byte
	var b4 [4]byte
	order.PutUint16(b2[:], 0x002a)
	buf.Write(b2[:])
	order.PutUint32(b4[:], 8) // IFD0 immediately after 8-byte header
	buf.Write(b4[:])

	// 1 IFD entry
	order.PutUint16(b2[:], 1)
	buf.Write(b2[:])
	order.PutUint16(b2[:], 0x0112) // Orientation tag
	buf.Write(b2[:])
	order.PutUint16(b2[:], 3) // SHORT
	buf.Write(b2[:])
	order.PutUint32(b4[:], 1) // count
	buf.Write(b4[:])
	order.PutUint16(b2[:], orientation)
	buf.Write(b2[:])
	buf.Write([]byte{0, 0}) // padding to 4-byte value field
	return buf.Bytes()
}

func makeJPEGWithOrientation(t *testing.T, img image.Image, orientation uint16) []byte {
	t.Helper()
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	raw := jpegBuf.Bytes()
	if len(raw) < 2 || raw[0] != 0xff || raw[1] != 0xd8 {
		t.Fatalf("unexpected jpeg header")
	}

	tiffPayload := makeTIFFWithOrientation(binary.LittleEndian, orientation)
	segLen := 2 + 6 + len(tiffPayload)
	var out bytes.Buffer
	out.Write(raw[:2]) // SOI
	out.Write([]byte{0xff, 0xe1})
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(segLen))
	out.Write(lenBuf[:])
	out.WriteString("Exif\x00\x00")
	out.Write(tiffPayload)
	out.Write(raw[2:])
	return out.Bytes()
}

func TestApplyOrientationAllValues(t *testing.T) {
	t.Parallel()

	// 2x3 image with 6 distinct colors:
	//   A B   (y=0)
	//   C D   (y=1)
	//   E F   (y=2)
	cA := color.NRGBA{R: 10, G: 0, B: 0, A: 255}
	cB := color.NRGBA{R: 20, G: 0, B: 0, A: 255}
	cC := color.NRGBA{R: 30, G: 0, B: 0, A: 255}
	cD := color.NRGBA{R: 40, G: 0, B: 0, A: 255}
	cE := color.NRGBA{R: 50, G: 0, B: 0, A: 255}
	cF := color.NRGBA{R: 60, G: 0, B: 0, A: 255}

	src := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	src.SetNRGBA(0, 0, cA)
	src.SetNRGBA(1, 0, cB)
	src.SetNRGBA(0, 1, cC)
	src.SetNRGBA(1, 1, cD)
	src.SetNRGBA(0, 2, cE)
	src.SetNRGBA(1, 2, cF)

	cases := []struct {
		orientation int
		wantW       int
		wantH       int
		wantGrid    [][]color.NRGBA
	}{
		{
			orientation: 1,
			wantW:       2,
			wantH:       3,
			wantGrid:    [][]color.NRGBA{{cA, cB}, {cC, cD}, {cE, cF}},
		},
		{
			orientation: 2, // flip horizontal
			wantW:       2,
			wantH:       3,
			wantGrid:    [][]color.NRGBA{{cB, cA}, {cD, cC}, {cF, cE}},
		},
		{
			orientation: 3, // rotate 180
			wantW:       2,
			wantH:       3,
			wantGrid:    [][]color.NRGBA{{cF, cE}, {cD, cC}, {cB, cA}},
		},
		{
			orientation: 4, // flip vertical
			wantW:       2,
			wantH:       3,
			wantGrid:    [][]color.NRGBA{{cE, cF}, {cC, cD}, {cA, cB}},
		},
		{
			orientation: 5, // transpose
			wantW:       3,
			wantH:       2,
			wantGrid:    [][]color.NRGBA{{cA, cC, cE}, {cB, cD, cF}},
		},
		{
			orientation: 6, // rotate 90 CW
			wantW:       3,
			wantH:       2,
			wantGrid:    [][]color.NRGBA{{cE, cC, cA}, {cF, cD, cB}},
		},
		{
			orientation: 7, // transverse
			wantW:       3,
			wantH:       2,
			wantGrid:    [][]color.NRGBA{{cF, cD, cB}, {cE, cC, cA}},
		},
		{
			orientation: 8, // rotate 270 CW
			wantW:       3,
			wantH:       2,
			wantGrid:    [][]color.NRGBA{{cB, cD, cF}, {cA, cC, cE}},
		},
	}

	for _, tc := range cases {
		got := ApplyOrientation(src, tc.orientation)
		b := got.Bounds()
		if b.Dx() != tc.wantW || b.Dy() != tc.wantH {
			t.Fatalf("orientation %d: bounds = %dx%d, want %dx%d", tc.orientation, b.Dx(), b.Dy(), tc.wantW, tc.wantH)
		}
		for y := 0; y < tc.wantH; y++ {
			for x := 0; x < tc.wantW; x++ {
				want := tc.wantGrid[y][x]
				gotC := color.NRGBAModel.Convert(got.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				if gotC != want {
					t.Errorf("orientation %d pixel (%d,%d) = %v, want %v", tc.orientation, x, y, gotC, want)
				}
			}
		}
	}

	if ApplyOrientation(nil, 6) != nil {
		t.Error("ApplyOrientation(nil, 6) != nil")
	}
	if ApplyOrientation(src, 0) != src {
		t.Error("ApplyOrientation(src, 0) did not return src unchanged")
	}
	if ApplyOrientation(src, 9) != src {
		t.Error("ApplyOrientation(src, 9) did not return src unchanged")
	}
}

func TestDecodeWebPTIFFBMP(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 40), B: 128, A: 255})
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
		name  string
		data  []byte
		wantW int
		wantH int
	}{
		{name: "sample.webp", data: minimalWebP, wantW: 4, wantH: 4},
		{name: "sample.tiff", data: tiffBuf.Bytes(), wantW: 8, wantH: 6},
		{name: "sample.bmp", data: bmpBuf.Bytes(), wantW: 8, wantH: 6},
	}

	p := New().WithGuard(guardForRoot(t, dir))
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 5*time.Second))
	defer cancel()

	for _, fx := range fixtures {
		path := filepath.Join(dir, fx.name)
		if err := os.WriteFile(path, fx.data, 0o644); err != nil {
			t.Fatalf("write %s: %v", fx.name, err)
		}

		img, _, _, err := DecodeBounded(context.Background(), bytes.NewReader(fx.data), decodebudget.Use{})
		if err != nil {
			t.Fatalf("DecodeBounded(%s): %v", fx.name, err)
		}
		if img.Bounds().Dx() != fx.wantW || img.Bounds().Dy() != fx.wantH {
			t.Errorf("%s dims = %dx%d, want %dx%d", fx.name, img.Bounds().Dx(), img.Bounds().Dy(), fx.wantW, fx.wantH)
		}

		ph, err := p.ExtractPHash(ctx, path)
		if err != nil {
			t.Fatalf("ExtractPHash(%s): %v", fx.name, err)
		}
		if ph == nil {
			t.Errorf("ExtractPHash(%s) returned nil", fx.name)
		}
	}
}

func TestReadExifOrientation(t *testing.T) {
	t.Parallel()

	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	jpegOrient6 := makeJPEGWithOrientation(t, img, 6)
	if got := ReadExifOrientation(bytes.NewReader(jpegOrient6)); got != 6 {
		t.Errorf("JPEG orientation = %d, want 6", got)
	}

	var plainJPEG bytes.Buffer
	if err := jpeg.Encode(&plainJPEG, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	if got := ReadExifOrientation(bytes.NewReader(plainJPEG.Bytes())); got != 0 {
		t.Errorf("plain JPEG orientation = %d, want 0", got)
	}

	if got := ReadExifOrientation(bytes.NewReader(makeTIFFWithOrientation(binary.LittleEndian, 8))); got != 8 {
		t.Errorf("TIFF LE orientation = %d, want 8", got)
	}
	if got := ReadExifOrientation(bytes.NewReader(makeTIFFWithOrientation(binary.BigEndian, 3))); got != 3 {
		t.Errorf("TIFF BE orientation = %d, want 3", got)
	}

	// WebP with an EXIF chunk.
	tiffData := makeTIFFWithOrientation(binary.LittleEndian, 5)
	var webpBuf bytes.Buffer
	webpBuf.WriteString("RIFF")
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(4+8+len(tiffData)))
	webpBuf.Write(sz[:])
	webpBuf.WriteString("WEBPEXIF")
	binary.LittleEndian.PutUint32(sz[:], uint32(len(tiffData)))
	webpBuf.Write(sz[:])
	webpBuf.Write(tiffData)
	if got := ReadExifOrientation(bytes.NewReader(webpBuf.Bytes())); got != 5 {
		t.Errorf("WebP orientation = %d, want 5", got)
	}
}

func TestExifResultOrientation(t *testing.T) {
	t.Parallel()

	if got := exifResultFromRow(map[string]any{"EXIF:Orientation": float64(6)}).Orientation; got != 6 {
		t.Errorf("float64 orientation = %d, want 6", got)
	}
	if got := exifResultFromRow(map[string]any{"EXIF:Orientation": "8"}).Orientation; got != 8 {
		t.Errorf("string orientation = %d, want 8", got)
	}
	if got := exifResultFromRow(map[string]any{"EXIF:Orientation": float64(99)}).Orientation; got != 0 {
		t.Errorf("out-of-range orientation = %d, want 0", got)
	}
}

func TestExtractPHashOrientationMatchesRotated(t *testing.T) {
	t.Parallel()

	// Asymmetric 128x96 landscape image with multi-frequency structure so DCT
	// coefficients are well above JPEG quantization noise.
	raw := image.NewNRGBA(image.Rect(0, 0, 128, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 128; x++ {
			v := 128 + 60*math.Sin(float64(x)*0.11)*math.Cos(float64(y)*0.17) +
				40*math.Sin(float64(x+y)*0.23)
			if x < 50 && y < 40 {
				v += 30
			}
			if v < 0 {
				v = 0
			} else if v > 255 {
				v = 255
			}
			u := uint8(v)
			raw.SetNRGBA(x, y, color.NRGBA{R: u, G: uint8(float64(u) * 0.8), B: uint8(255 - u/2), A: 255})
		}
	}

	dir := t.TempDir()
	orient6Path := filepath.Join(dir, "orient6.jpg")
	if err := os.WriteFile(orient6Path, makeJPEGWithOrientation(t, raw, 6), 0o644); err != nil {
		t.Fatalf("write orient6.jpg: %v", err)
	}

	rotated := ApplyOrientation(raw, 6)
	var rotatedBuf bytes.Buffer
	if err := jpeg.Encode(&rotatedBuf, rotated, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode rotated: %v", err)
	}
	rotatedPath := filepath.Join(dir, "upright.jpg")
	if err := os.WriteFile(rotatedPath, rotatedBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write upright.jpg: %v", err)
	}

	p := New().WithGuard(guardForRoot(t, dir))
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 5*time.Second))
	defer cancel()

	hOrient6, err := p.ExtractPHash(ctx, orient6Path)
	if err != nil || hOrient6 == nil {
		t.Fatalf("ExtractPHash(orient6): ph=%v err=%v", hOrient6, err)
	}
	hRotated, err := p.ExtractPHash(ctx, rotatedPath)
	if err != nil || hRotated == nil {
		t.Fatalf("ExtractPHash(upright): ph=%v err=%v", hRotated, err)
	}

	dist := bits.OnesCount64(uint64(*hOrient6 ^ *hRotated))
	if dist > 2 {
		t.Errorf("Hamming distance between orientation-6 JPEG and physically rotated copy = %d, want <= 2", dist)
	}
}

func TestApplyOrientationTypedFastPaths(t *testing.T) {
	nrgba := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	rgba := image.NewRGBA(image.Rect(0, 0, 2, 3))
	ycbcr := image.NewYCbCr(image.Rect(0, 0, 2, 3), image.YCbCrSubsampleRatio444)
	for y := 0; y < 3; y++ {
		for x := 0; x < 2; x++ {
			c := color.NRGBA{R: uint8(40 + x*60), G: uint8(30 + y*50), B: 180, A: 255}
			nrgba.SetNRGBA(x, y, c)
			rgba.SetRGBA(x, y, color.RGBA{R: c.R, G: c.G, B: c.B, A: 255})
			yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
			ycbcr.Y[ycbcr.YOffset(x, y)] = yy
			ycbcr.Cb[ycbcr.COffset(x, y)] = cb
			ycbcr.Cr[ycbcr.COffset(x, y)] = cr
		}
	}

	for ori := 1; ori <= 8; ori++ {
		want := ApplyOrientation(nrgba, ori)
		for name, src := range map[string]image.Image{"RGBA": rgba, "YCbCr": ycbcr} {
			got := ApplyOrientation(src, ori)
			if !got.Bounds().Eq(want.Bounds()) {
				t.Fatalf("ori=%d %s bounds=%v want %v", ori, name, got.Bounds(), want.Bounds())
			}
			for y := 0; y < want.Bounds().Dy(); y++ {
				for x := 0; x < want.Bounds().Dx(); x++ {
					wr, wg, wb, wa := want.At(x, y).RGBA()
					gr, gg, gb, ga := got.At(x, y).RGBA()
					// YCbCr->RGB->YCbCr round-trip can differ by <=1 in 8-bit space.
					diff := func(a, b uint32) uint32 {
						if a > b {
							return (a - b) >> 8
						}
						return (b - a) >> 8
					}
					if diff(wr, gr) > 2 || diff(wg, gg) > 2 || diff(wb, gb) > 2 || wa != ga {
						t.Errorf("ori=%d %s (%d,%d) got=(%d,%d,%d,%d) want=(%d,%d,%d,%d)",
							ori, name, x, y, gr>>8, gg>>8, gb>>8, ga>>8, wr>>8, wg>>8, wb>>8, wa>>8)
					}
				}
			}
		}
	}
}

func TestExtractPHashSkipsNativeDecodeForDNG(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}

	// Build a distinct preview JPEG (40x20 gradient) and its oriented-6 pHash.
	previewSrc := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			previewSrc.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 6), G: uint8(y * 12), B: 40, A: 255})
		}
	}
	previewPath := filepath.Join(dir, "preview.jpg")
	var previewBuf bytes.Buffer
	if err := jpeg.Encode(&previewBuf, previewSrc, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	if err := os.WriteFile(previewPath, previewBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write preview: %v", err)
	}

	// Write an uncompressed TIFF-encoded .dng (24x16 solid gray) that x/image/tiff
	// would decode if not gated by !mediatype.IsRaw.
	rawTIFF := image.NewNRGBA(image.Rect(0, 0, 24, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 24; x++ {
			rawTIFF.SetNRGBA(x, y, color.NRGBA{R: 128, G: 128, B: 128, A: 255})
		}
	}
	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, rawTIFF, nil); err != nil {
		t.Fatalf("tiff.Encode: %v", err)
	}
	dngPath := filepath.Join(dir, "sample.dng")
	if err := os.WriteFile(dngPath, tiffBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write dng: %v", err)
	}

	fakeExiftool := filepath.Join(binDir, "exiftool")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  case \"$arg\" in\n" +
		"    -PreviewImage) cat '" + previewPath + "'; exit 0 ;;\n" +
		"    -EXIF:Orientation) echo 6; exit 0 ;;\n" +
		"  esac\n" +
		"done\n" +
		"exit 1\n"
	if err := os.WriteFile(fakeExiftool, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	p := (&Prober{exiftoolPath: fakeExiftool}).WithGuard(guardForRoot(t, dir))
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 5*time.Second))
	defer cancel()

	ori, err := p.ExifOrientation(ctx, dngPath)
	if err != nil || ori != 6 {
		t.Fatalf("ExifOrientation = (%d, %v), want (6, nil)", ori, err)
	}

	gotHash, err := p.ExtractPHashWithOrientation(ctx, dngPath, 0)
	if err != nil || gotHash == nil {
		t.Fatalf("ExtractPHashWithOrientation(dng): hash=%v err=%v", gotHash, err)
	}

	// Compare against the preview JPEG's oriented hash.
	orientedPreview := filepath.Join(dir, "oriented-preview.jpg")
	if err := os.WriteFile(orientedPreview, makeJPEGWithOrientation(t, previewSrc, 6), 0o644); err != nil {
		t.Fatalf("write oriented preview: %v", err)
	}
	wantHash, err := p.ExtractPHashWithOrientation(ctx, orientedPreview, 6)
	if err != nil || wantHash == nil {
		t.Fatalf("ExtractPHashWithOrientation(orientedPreview): hash=%v err=%v", wantHash, err)
	}
	if dist := bits.OnesCount64(uint64(*gotHash ^ *wantHash)); dist > 2 {
		t.Errorf("DNG pHash distance from oriented preview = %d, want <= 2 (DNG decoded TIFF instead of preview?)", dist)
	}
}

func TestApplyOrientationSkipsOversized(t *testing.T) {
	orig := MaxOrientationPixels
	MaxOrientationPixels = 10
	t.Cleanup(func() { MaxOrientationPixels = orig })

	src := image.NewNRGBA(image.Rect(0, 0, 4, 4)) // 16 px > 10
	got := ApplyOrientation(src, 6)
	if got != src {
		t.Fatalf("ApplyOrientation on oversized image returned a new image (%v), want src unchanged", got.Bounds())
	}
}

func TestOrientForPHash(t *testing.T) {
	large := image.NewNRGBA(image.Rect(0, 0, 600, 400))

	// Unrotated (0 or 1) returns the exact input unchanged even above maxPHashEdge.
	for _, ori := range []int{0, 1} {
		if got := orientForPHash(large, ori); got != large {
			t.Errorf("orientForPHash(600x400, %d) returned a different image, want unchanged", ori)
		}
	}

	// Oriented image within MaxOrientationPixels keeps full resolution (no prescale).
	got := orientForPHash(large, 6)
	if b := got.Bounds(); b.Dx() != 400 || b.Dy() != 600 {
		t.Errorf("orientForPHash(600x400, 6) within cap = %dx%d, want 400x600", b.Dx(), b.Dy())
	}

	// Oriented image above MaxOrientationPixels is prescaled to maxPHashEdge (512) then rotated.
	orig := MaxOrientationPixels
	MaxOrientationPixels = 200_000 // 600*400 = 240,000 > 200,000, while 512*341 = 174,592 <= 200,000
	t.Cleanup(func() { MaxOrientationPixels = orig })

	got = orientForPHash(large, 6)
	if b := got.Bounds(); b.Dy() != 512 || b.Dx() >= b.Dy() {
		t.Errorf("orientForPHash(600x400, 6) above cap = %dx%d, want rotated portrait with height 512", b.Dx(), b.Dy())
	}
}
