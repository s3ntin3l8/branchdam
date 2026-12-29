package probetest

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

var (
	quadRed   = color.RGBA{R: 255, A: 255}
	quadGreen = color.RGBA{G: 255, A: 255}
	quadBlue  = color.RGBA{B: 255, A: 255}
	quadWhite = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

// uprightQuadrants is what Quadrants looks like once turned by each EXIF
// orientation, in reading order (top left, top right, bottom left, bottom
// right). Written out by hand, so it does not repeat the rotation code.
var uprightQuadrants = [9][4]color.RGBA{
	1: {quadRed, quadGreen, quadBlue, quadWhite},
	2: {quadGreen, quadRed, quadWhite, quadBlue},
	3: {quadWhite, quadBlue, quadGreen, quadRed},
	4: {quadBlue, quadWhite, quadRed, quadGreen},
	5: {quadRed, quadBlue, quadGreen, quadWhite},
	6: {quadBlue, quadRed, quadWhite, quadGreen},
	7: {quadWhite, quadGreen, quadBlue, quadRed},
	8: {quadGreen, quadWhite, quadRed, quadBlue},
}

// Quadrants is a picture of four flat quadrants: red, green, blue and white
// in reading order.
func Quadrants(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			i := 0
			if x >= w/2 {
				i = 1
			}
			if y >= h/2 {
				i += 2
			}
			img.SetRGBA(x, y, uprightQuadrants[1][i])
		}
	}
	return img
}

// RequireUpright fails t unless data is a JPEG of a landscape Quadrants
// picture turned by orientation, with its longest edge longEdge and its
// short edge shortEdge.
func RequireUpright(t testing.TB, data []byte, orientation, longEdge, shortEdge int) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	w, h := longEdge, shortEdge
	if orientation >= 5 {
		w, h = shortEdge, longEdge
	}
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
		t.Fatalf("frame = %dx%d, want %dx%d", b.Dx(), b.Dy(), w, h)
	}
	for i, want := range uprightQuadrants[orientation] {
		// The centre of each quadrant.
		RequireColor(t, img, w/4+w/2*(i%2), h/4+h/2*(i/2), want)
	}
}
