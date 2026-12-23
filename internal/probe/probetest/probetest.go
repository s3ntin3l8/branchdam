// Package probetest holds image fixtures for tests of bounded decoding.
package probetest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"runtime"
	"testing"
)

// overLimitEdge squared is just above probe.MaxDecodePixels.
const overLimitEdge = 13000

// maxRefusalAlloc is far below what decoding an over-limit image allocates
// (at least one byte per pixel) and far above what refusing one needs.
const maxRefusalAlloc = 32 << 20

// OverLimitJPEG returns a small JPEG whose header declares more pixels than
// probe.MaxDecodePixels.
func OverLimitJPEG(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sof := bytes.Index(data, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("encoded JPEG has no baseline frame header")
	}
	binary.BigEndian.PutUint16(data[sof+5:], overLimitEdge)
	binary.BigEndian.PutUint16(data[sof+7:], overLimitEdge)
	return data
}

// RequireSmallAlloc fails t when fn allocates as if it had decoded an
// over-limit image. The counter is process-wide, so callers must not run in
// parallel with other tests.
func RequireSmallAlloc(t testing.TB, fn func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > maxRefusalAlloc {
		t.Errorf("allocated %d MiB, want at most %d MiB", got>>20, maxRefusalAlloc>>20)
	}
}
