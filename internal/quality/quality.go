// Package quality computes culling signals for a decoded frame: sharpness
// (variance of the Laplacian) and exposure (mean luminance and the share
// of clipped highlights and crushed shadows), and combines them, plus an
// optional face signal, into one 0-100 score. Pure functions on an
// image.Image: no I/O, no clock, no randomness (docs/smart-search.md
// "Quality scores").
package quality

import (
	"image"
	"math"
	"sort"
)

// Version stamps the metrics and the Score formula. Bump it whenever
// either changes: the smart-search worker recomputes every node whose
// stored quality:version differs, without re-embedding its frames.
const Version = "1"

// MaxEdgePx is the longest edge frames are reduced to before measuring,
// so sharpness is comparable across resolutions.
const MaxEdgePx = 512

// Luminance thresholds (0-255) for a clipped highlight and a crushed
// shadow pixel.
const (
	HighlightLevel = 250
	ShadowLevel    = 5
)

// Metrics is one frame's measurements.
type Metrics struct {
	// Sharpness is the variance of the 4-neighbour Laplacian of the
	// 0-255 luminance at MaxEdgePx. Unbounded; higher is sharper.
	Sharpness float64
	// ExposureMean is the mean luminance, 0 (black) to 1 (white).
	ExposureMean float64
	// HighlightPct and ShadowPct are the percentages (0-100) of pixels at
	// or above HighlightLevel and at or below ShadowLevel.
	HighlightPct float64
	ShadowPct    float64
}

// ClippedPct is the percentage of pixels lost at either end.
func (m Metrics) ClippedPct() float64 { return m.HighlightPct + m.ShadowPct }

// Measure computes img's Metrics. A degenerate (empty) image measures as
// all zero.
func Measure(img image.Image) Metrics {
	lum, w, h := luminance(img, MaxEdgePx)
	if w == 0 || h == 0 {
		return Metrics{}
	}
	var sum float64
	var hi, lo int
	for _, v := range lum {
		sum += v
		if v >= HighlightLevel {
			hi++
		}
		if v <= ShadowLevel {
			lo++
		}
	}
	n := float64(len(lum))
	m := Metrics{
		ExposureMean: sum / n / 255,
		HighlightPct: 100 * float64(hi) / n,
		ShadowPct:    100 * float64(lo) / n,
	}
	if w >= 3 && h >= 3 {
		var s, s2 float64
		var c int
		for y := 1; y < h-1; y++ {
			for x := 1; x < w-1; x++ {
				i := y*w + x
				l := lum[i-1] + lum[i+1] + lum[i-w] + lum[i+w] - 4*lum[i]
				s += l
				s2 += l * l
				c++
			}
		}
		mean := s / float64(c)
		m.Sharpness = s2/float64(c) - mean*mean
	}
	return m
}

// Node is a node's aggregate over its sampled frames: the best sharpness
// (one sharp frame makes a usable take) and the median exposure stats.
type Node struct {
	Sharpness    float64
	ExposureMean float64
	ClippedPct   float64
}

// Aggregate reduces per-frame metrics to a Node. ok is false for none.
func Aggregate(frames []Metrics) (n Node, ok bool) {
	if len(frames) == 0 {
		return Node{}, false
	}
	means := make([]float64, len(frames))
	clipped := make([]float64, len(frames))
	for i, f := range frames {
		n.Sharpness = math.Max(n.Sharpness, f.Sharpness)
		means[i] = f.ExposureMean
		clipped[i] = f.ClippedPct()
	}
	n.ExposureMean = median(means)
	n.ClippedPct = median(clipped)
	return n, true
}

func median(v []float64) float64 {
	sort.Float64s(v)
	k := len(v) / 2
	if len(v)%2 == 1 {
		return v[k]
	}
	return (v[k-1] + v[k]) / 2
}

// Box is a face detection: its score and its box in 0..1 of the frame.
type Box struct {
	Score          float64
	X1, Y1, X2, Y2 float64
}

