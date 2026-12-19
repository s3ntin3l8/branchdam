package smartsearch

import (
	"errors"
	"math"
	"math/rand"
	"testing"
)

func unit(r *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	var s float64
	for i := range v {
		x := r.NormFloat64()
		v[i] = float32(x)
		s += x * x
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / math.Sqrt(s))
	}
	return v
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

// quantTolerance is the stated bound on |int8 score - float32 score| for
// unit vectors of CLIP's 512 dims: one quantisation step per component is
// maxAbs/127, and the rounding errors largely cancel in the sum. A real
// match scores 0.2-0.35, so 0.01 does not reorder meaningful results.
const quantTolerance = 0.01

func TestQuantisationError(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	x := NewIndex()
	x.Reset("m")
	worst := 0.0
	for n := int64(1); n <= 200; n++ {
		v := unit(r, 512)
		if err := x.Set("m", n, []Frame{{Ms: 0, Vec: v}}); err != nil {
			t.Fatal(err)
		}
		q := unit(r, 512)
		// Blend so the score covers the realistic range, not just ~0.
		for i := range q {
			q[i] = 0.3*v[i] + q[i]
		}
		var s float64
		for _, f := range q {
			s += float64(f) * float64(f)
		}
		for i := range q {
			q[i] = float32(float64(q[i]) / math.Sqrt(s))
		}
		got, err := x.Search(Query{Model: "m", Vec: q, IDs: []int64{n}, MinScore: -1})
		if err != nil || len(got) != 1 {
			t.Fatalf("search: %v %v", got, err)
		}
		if d := math.Abs(got[0].Score - dot(v, q)); d > worst {
			worst = d
		}
	}
	if worst > quantTolerance {
		t.Fatalf("worst quantisation error %.5f > %.3f", worst, quantTolerance)
	}
}

