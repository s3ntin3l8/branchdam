package quality

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// fixture is a deterministic detailed scene: a checkerboard of 8 px cells
// with a diagonal gradient, mid-grey on average.
func fixture(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := 60 + (x+y)*40/(w+h)
			if (x/8+y/8)%2 == 0 {
				v += 120
			}
			img.Set(x, y, color.RGBA{uint8(v), uint8(v), uint8(v), 255})
		}
	}
	return img
}

// blur is a box blur of radius r.
func blur(src *image.RGBA, r int) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var s, n int
			for dy := -r; dy <= r; dy++ {
				for dx := -r; dx <= r; dx++ {
					p := image.Pt(x+dx, y+dy)
					if p.In(b) {
						s += int(src.RGBAAt(p.X, p.Y).R)
						n++
					}
				}
			}
			v := uint8(s / n)
			out.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return out
}

// brighten adds d to every channel, saturating at 255 (an overexposed copy).
func brighten(src *image.RGBA, d int) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	for i := range src.Pix {
		if i%4 == 3 {
			out.Pix[i] = 255
			continue
		}
		out.Pix[i] = uint8(min(255, int(src.Pix[i])+d))
	}
	return out
}

func TestBlurredScoresLowerSharpness(t *testing.T) {
	orig := fixture(640, 480)
	sharp, soft := Measure(orig), Measure(blur(orig, 4))
	if !(soft.Sharpness < sharp.Sharpness/4) {
		t.Fatalf("blurred sharpness %.1f not well below original %.1f", soft.Sharpness, sharp.Sharpness)
	}
	if Score(Node{Sharpness: soft.Sharpness, ExposureMean: soft.ExposureMean, ClippedPct: soft.ClippedPct()}, 0, false) >=
		Score(Node{Sharpness: sharp.Sharpness, ExposureMean: sharp.ExposureMean, ClippedPct: sharp.ClippedPct()}, 0, false) {
		t.Fatal("blurred copy scored at least as high as the original")
	}
}

func TestOverexposedHasHighClippedShare(t *testing.T) {
	orig := fixture(640, 480)
	normal, over := Measure(orig), Measure(brighten(orig, 120))
	if normal.HighlightPct > 1 || normal.ClippedPct() > 1 {
		t.Fatalf("original clipped %.1f%%", normal.ClippedPct())
	}
	if over.HighlightPct < 40 || over.ClippedPct() < 40 {
		t.Fatalf("overexposed clipped %.1f%% (highlights %.1f%%), want a high share", over.ClippedPct(), over.HighlightPct)
	}
	if over.ExposureMean <= normal.ExposureMean {
		t.Fatalf("overexposed mean %.3f not above %.3f", over.ExposureMean, normal.ExposureMean)
	}
	// Crushed shadows count too.
	black := image.NewGray(image.Rect(0, 0, 32, 32))
	if m := Measure(black); m.ShadowPct != 100 || m.ClippedPct() != 100 || m.ExposureMean != 0 {
		t.Fatalf("black frame %+v", m)
	}
}

func TestMeasureFormatsAgree(t *testing.T) {
	// The fast paths (RGBA, NRGBA, Gray, YCbCr) and the generic At path
	// measure the same picture alike, including a sub-image off the origin.
	rgba := fixture(300, 200)
	gray := image.NewGray(rgba.Bounds())
	nrgba := image.NewNRGBA(rgba.Bounds())
	ycc := image.NewYCbCr(rgba.Bounds(), image.YCbCrSubsampleRatio444)
	for y := range 200 {
		for x := range 300 {
			c := rgba.RGBAAt(x, y)
			gray.SetGray(x, y, color.Gray{c.R})
			nrgba.SetNRGBA(x, y, color.NRGBA{c.R, c.G, c.B, 255})
			ycc.Y[ycc.YOffset(x, y)] = c.R
		}
	}
	want := Measure(rgba)
	for name, img := range map[string]image.Image{
		"gray": gray, "nrgba": nrgba, "ycbcr": ycc, "paletted-like": generic{rgba},
	} {
		got := Measure(img)
		if math.Abs(got.Sharpness-want.Sharpness) > want.Sharpness*0.01 || math.Abs(got.ExposureMean-want.ExposureMean) > 0.01 {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	sub := rgba.SubImage(image.Rect(100, 50, 200, 150))
	full := Measure(sub)
	crop := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := range 100 {
		for x := range 100 {
			crop.Set(x, y, rgba.At(100+x, 50+y))
		}
	}
	if c := Measure(crop); c != full {
		t.Fatalf("sub-image %+v, crop %+v", full, c)
	}
}

// generic hides the concrete type so Measure takes the At path.
type generic struct{ image.Image }

func TestMeasureDownscalesLargeFrames(t *testing.T) {
	// Frames are reduced so the longest edge is MaxEdgePx; small ones stay.
	if _, w, h := luminance(fixture(2048, 1536), MaxEdgePx); w != 512 || h != 384 {
		t.Fatalf("downscaled to %dx%d", w, h)
	}
	if _, w, h := luminance(fixture(300, 200), MaxEdgePx); w != 300 || h != 200 {
		t.Fatalf("small frame resized to %dx%d", w, h)
	}
	if Measure(image.NewRGBA(image.Rect(0, 0, 0, 0))) != (Metrics{}) {
		t.Fatal("empty image measured non-zero")
	}
}

func TestAggregate(t *testing.T) {
	if _, ok := Aggregate(nil); ok {
		t.Fatal("aggregate of nothing ok")
	}
	n, ok := Aggregate([]Metrics{
		{Sharpness: 10, ExposureMean: 0.2, HighlightPct: 1},
		{Sharpness: 90, ExposureMean: 0.5, ShadowPct: 4},
		{Sharpness: 30, ExposureMean: 0.9, HighlightPct: 50},
	})
	if !ok || n.Sharpness != 90 || n.ExposureMean != 0.5 || n.ClippedPct != 4 {
		t.Fatalf("aggregate %+v", n)
	}
	n, _ = Aggregate([]Metrics{{ExposureMean: 0.2}, {ExposureMean: 0.4}})
	if math.Abs(n.ExposureMean-0.3) > 1e-9 {
		t.Fatalf("even median %v", n.ExposureMean)
	}
}

func TestFaceScoreAndScore(t *testing.T) {
	if FaceScore(nil) != 0 {
		t.Fatal("no faces scored")
	}
	f := FaceScore([]Box{{Score: 0.9, X1: 0, Y1: 0, X2: 0.1, Y2: 0.1}, {Score: 0.5, X1: 0.2, Y1: 0.2, X2: 0.6, Y2: 0.6}})
	if math.Abs(f-0.08) > 1e-9 {
		t.Fatalf("face score %v, want 0.5*0.16", f)
	}
	perfect := Node{Sharpness: 1e6, ExposureMean: 0.5, ClippedPct: 0}
	if s := Score(perfect, 0, false); math.Abs(s-100) > 1e-9 {
		t.Fatalf("perfect without face %v", s)
	}
	if s := Score(perfect, 1, true); math.Abs(s-100) > 1e-9 {
		t.Fatalf("perfect with face %v", s)
	}
	if s := Score(Node{ExposureMean: 1, ClippedPct: 100}, 0, false); s != 0 {
		t.Fatalf("white blank frame %v", s)
	}
	// A small face lowers a faceless-perfect frame; it is never above 100.
	if s := Score(perfect, 0.01, true); s >= 100 || s < 80 {
		t.Fatalf("small face %v", s)
	}
}
