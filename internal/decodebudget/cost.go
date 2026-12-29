package decodebudget

import (
	"image"
	"image/color"
)

// Use says what the caller does with the decoded image, which decides how much
// memory it needs beyond the pixels.
type Use struct {
	// MaxEdge is the longest edge the caller scales the image down to with
	// CatmullRom; 0 when it does not scale it.
	MaxEdge int
	// PHash says the image is perceptual-hashed.
	PHash bool
}

// Cost is the number of bytes decoding an image of cfg for use may hold at
// once. jpeg is the zero value for other formats.
func Cost(cfg image.Config, use Use, jpeg JPEGFrame) int64 {
	w, h := int64(cfg.Width), int64(cfg.Height)
	px := w * h
	decoded := px * bytesPerPixel(cfg.ColorModel)
	// The coefficient buffer of a progressive JPEG, 4 bytes per sample,
	// lives until the decode returns: before anything is scaled.
	var coefficients int64
	if jpeg.Per > 0 {
		samples := px * jpeg.Samples / jpeg.Per
		if cfg.ColorModel == color.YCbCrModel {
			decoded = samples
		}
		if jpeg.Progressive {
			coefficients = 4 * samples
		}
	}
	var extra int64
	if edge, long := int64(use.MaxEdge), max(w, h); edge > 0 && long > edge {
		dstW, dstH := max(w*edge/long, 1), max(h*edge/long, 1)
		// CatmullRom's scratch is 32 bytes x target width x source height,
		// then come the scaled image and its rotated copy.
		extra = 32*dstW*h + 2*4*dstW*dstH
	}
	if use.PHash {
		// The rotated full-size copy, or the hash's own resize buffer.
		extra = max(extra, 4*px)
	}
	return decoded + max(extra, coefficients)
}

// bytesPerPixel is what the decoded image holds per pixel. image.Config does
// not say how chroma is subsampled, so YCbCr counts as 4:4:4 unless a JPEG
// frame header says otherwise.
func bytesPerPixel(m color.Model) int64 {
	switch m {
	case color.GrayModel, color.AlphaModel:
		return 1
	case color.Gray16Model, color.Alpha16Model:
		return 2
	case color.YCbCrModel:
		return 3
	case color.RGBA64Model, color.NRGBA64Model:
		return 8
	}
	if _, ok := m.(color.Palette); ok {
		return 1
	}
	return 4
}