func TestMaxOverFramesAndBestFrame(t *testing.T) {
	x := NewIndex()
	x.Reset("m")
	a := []float32{1, 0, 0}
	b := []float32{0, 1, 0}
	c := []float32{0.6, 0.8, 0}
	if err := x.Set("m", 1, []Frame{{Ms: 0, Vec: b}, {Ms: 10000, Vec: a}, {Ms: 20000, Vec: c}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Set("m", 2, []Frame{{Ms: 5000, Vec: c}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Set("m", 3, []Frame{{Ms: 0, Vec: b}}); err != nil {
		t.Fatal(err)
	}
	got, err := x.Search(Query{Model: "m", Vec: a, MinScore: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].NodeID != 1 || got[0].FrameMs != 10000 || got[1].NodeID != 2 || got[1].FrameMs != 5000 {
		t.Fatalf("matches = %+v", got)
	}
	if math.Abs(got[0].Score-1) > quantTolerance || math.Abs(got[1].Score-0.6) > quantTolerance {
		t.Fatalf("scores = %+v", got)
	}
	// Max caps after ordering.
	if got, _ := x.Search(Query{Model: "m", Vec: a, MinScore: -1, Max: 1}); len(got) != 1 || got[0].NodeID != 1 {
		t.Fatalf("capped = %+v", got)
	}
	// A proxy (no vectors) scores as its best master, with the master's frame.
	got, _ = x.Search(Query{Model: "m", Vec: a, MinScore: 0.5, Masters: map[int64][]int64{9: {3, 2}}})
	if len(got) != 3 || got[1].NodeID != 9 || got[1].FrameMs != 5000 { // ties: id descending
		t.Fatalf("proxy = %+v", got)
	}
	got, _ = x.Search(Query{Model: "m", Vec: a, MinScore: 0.5, IDs: []int64{9, 3, 77}, Masters: map[int64][]int64{9: {1}}})
	if len(got) != 1 || got[0].NodeID != 9 || got[0].FrameMs != 10000 {
		t.Fatalf("restricted proxy = %+v", got)
	}
	// Removing a node.
	if err := x.Set("m", 1, nil); err != nil || x.Len() != 2 {
		t.Fatalf("remove: %v len %d", err, x.Len())
	}
}

func TestModelAndDimensionGuard(t *testing.T) {
	x := NewIndex()
	x.Reset("m1")
	if err := x.Set("m1", 1, []Frame{{Vec: []float32{1, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Set("m1", 2, []Frame{{Vec: []float32{1, 0}}}); !errors.Is(err, ErrDimension) {
		t.Fatalf("other dim = %v", err)
	}
	if err := x.Set("m1", 2, []Frame{{Vec: []float32{1, 0, 0}}, {Ms: 1, Vec: []float32{1}}}); !errors.Is(err, ErrDimension) {
		t.Fatalf("mixed dims = %v", err)
	}
	if err := x.Set("m2", 2, []Frame{{Vec: []float32{1, 0, 0}}}); !errors.Is(err, ErrModel) {
		t.Fatalf("other model = %v", err)
	}
	if _, err := x.Search(Query{Model: "m1", Vec: []float32{1, 0}}); !errors.Is(err, ErrDimension) {
		t.Fatalf("query dim = %v", err)
	}
	if _, err := x.Search(Query{Model: "m2", Vec: []float32{1, 0, 0}}); !errors.Is(err, ErrModel) {
		t.Fatalf("query model = %v", err)
	}
	// A model change drops every old vector; a new dimension is accepted.
	x.Reset("m2")
	if x.Len() != 0 || x.Model() != "m2" {
		t.Fatalf("after reset len %d model %q", x.Len(), x.Model())
	}
	if err := x.Set("m2", 1, []Frame{{Vec: []float32{1, 0}}}); err != nil {
		t.Fatal(err)
	}
}

func TestVecRoundTrip(t *testing.T) {
	v := []float32{0.5, -0.25, 1e-7}
	got, err := DecodeVec(EncodeVec(v))
	if err != nil || len(got) != 3 || got[0] != v[0] || got[1] != v[1] || got[2] != v[2] {
		t.Fatalf("round trip = %v %v", got, err)
	}
	if _, err := DecodeVec([]byte{1, 2, 3}); err == nil {
		t.Fatal("malformed blob accepted")
	}
}

func TestSimilarMaxOverFramePairs(t *testing.T) {
	x := NewIndex()
	x.Reset("m")
	a := []float32{1, 0, 0}
	b := []float32{0, 1, 0}
	c := []float32{0.6, 0.8, 0}
	d := []float32{0, 0, 1}
	set := func(id int64, frames ...Frame) {
		t.Helper()
		if err := x.Set("m", id, frames); err != nil {
			t.Fatal(err)
		}
	}
	set(1, Frame{Ms: 0, Vec: a}, Frame{Ms: 1000, Vec: d}) // source
	set(2, Frame{Ms: 0, Vec: b}, Frame{Ms: 7000, Vec: c}) // best pair a.c = 0.6 at 7000
	set(3, Frame{Ms: 4000, Vec: d})                       // d.d = 1
	set(4, Frame{Ms: 0, Vec: b})                          // 0
	set(5, Frame{Ms: 0, Vec: a})                          // 1, ties with 3: id ascending

	got, err := x.Similar(SimilarQuery{Model: "m", Source: 1, Exclude: map[int64]bool{1: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].NodeID != 3 || got[0].FrameMs != 4000 || got[1].NodeID != 5 ||
		got[2].NodeID != 2 || got[2].FrameMs != 7000 || got[3].NodeID != 4 {
		t.Fatalf("matches = %+v", got)
	}
	if math.Abs(got[0].Score-1) > quantTolerance || math.Abs(got[2].Score-0.6) > quantTolerance || math.Abs(got[3].Score) > quantTolerance {
		t.Fatalf("scores = %+v", got)
	}
	// SourceMs is the source's frame of the best pair: d (1000) for node 3,
	// a (0) for node 2.
	if got[0].SourceMs != 1000 || got[2].SourceMs != 0 {
		t.Fatalf("source frames = %+v", got)
	}
	if !x.Has(1) || x.Has(99) {
		t.Fatal("Has disagrees with the indexed nodes")
	}
	// Max caps after ordering; IDs restricts the candidates.
	if got, _ := x.Similar(SimilarQuery{Model: "m", Source: 1, Exclude: map[int64]bool{1: true}, Max: 1}); len(got) != 1 || got[0].NodeID != 3 {
		t.Fatalf("capped = %+v", got)
	}
	// The bounded top-K keeps exactly the prefix of the full ranking,
	// including the 3/5 tie broken by id.
	for limit := 1; limit <= len(got)+1; limit++ {
		capped, _ := x.Similar(SimilarQuery{Model: "m", Source: 1, Exclude: map[int64]bool{1: true}, Max: limit})
		want := got[:min(limit, len(got))]
		if len(capped) != len(want) {
			t.Fatalf("max %d: %+v", limit, capped)
		}
		for i := range want {
			if capped[i].NodeID != want[i].NodeID || capped[i].Score != want[i].Score {
				t.Fatalf("max %d: %+v, want %+v", limit, capped, want)
			}
		}
	}
	if got, _ := x.Similar(SimilarQuery{Model: "m", Source: 1, IDs: []int64{2, 4, 77}}); len(got) != 2 || got[0].NodeID != 2 {
		t.Fatalf("restricted = %+v", got)
	}
	// A proxy source (no vectors) uses its masters' frames; a proxy
	// candidate scores as its master.
	masters := map[int64][]int64{9: {2}, 10: {5}}
	got, err = x.Similar(SimilarQuery{Model: "m", Source: 9, Masters: masters, Exclude: map[int64]bool{9: true, 2: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0].NodeID != 4 || math.Abs(got[0].Score-1) > quantTolerance {
		t.Fatalf("proxy source = %+v", got)
	}
	for _, m := range got {
		if m.NodeID == 10 && math.Abs(m.Score-0.6) > quantTolerance {
			t.Fatalf("proxy candidate = %+v", m)
		}
	}
	// No vectors at all: ErrNoVectors. Wrong model: ErrModel.
	if _, err := x.Similar(SimilarQuery{Model: "m", Source: 42, Masters: masters}); !errors.Is(err, ErrNoVectors) {
		t.Fatalf("no vectors: %v", err)
	}
	if _, err := x.Similar(SimilarQuery{Model: "other", Source: 1}); !errors.Is(err, ErrModel) {
		t.Fatalf("model: %v", err)
	}
}

func TestFrameScores(t *testing.T) {
	x := NewIndex()
	x.Reset("m")
	if err := x.Set("m", 1, []Frame{{Ms: 20, Vec: []float32{0, 1}}, {Ms: 0, Vec: []float32{1, 0}}, {Ms: 10, Vec: []float32{0.6, 0.8}}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Set("m", 2, []Frame{{Ms: 5, Vec: []float32{0.1, 0.99}}}); err != nil {
		t.Fatal(err)
	}
	q := []float32{1, 0}
	got, err := x.FrameScores("m", 1, q, nil)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %v, %v", got, err)
	}
	for i, want := range []struct {
		ms    int64
		score float64
	}{{0, 1}, {10, 0.6}, {20, 0}} {
		if got[i].Ms != want.ms || math.Abs(got[i].Score-want.score) > 0.01 {
			t.Errorf("frame %d = %+v, want %+v", i, got[i], want)
		}
	}
	// A proxy (id 9, no vectors) resolves to its best-scoring master.
	got, err = x.FrameScores("m", 9, q, []int64{2, 1, 77})
	if err != nil || len(got) != 3 || got[0].Ms != 0 {
		t.Fatalf("proxy: %v, %v", got, err)
	}
	if got, err = x.FrameScores("m", 404, q, nil); err != nil || got != nil {
		t.Fatalf("unknown: %v, %v", got, err)
	}
	if _, err = x.FrameScores("other", 1, q, nil); !errors.Is(err, ErrModel) {
		t.Fatalf("model: %v", err)
	}
	if _, err = x.FrameScores("m", 1, []float32{1, 0, 0}, nil); !errors.Is(err, ErrDimension) {
		t.Fatalf("dim: %v", err)
	}
}
