package thumbs

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// TestHeifContainerOrientationReachesCallers drives both still paths through a
// stand-in exiftool that serves an upright-red-left preview and the given
// orientation tags: a HEIC without EXIF orientation is turned by its container
// rotation, and one with both is turned only once.
func TestHeifContainerOrientationReachesCallers(t *testing.T) {
	for _, tc := range []struct {
		name, tags string
		portrait   bool
		redCorner  bool // top-left pixel is red
		unturned   bool // same pHash as the preview itself
	}{
		{"irot only", `"QuickTime:Rotation":"Rotate 90 CW"`, true, true, false},
		{"imir only", `"QuickTime:Mirroring":"Horizontal"`, false, false, false},
		// Without the mirroring this would leave red on top.
		{"irot and imir", `"QuickTime:Rotation":"Rotate 90 CW","QuickTime:Mirroring":"Vertical"`, true, false, false},
		{"EXIF and irot", `"EXIF:Orientation":3,"QuickTime:Rotation":"Rotate 90 CW"`, false, false, false},
		{"neither", `"SourceFile":"x"`, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// Left half red, right half blue.
			src := image.NewRGBA(image.Rect(0, 0, 64, 32))
			for y := range 32 {
				for x := range 64 {
					c := color.RGBA{B: 255, A: 255}
					if x < 32 {
						c = color.RGBA{R: 255, A: 255}
					}
					src.Set(x, y, c)
				}
			}
			var preview bytes.Buffer
			if err := jpeg.Encode(&preview, src, nil); err != nil {
				t.Fatal(err)
			}
			previewPath := filepath.Join(dir, "preview.jpg")
			writeHeifFile(t, previewPath, preview.Bytes(), 0o644)
			script := "#!/bin/sh\n" +
				"for arg in \"$@\"; do\n" +
				"  case \"$arg\" in\n" +
				"    -PreviewImage) cat '" + previewPath + "'; exit 0 ;;\n" +
				"    -QuickTime:Rotation) echo '[{" + tc.tags + "}]'; exit 0 ;;\n" +
				"  esac\n" +
				"done\n"
			writeHeifFile(t, filepath.Join(dir, "exiftool"), []byte(script), 0o755)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			guard := tempDirGuard(t)
			prober := probe.New().WithGuard(guard)

			photo := filepath.Join(dir, "photo.HEIC")
			writeHeifFile(t, photo, []byte("not decodable by Go"), 0o644)
			c := New(t.TempDir(), guard, prober, 0)
			still, err := c.Frame(context.Background(), photo, 1600)
			if err != nil {
				t.Fatal(err)
			}
			img := still.Oriented(64)
			b := img.Bounds()
			// A quarter turn makes the frame portrait.
			r, _, _, _ := img.At(b.Min.X+2, b.Min.Y+2).RGBA()
			if portrait := b.Dy() > b.Dx(); portrait != tc.portrait {
				t.Errorf("size = %v, portrait want %v", b, tc.portrait)
			}
			if red := r > 0x8000; red != tc.redCorner {
				t.Errorf("top-left red = %v, want %v", red, tc.redCorner)
			}

			want, err := prober.ExtractPHash(context.Background(), previewPath)
			if err != nil || want == nil {
				t.Fatalf("ExtractPHash(preview): %v %v", want, err)
			}
			got, err := prober.ExtractPHash(context.Background(), photo)
			if err != nil || got == nil {
				t.Fatalf("ExtractPHash(photo): %v %v", got, err)
			}
			if same := *got == *want; same != tc.unturned {
				t.Errorf("pHash equals unturned preview = %v, want %v", same, tc.unturned)
			}
		})
	}
}

func writeHeifFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}