// FaceScore is the best detection score x relative face size (the box's
// share of the frame area) over boxes; 0 for none.
func FaceScore(boxes []Box) float64 {
	best := 0.0
	for _, b := range boxes {
		area := math.Max(0, b.X2-b.X1) * math.Max(0, b.Y2-b.Y1)
		best = math.Max(best, b.Score*math.Min(1, area))
	}
	return best
}

// Normalisation points of Score (docs/smart-search.md "Quality scores").
const (
	// SharpnessFull is the Laplacian variance that counts as fully sharp.
	SharpnessFull = 500.0
	// ClippedZero is the clipped percentage at which exposure's clipping
	// half reaches zero.
	ClippedZero = 30.0
	// FaceFull is the face score that counts as a full-weight face: e.g.
	// a 0.8-confidence face covering 6.25% of the frame.
	FaceFull = 0.05
)

// Score combines a node's metrics into 0-100:
//
//	S = min(1, ln(1+sharpness) / ln(1+SharpnessFull))
//	E = 0.5*(1 - 2*|exposureMean - 0.5|) + 0.5*max(0, 1 - clippedPct/ClippedZero)
//	F = min(1, faceScore / FaceFull)
//	score = 100 * (0.6*S + 0.4*E)            without faces
//	score = 100 * (0.5*S + 0.3*E + 0.2*F)    with faces (hasFace)
func Score(n Node, faceScore float64, hasFace bool) float64 {
	s := math.Min(1, math.Log1p(math.Max(0, n.Sharpness))/math.Log1p(SharpnessFull))
	e := 0.5*clamp01(1-2*math.Abs(n.ExposureMean-0.5)) + 0.5*clamp01(1-n.ClippedPct/ClippedZero)
	if !hasFace {
		return 100 * (0.6*s + 0.4*e)
	}
	f := math.Min(1, math.Max(0, faceScore)/FaceFull)
	return 100 * (0.5*s + 0.3*e + 0.2*f)
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// luminance returns img's Rec. 601 luma (0-255) box-averaged down so the
// longest edge is at most maxEdge, row-major, with its width and height.
func luminance(img image.Image, maxEdge int) ([]float64, int, int) {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, 0, 0
	}
	w, h := sw, sh
	if long := max(sw, sh); long > maxEdge {
		w = max(1, sw*maxEdge/long)
		h = max(1, sh*maxEdge/long)
	}
	sum := make([]float64, w*h)
	cnt := make([]float64, w*h)
	xmap := make([]int, sw)
	for x := range sw {
		xmap[x] = x * w / sw
	}
	add := func(x, y int, v float64) {
		i := (y*h/sh)*w + xmap[x]
		sum[i] += v
		cnt[i]++
	}
	switch src := img.(type) {
	case *image.YCbCr:
		for y := range sh {
			row := src.Y[src.YOffset(b.Min.X, b.Min.Y+y):]
			for x := range sw {
				add(x, y, float64(row[x]))
			}
		}
	case *image.Gray:
		for y := range sh {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := range sw {
				add(x, y, float64(row[x]))
			}
		}
	case *image.RGBA:
		for y := range sh {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := range sw {
				p := row[4*x:]
				add(x, y, luma(float64(p[0]), float64(p[1]), float64(p[2])))
			}
		}
	case *image.NRGBA:
		for y := range sh {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := range sw {
				p := row[4*x:]
				add(x, y, luma(float64(p[0]), float64(p[1]), float64(p[2])))
			}
		}
	default:
		for y := range sh {
			for x := range sw {
				r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				add(x, y, luma(float64(r>>8), float64(g>>8), float64(bl>>8)))
			}
		}
	}
	for i := range sum {
		if cnt[i] > 0 {
			sum[i] /= cnt[i]
		}
	}
	return sum, w, h
}

func luma(r, g, b float64) float64 { return 0.299*r + 0.587*g + 0.114*b }
