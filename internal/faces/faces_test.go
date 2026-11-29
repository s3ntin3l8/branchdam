package faces

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// person returns a deterministic unit embedding for person p, with a little
// noise per sample s, so samples of one person are ~0.9 similar and two
// people ~0.
func person(p, s int) Vec {
	base := rand.New(rand.NewPCG(uint64(p), 1))
	noise := rand.New(rand.NewPCG(uint64(p), uint64(s)+100))
	v := make(Vec, Dim)
	for i := range v {
		v[i] = float32(base.NormFloat64() + 0.3*noise.NormFloat64())
	}
	return v.Normalize()
}

func TestVecEncodeDecodeAndOps(t *testing.T) {
	a := person(1, 0)
	got, err := Decode(a.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Dot(a)-1) > 1e-6 {
		t.Fatalf("round trip lost precision: %v", got.Dot(a))
	}
	if _, err := Decode([]byte{1, 2, 3}); err == nil {
		t.Fatal("short blob decoded")
	}
	sum := a.Add(person(1, 1))
	if back := sum.Sub(person(1, 1)); math.Abs(back.Normalize().Dot(a)-1) > 1e-5 {
		t.Fatal("Add/Sub not inverse")
	}
	if z := Zero().Normalize(); z.Dot(z) != 0 {
		t.Fatal("zero normalised to non-zero")
	}
}

func TestSamplesOfOnePersonAreSimilar(t *testing.T) {
	if s := person(1, 0).Dot(person(1, 1)); s < 0.8 {
		t.Fatalf("same person similarity %v", s)
	}
	if s := person(1, 0).Dot(person(2, 0)); math.Abs(s) > 0.2 {
		t.Fatalf("different people similarity %v", s)
	}
}

func det(p, s int, score float64) Detection {
	return Detection{Box: Box{X1: 10, Y1: 10, X2: 30, Y2: 40}, Score: score, Embedding: person(p, s)}
}

func TestGroupTracks(t *testing.T) {
	frames := []Frame{
		{Ms: 0, Width: 100, Height: 100, Faces: []Detection{det(1, 0, 0.8), det(2, 0, 0.9)}},
		{Ms: 10000, Width: 100, Height: 100, Faces: []Detection{det(1, 1, 0.95)}},
		{Ms: 20000, Width: 100, Height: 100, Faces: []Detection{det(2, 1, 0.7), det(1, 2, 0.75)}},
	}
	tracks := GroupTracks(frames)
	if len(tracks) != 2 {
		t.Fatalf("tracks = %d, want 2", len(tracks))
	}
	a := tracks[0]
	if a.Frames != 3 || a.FirstMs != 0 || a.LastMs != 20000 || a.BestMs != 10000 || a.BestFrame != 1 || a.BestScore != 0.95 {
		t.Fatalf("person 1 track = %+v", a)
	}
	if a.BestBox.X1 != 0.1 || a.BestBox.Y2 != 0.4 {
		t.Fatalf("normalised box = %+v", a.BestBox)
	}
	if tracks[1].Frames != 2 {
		t.Fatalf("person 2 frames = %d", tracks[1].Frames)
	}
	// Two faces in one frame are never one track, even if alike (twins,
	// a mirror).
	twin := GroupTracks([]Frame{{Width: 1, Height: 1, Faces: []Detection{det(3, 0, 1), det(3, 1, 1)}}})
	if len(twin) != 2 {
		t.Fatalf("same-frame faces merged: %d tracks", len(twin))
	}
}

func cluster(id int64, named, hidden bool, p int, n int) Cluster {
	sum := Zero()
	for s := 0; s < n; s++ {
		sum = sum.Add(person(p, 50+s))
	}
	return Cluster{ID: id, Named: named, Hidden: hidden, Sum: sum, N: int64(n)}
}

func TestMatch(t *testing.T) {
	anna := cluster(1, true, false, 1, 5)
	unnamedBob := cluster(2, false, false, 2, 3)
	hiddenCarl := cluster(3, true, true, 3, 3)
	all := []Cluster{anna, unnamedBob, hiddenCarl}

	if d := Match(person(1, 9), all, nil, 0.6); d.Outcome != Assign || d.ClusterID != 1 {
		t.Fatalf("anna: %+v", d)
	}
	if d := Match(person(2, 9), all, nil, 0.6); d.Outcome != Join || d.ClusterID != 2 {
		t.Fatalf("bob: %+v", d)
	}
	// A hidden person absorbs their face (no new cluster) but is not a tag.
	if d := Match(person(3, 9), all, nil, 0.6); d.Outcome != Join || d.ClusterID != 3 {
		t.Fatalf("hidden carl: %+v", d)
	}
	if d := Match(person(4, 0), all, nil, 0.6); d.Outcome != NewCluster {
		t.Fatalf("stranger: %+v", d)
	}
	// Rejected: anna is not proposed again for this face.
	if d := Match(person(1, 9), all, map[int64]bool{1: true}, 0.6); d.ClusterID == 1 {
		t.Fatalf("rejected cluster chosen: %+v", d)
	}
	// Between the review floor and auto-assign: a proposal.
	sim := anna.Sum.Normalize().Dot(person(1, 9))
	if d := Match(person(1, 9), all, nil, sim+0.01); d.Outcome != Review || d.ClusterID != 1 {
		t.Fatalf("borderline: %+v (sim %v)", d, sim)
	}
	// Empty clusters are ignored.
	if d := Match(person(1, 9), []Cluster{{ID: 9, Named: true, Sum: Zero()}}, nil, 0.6); d.Outcome != NewCluster {
		t.Fatalf("empty cluster matched: %+v", d)
	}
}

func TestPlanTimestamps(t *testing.T) {
	cases := []struct {
		dur           float64
		interval, max int
		want          int
	}{
		{0, 10, 20, 1},     // unknown duration
		{4, 10, 20, 1},     // shorter than one interval
		{60, 10, 20, 6},    // one per interval
		{3600, 10, 20, 20}, // capped
	}
	for _, c := range cases {
		got := PlanTimestamps(c.dur, c.interval, c.max)
		if len(got) != c.want {
			t.Fatalf("PlanTimestamps(%v,%d,%d) = %v", c.dur, c.interval, c.max, got)
		}
		for i, s := range got {
			if s < 0 || (c.dur > 0 && s > c.dur) || (i > 0 && s <= got[i-1]) {
				t.Fatalf("bad timestamps %v for %v", got, c.dur)
			}
		}
	}
}

func embeddingJSON(v Vec) string {
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = fmt.Sprint(x)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func TestParsePredict(t *testing.T) {
	raw := fmt.Sprintf(`{"facial-recognition":[{"boundingBox":{"x1":1,"y1":2,"x2":30,"y2":40},"score":0.88,"embedding":%q}],"imageHeight":100,"imageWidth":200}`,
		embeddingJSON(person(1, 0).Add(person(1, 0))))
	got, err := parsePredict([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Score != 0.88 || got[0].Box.X2 != 30 {
		t.Fatalf("parsed = %+v", got)
	}
	if n := got[0].Embedding.Dot(got[0].Embedding); math.Abs(n-1) > 1e-5 {
		t.Fatalf("embedding not normalised: |v|^2 = %v", n)
	}
	if _, err := parsePredict([]byte(`{"facial-recognition":[{"embedding":"[1,2]"}]}`)); err == nil {
		t.Fatal("short embedding accepted")
	}
	if got, err := parsePredict([]byte(`{"facial-recognition":[],"imageHeight":1,"imageWidth":1}`)); err != nil || len(got) != 0 {
		t.Fatalf("no faces: %v %v", got, err)
	}
}
