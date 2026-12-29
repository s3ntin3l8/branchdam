package thumbs

import (
	"image"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Still is a decoded still image as it is stored, not yet turned upright,
// with the EXIF orientation that turns it. Keeping the two apart lets each
// consumer shrink the image to the size it needs before rotating it: turning
// a full-resolution photo first, or scaling it to a large size on the way,
// costs gigabytes (#1845).
type Still struct {
	Image image.Image
	// Orientation is the EXIF orientation (1-8); 0 when unknown.
	Orientation int
	// share is the decode budget Image holds; see Release.
	share *decodebudget.Share
}

// Release drops the image and returns its share of the decode budget. Call it
// as soon as the smaller copies are made: before a slow call such as a model
// service request, and before decoding anything else.
func (s *Still) Release() {
	s.Image = nil
	s.share.Release()
}

// Oriented returns the image upright with its longest edge at most maxEdgePx.
// It scales first and rotates last, and never upscales.
func (s Still) Oriented(maxEdgePx int) image.Image {
	return probe.Rotate(scaleToMaxEdge(s.Image, maxEdgePx), s.Orientation)
}
