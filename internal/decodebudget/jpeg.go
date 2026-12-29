package decodebudget

import (
	"encoding/binary"
	"io"
)

// JPEGFrame is what a JPEG's frame header says that image.Config does not.
// The zero value means unknown.
type JPEGFrame struct {
	// Progressive JPEGs are decoded through a coefficient buffer.
	Progressive bool
	// The frame holds Samples/Per samples per pixel: 3/1 for 4:4:4, 6/4
	// for 4:2:0.
	Samples, Per int64
}

// ReadJPEGFrame reads r up to the JPEG frame header. It returns the zero
// value when r is not a JPEG or has no readable header.
func ReadJPEGFrame(r io.ReadSeeker) JPEGFrame {
	var b [2]byte
	read := func(p []byte) bool {
		_, err := io.ReadFull(r, p)
		return err == nil
	}
	if !read(b[:]) || b != [2]byte{0xff, 0xd8} {
		return JPEGFrame{}
	}
	for {
		if !read(b[:1]) || b[0] != 0xff {
			return JPEGFrame{}
		}
		marker := byte(0xff)
		for marker == 0xff { // fill bytes
			if !read(b[:1]) {
				return JPEGFrame{}
			}
			marker = b[0]
		}
		switch {
		case marker == 0x00 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8):
			continue // no payload
		case marker == 0xd9 || marker == 0xda:
			return JPEGFrame{}
		}
		if !read(b[:]) {
			return JPEGFrame{}
		}
		length := int(binary.BigEndian.Uint16(b[:])) - 2
		if length < 0 {
			return JPEGFrame{}
		}
		// SOF0-SOF15, without DHT, JPG and DAC which share the range.
		if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			payload := make([]byte, length)
			if !read(payload) {
				return JPEGFrame{}
			}
			return parseFrame(payload, marker == 0xc2)
		}
		if _, err := r.Seek(int64(length), io.SeekCurrent); err != nil {
			return JPEGFrame{}
		}
	}
}

// parseFrame reads a start-of-frame payload: precision, height, width, the
// component count and then id, sampling factors and table per component.
func parseFrame(p []byte, progressive bool) JPEGFrame {
	if len(p) < 6 || len(p) < 6+3*int(p[5]) {
		return JPEGFrame{}
	}
	var sum, maxH, maxV int64
	for i := range int(p[5]) {
		h, v := int64(p[7+3*i]>>4), int64(p[7+3*i]&0x0f)
		sum += h * v
		maxH, maxV = max(maxH, h), max(maxV, v)
	}
	if sum == 0 {
		return JPEGFrame{}
	}
	return JPEGFrame{Progressive: progressive, Samples: sum, Per: maxH * maxV}
}
