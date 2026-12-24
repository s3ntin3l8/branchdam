package probe

import (
	"image"
	"image/color"
	"testing"
)

// orientedPixels renders img as a string of its grey levels, row by row, so
// two transforms can be compared whatever their image types.
func orientedPixels(img image.Image) string {
	b := img.Bounds()
	var out []byte
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, _, _, _ := img.At(x, y).RGBA()
			out = append(out, byte(r>>8))
		}
		out = append(out, '\n')
	}
	return string(out)
}

// TestContainerOrientationMatchesRotateThenMirror checks every rotation and
// mirroring pair against the two transforms applied one after the other.
func TestContainerOrientationMatchesRotateThenMirror(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		v := uint8(40 * (i + 1))
		src.SetNRGBA(i%3, i/3, color.NRGBA{R: v, G: v, B: v, A: 255})
	}
	// Each entry lists both spellings of one rotation: the name ExifTool
	// 12.86+ prints and the anticlockwise angle older releases print.
	rotations := []struct {
		names []string
		exif  int
	}{
		{[]string{"", "Horizontal (normal)", "0"}, 1},
		{[]string{"Rotate 90 CW", "270"}, 6},
		{[]string{"Rotate 180", "180"}, 3},
		{[]string{"Rotate 270 CW", "90"}, 8},
	}
	mirrors := map[string]int{"": 1, "Horizontal": 2, "Vertical": 4}
	for _, rot := range rotations {
		for _, name := range rot.names {
			for mirror, flip := range mirrors {
				got := containerOrientation(name, mirror)
				if name == "" && mirror == "" {
					if got != 0 {
						t.Errorf("containerOrientation(none) = %d, want 0", got)
					}
					continue
				}
				want := orientedPixels(ApplyOrientation(ApplyOrientation(src, rot.exif), flip))
				if have := orientedPixels(ApplyOrientation(src, got)); got == 0 || have != want {
					t.Errorf("containerOrientation(%q, %q) = %d:\n%q\nwant\n%q", name, mirror, got, have, want)
				}
			}
		}
	}
}
