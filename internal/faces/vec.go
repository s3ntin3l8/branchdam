// Package faces detects and recognises people in original footage
// (docs/people.md). Detection and the face fingerprint (embedding) come
// from Immich's machine-learning service over HTTP (Client); everything
// else is here: sampling frames, grouping one clip's faces into tracks,
// matching tracks against known people (clusters), and the background
// Worker that stores the result.
//
// Embeddings are biometric data. They are stored in face_appearances and
// face_clusters and never leave the server: no API response carries one.
package faces

import (
	"encoding/binary"
	"errors"
	"math"
)

// Dim is the embedding length of Immich's InsightFace models.
const Dim = 512

// Vec is a face embedding or a sum of embeddings.
type Vec []float32

// Normalize returns v scaled to unit length (a zero vector stays zero).
func (v Vec) Normalize() Vec {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	out := make(Vec, len(v))
	if sum == 0 {
		return out
	}
	inv := 1 / math.Sqrt(sum)
	for i, x := range v {
		out[i] = float32(float64(x) * inv)
	}
	return out
}

// Dot is the dot product; for unit vectors it is the cosine similarity. It
// is the matcher's hot loop, hence the four independent sums per round. Their
// order rounds differently from a plain loop, by far less than any threshold
// is meaningful to.
func (v Vec) Dot(w Vec) float64 {
	n := min(len(v), len(w))
	v, w = v[:n], w[:n]
	var s0, s1, s2, s3 float64
	for len(v) >= 4 && len(w) >= 4 {
		s0 += float64(v[0]) * float64(w[0])
		s1 += float64(v[1]) * float64(w[1])
		s2 += float64(v[2]) * float64(w[2])
		s3 += float64(v[3]) * float64(w[3])
		v, w = v[4:], w[4:]
	}
	for i := range v {
		s0 += float64(v[i]) * float64(w[i])
	}
	return s0 + s1 + s2 + s3
}

// Add returns v + w (w may be nil: v copied).
func (v Vec) Add(w Vec) Vec {
	out := make(Vec, len(v))
	copy(out, v)
	for i := range w {
		if i < len(out) {
			out[i] += w[i]
		}
	}
	return out
}

// Sub returns v - w.
func (v Vec) Sub(w Vec) Vec {
	out := make(Vec, len(v))
	copy(out, v)
	for i := range w {
		if i < len(out) {
			out[i] -= w[i]
		}
	}
	return out
}

// Encode packs v as little-endian float32, the face_* BLOB format.
func (v Vec) Encode() []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// ErrBadVector is returned for a BLOB that is not Dim float32 values.
var ErrBadVector = errors.New("faces: malformed embedding blob")

// Decode unpacks an Encode-d vector.
func Decode(b []byte) (Vec, error) {
	if len(b) != 4*Dim {
		return nil, ErrBadVector
	}
	v := make(Vec, Dim)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v, nil
}

// Zero returns a Dim-length zero vector, the sum of an empty cluster.
func Zero() Vec { return make(Vec, Dim) }
