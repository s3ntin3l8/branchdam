package probe

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	stddraw "image/draw"
	"io"

	xdraw "golang.org/x/image/draw"
)

// MaxOrientationPixels caps the pixel count of an image that ApplyOrientation
// will allocate a rotated copy for (~40 MP / ~160 MB NRGBA, well below
// MaxDecodePixels). Callers computing thumbnails, frames, or pHashes should
// downscale before rotating so large images are still oriented without a large
// buffer. Declared as a var so tests can lower it with a small fixture.
var MaxOrientationPixels int64 = 40_000_000

func orientCoord(orientation, w, h, x, y int) (int, int) {
	switch orientation {
	case 2: // flip horizontal
		return w - 1 - x, y
	case 3: // rotate 180
		return w - 1 - x, h - 1 - y
	case 4: // flip vertical
		return x, h - 1 - y
	case 5: // transpose
		return y, x
	case 6: // rotate 90 CW
		return y, h - 1 - x
	case 7: // transverse
		return w - 1 - y, h - 1 - x
	case 8: // rotate 270 CW
		return w - 1 - y, x
	default:
		return x, y
	}
}

// ApplyOrientation transforms img according to EXIF orientation (1-8).
// Values outside 2-8 (including 0 and 1) or images exceeding
// MaxOrientationPixels return img unchanged.
func ApplyOrientation(img image.Image, orientation int) image.Image {
	if img == nil {
		return nil
	}
	if b := img.Bounds(); b.Dy() > 0 && int64(b.Dx()) > MaxOrientationPixels/int64(b.Dy()) {
		return img
	}
	return Rotate(img, orientation)
}

// Rotate is ApplyOrientation without the MaxOrientationPixels cap, for a
// caller that has already scaled img to the size it wants and must not get
// it back unrotated.
func Rotate(img image.Image, orientation int) image.Image {
	if img == nil || orientation < 2 || orientation > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}

	dstW, dstH := w, h
	if orientation >= 5 {
		dstW, dstH = h, w
	}

	switch src := img.(type) {
	case *image.NRGBA:
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				sx, sy := orientCoord(orientation, w, h, x, y)
				sOff := src.PixOffset(b.Min.X+sx, b.Min.Y+sy)
				dOff := y*dst.Stride + x*4
				copy(dst.Pix[dOff:dOff+4], src.Pix[sOff:sOff+4])
			}
		}
		return dst
	case *image.RGBA:
		dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				sx, sy := orientCoord(orientation, w, h, x, y)
				sOff := src.PixOffset(b.Min.X+sx, b.Min.Y+sy)
				dOff := y*dst.Stride + x*4
				copy(dst.Pix[dOff:dOff+4], src.Pix[sOff:sOff+4])
			}
		}
		return dst
	case *image.YCbCr:
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				sx, sy := orientCoord(orientation, w, h, x, y)
				px, py := b.Min.X+sx, b.Min.Y+sy
				yi := src.YOffset(px, py)
				ci := src.COffset(px, py)
				r, g, bl := color.YCbCrToRGB(src.Y[yi], src.Cb[ci], src.Cr[ci])
				dOff := y*dst.Stride + x*4
				dst.Pix[dOff] = r
				dst.Pix[dOff+1] = g
				dst.Pix[dOff+2] = bl
				dst.Pix[dOff+3] = 255
			}
		}
		return dst
	default:
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				sx, sy := orientCoord(orientation, w, h, x, y)
				dst.Set(x, y, img.At(b.Min.X+sx, b.Min.Y+sy))
			}
		}
		return dst
	}
}

// orientForPHash applies EXIF orientation for pHash computation, downscaling
// oversized oriented images (>MaxOrientationPixels) to maxPHashEdge first so
// ApplyOrientation never skips rotation on large photos while ordinary and
// unrotated images keep their exact full-resolution pHash input.
func orientForPHash(img image.Image, orientation int) image.Image {
	const maxPHashEdge = 512
	if img == nil || orientation < 2 || orientation > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	if int64(w) > MaxOrientationPixels/int64(h) && (w > maxPHashEdge || h > maxPHashEdge) {
		var newW, newH int
		if w >= h {
			newW = maxPHashEdge
			newH = max(1, int(float64(h)*float64(maxPHashEdge)/float64(w)))
		} else {
			newH = maxPHashEdge
			newW = max(1, int(float64(w)*float64(maxPHashEdge)/float64(h)))
		}
		dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
		xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, stddraw.Over, nil)
		img = dst
	}
	return ApplyOrientation(img, orientation)
}

