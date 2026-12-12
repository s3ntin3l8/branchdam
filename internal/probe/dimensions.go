package probe

import (
	"strconv"
	"strings"
)

// imageSize reads the stored pixel size from an exiftool row. File:ImageWidth
// and File:ImageHeight are the codec's own header values; formats without
// them (PNG, TIFF, HEIC, some RAW) fall back to Composite:ImageSize and then
// EXIF:ExifImageWidth/Height. A source counts only when both halves are
// positive integers, and halves are never mixed across sources.
func imageSize(row map[string]any) (width, height int) {
	pair := func(w, h string) (int, int, bool) {
		pw, ph := positiveInt(w), positiveInt(h)
		return pw, ph, pw > 0 && ph > 0
	}
	if w, h, ok := pair(valString(row, "File:ImageWidth"), valString(row, "File:ImageHeight")); ok {
		return w, h
	}
	// "W H" under -n, "WxH" in exiftool's printed form.
	size := strings.FieldsFunc(valString(row, "Composite:ImageSize"), func(r rune) bool { return r == 'x' || r == ' ' })
	if len(size) == 2 {
		if w, h, ok := pair(size[0], size[1]); ok {
			return w, h
		}
	}
	if w, h, ok := pair(valString(row, "EXIF:ExifImageWidth"), valString(row, "EXIF:ExifImageHeight")); ok {
		return w, h
	}
	return 0, 0
}

// positiveInt parses s as a positive integer, or returns 0.
func positiveInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// DisplaySize turns a stored pixel size into the size as shown. orientation
// is EXIF:Orientation for a still (5-8 are the quarter turns) and rotation is
// a video's display rotation in degrees; pass 0 for whichever does not apply
// or was not recorded. ok is false when the size is unknown: a non-positive
// side or an orientation outside 0-8.
func DisplaySize(width, height, orientation, rotation int) (w, h int, ok bool) {
	if width <= 0 || height <= 0 || orientation < 0 || orientation > 8 {
		return 0, 0, false
	}
	quarterTurn := rotation%180 == 90 || rotation%180 == -90
	if orientation >= 5 || quarterTurn {
		return height, width, true
	}
	return width, height, true
}
