package probetest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"testing"
)

// OrientedJPEG encodes img as a JPEG carrying the given EXIF Orientation.
// The pixels are stored as they are; a reader is meant to turn them.
func OrientedJPEG(t testing.TB, img image.Image, orientation int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	// A little-endian TIFF header and one IFD entry: tag 0x0112, SHORT.
	exif := []byte("Exif\x00\x00II\x2a\x00")
	le := binary.LittleEndian
	exif = le.AppendUint32(exif, 8)
	exif = le.AppendUint16(exif, 1)
	exif = le.AppendUint16(exif, 0x0112)
	exif = le.AppendUint16(exif, 3)
	exif = le.AppendUint32(exif, 1)
	exif = le.AppendUint32(exif, uint32(orientation))

	raw := buf.Bytes()
	out := append([]byte{}, raw[:2]...)
	out = append(out, 0xff, 0xe1)
	out = binary.BigEndian.AppendUint16(out, uint16(2+len(exif)))
	out = append(out, exif...)
	return append(out, raw[2:]...)
}