// ReadExifOrientation reads the EXIF orientation tag (1-8) from a JPEG, TIFF,
// or WebP stream without spawning an external process. Returns 0 if the
// format is unrecognized, no EXIF orientation tag is present, or the value is
// outside 1-8.
func ReadExifOrientation(r io.ReadSeeker) int {
	if r == nil {
		return 0
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0
	}
	var head [12]byte
	n, err := io.ReadFull(r, head[:])
	if err != nil && n < 4 {
		return 0
	}

	// TIFF: "II*\x00" (little-endian) or "MM\x00*" (big-endian).
	if (head[0] == 'I' && head[1] == 'I' && head[2] == 0x2a && head[3] == 0x00) ||
		(head[0] == 'M' && head[1] == 'M' && head[2] == 0x00 && head[3] == 0x2a) {
		return parseTIFFOrientation(r, 0)
	}

	// JPEG: SOI marker 0xFF 0xD8.
	if head[0] == 0xff && head[1] == 0xd8 {
		return readJPEGOrientation(r)
	}

	// WebP: "RIFF" <size> "WEBP".
	if n == 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return readWebPOrientation(r)
	}

	return 0
}

func readJPEGOrientation(r io.ReadSeeker) int {
	if _, err := r.Seek(2, io.SeekStart); err != nil {
		return 0
	}
	var buf [4]byte
	for {
		// Read until 0xFF marker prefix.
		if _, err := io.ReadFull(r, buf[:1]); err != nil {
			return 0
		}
		if buf[0] != 0xff {
			return 0
		}
		// Skip fill 0xFF bytes.
		var marker byte
		for {
			if _, err := io.ReadFull(r, buf[:1]); err != nil {
				return 0
			}
			if buf[0] != 0xff {
				marker = buf[0]
				break
			}
		}
		// SOS (0xDA) or EOI (0xD9): stop scanning headers.
		if marker == 0xda || marker == 0xd9 {
			return 0
		}
		// Standalone markers without payload length.
		if marker == 0x00 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if _, err := io.ReadFull(r, buf[:2]); err != nil {
			return 0
		}
		segLen := int(binary.BigEndian.Uint16(buf[:2]))
		if segLen < 2 {
			return 0
		}
		payloadLen := segLen - 2
		if marker == 0xe1 && payloadLen >= 14 {
			var exifHdr [6]byte
			if _, err := io.ReadFull(r, exifHdr[:]); err != nil {
				return 0
			}
			if string(exifHdr[:]) == "Exif\x00\x00" {
				pos, err := r.Seek(0, io.SeekCurrent)
				if err != nil {
					return 0
				}
				return parseTIFFOrientation(r, pos)
			}
			if _, err := r.Seek(int64(payloadLen-6), io.SeekCurrent); err != nil {
				return 0
			}
			continue
		}
		if _, err := r.Seek(int64(payloadLen), io.SeekCurrent); err != nil {
			return 0
		}
	}
}

func readWebPOrientation(r io.ReadSeeker) int {
	if _, err := r.Seek(12, io.SeekStart); err != nil {
		return 0
	}
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0
		}
		fourCC := string(hdr[0:4])
		chunkSize := binary.LittleEndian.Uint32(hdr[4:8])
		if fourCC == "EXIF" && chunkSize >= 8 {
			pos, err := r.Seek(0, io.SeekCurrent)
			if err != nil {
				return 0
			}
			var prefix [6]byte
			if chunkSize >= 14 {
				if _, err := io.ReadFull(r, prefix[:]); err != nil {
					return 0
				}
				if bytes.Equal(prefix[:], []byte("Exif\x00\x00")) {
					return parseTIFFOrientation(r, pos+6)
				}
			}
			return parseTIFFOrientation(r, pos)
		}
		skip := int64(chunkSize) + int64(chunkSize&1)
		if _, err := r.Seek(skip, io.SeekCurrent); err != nil {
			return 0
		}
	}
}

func parseTIFFOrientation(r io.ReadSeeker, tiffBase int64) int {
	if _, err := r.Seek(tiffBase, io.SeekStart); err != nil {
		return 0
	}
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0
	}
	var order binary.ByteOrder
	switch string(hdr[0:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(hdr[2:4]) != 0x002a {
		return 0
	}
	ifd0Offset := order.Uint32(hdr[4:8])
	if _, err := r.Seek(tiffBase+int64(ifd0Offset), io.SeekStart); err != nil {
		return 0
	}

	var countBuf [2]byte
	if _, err := io.ReadFull(r, countBuf[:]); err != nil {
		return 0
	}
	entryCount := int(order.Uint16(countBuf[:]))
	if entryCount > 512 {
		entryCount = 512
	}

	var entry [12]byte
	for i := 0; i < entryCount; i++ {
		if _, err := io.ReadFull(r, entry[:]); err != nil {
			return 0
		}
		tag := order.Uint16(entry[0:2])
		typ := order.Uint16(entry[2:4])
		count := order.Uint32(entry[4:8])
		if tag == 0x0112 && typ == 3 && count == 1 {
			orient := int(order.Uint16(entry[8:10]))
			if orient >= 1 && orient <= 8 {
				return orient
			}
			return 0
		}
	}
	return 0
}
