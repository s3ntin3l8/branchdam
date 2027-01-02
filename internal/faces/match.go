package faces

import "math"

// Similarity thresholds (cosine, on normalised InsightFace embeddings).
// Immich clusters at a cosine distance of 0.5, i.e. similarity 0.5.
const (
	// TrackSimilarity groups faces within one clip into a track.
	TrackSimilarity = 0.5
	// JoinSimilarity joins a track to an unnamed (or hidden) cluster.
	JoinSimilarity = 0.5
	// ReviewSimilarity is the floor for proposing a named person for review;
	// at or above the auto-assign setting the person is tagged directly.
	ReviewSimilarity = 0.45
	// ClipReviewSimilarity is the floor for proposing a named person already
	// assigned in the same clip (the clip rule, clip.go). It is lower than
	// ReviewSimilarity because a person seen in a clip is much more likely to
	// be another of its faces than anyone else in the library, also in
	// profile or further away. It never assigns.
	ClipReviewSimilarity = 0.35
	// SamePersonSimilarity is the floor between the average fingerprints of
	// two unnamed clusters to list them as probably one person.
	SamePersonSimilarity = 0.5
	// ExemplarK is how many of a cluster's closest members are averaged
	// when comparing a face with a person's individual faces.
	ExemplarK = 3
)

// Frame is one sampled frame and the faces detected in it.
type Frame struct {
	Ms     int64
	Width  int
	Height int
	Faces  []Detection
}

// NormBox is a bounding box as fractions (0..1) of the frame.
type NormBox struct {
	X1, Y1, X2, Y2 float64
}

// Sighting is one sampled frame a track's face was found in: when, where in
// the frame and how sure the detector was.
type Sighting struct {
	Ms    int64
	Box   NormBox
	Score float64
}

// Track is one person within one clip: the faces across frames that look
// alike, reduced to a mean embedding and the best face.
type Track struct {
	Sum       Vec // sum of member embeddings
	Frames    int
	BestScore float64
	BestMs    int64
	BestFrame int // index into the frames passed to GroupTracks
	BestBox   NormBox
	FirstMs   int64
	LastMs    int64
	// Sightings has one entry per sampled frame the track's face was found
	// in, in frame order.
	Sightings []Sighting
}

// Embedding is the track's normalised mean embedding.
func (t *Track) Embedding() Vec { return t.Sum.Normalize() }

// GroupTracks groups the faces of one clip, in frame order, into tracks: a
// face joins the most similar track at or above TrackSimilarity, otherwise
// it starts a new one. Two faces in the same frame never join the same
// track (they are two people). Deterministic for a given input.
func GroupTracks(frames []Frame) []Track {
	var g grouper
	for _, fr := range frames {
		g.add(fr)
	}
	return g.tracks
}

// grouper is GroupTracks one frame at a time.
type grouper struct {
	tracks []Track
	n      int // frames added
}

func (g *grouper) add(fr Frame) {
	fi := g.n
	g.n++
	used := map[int]bool{}
	for _, face := range fr.Faces {
		best, bestSim := -1, TrackSimilarity
		for ti := range g.tracks {
			if used[ti] {
				continue
			}
			if s := g.tracks[ti].Embedding().Dot(face.Embedding); s >= bestSim {
				if best == -1 || s > bestSim {
					best, bestSim = ti, s
				}
			}
		}
		box := normalize(face.Box, fr.Width, fr.Height)
		if best == -1 {
			g.tracks = append(g.tracks, Track{
				Sum: face.Embedding.Add(nil), Frames: 1, BestScore: face.Score, BestMs: fr.Ms,
				BestFrame: fi, BestBox: box, FirstMs: fr.Ms, LastMs: fr.Ms,
				Sightings: []Sighting{{Ms: fr.Ms, Box: box, Score: face.Score}},
			})
			used[len(g.tracks)-1] = true
			continue
		}
		t := &g.tracks[best]
		t.Sum = t.Sum.Add(face.Embedding)
		t.Frames++
		t.LastMs = fr.Ms
		t.Sightings = append(t.Sightings, Sighting{Ms: fr.Ms, Box: box, Score: face.Score})
		if face.Score > t.BestScore {
			t.BestScore, t.BestMs, t.BestFrame, t.BestBox = face.Score, fr.Ms, fi, box
		}
		used[best] = true
	}
}

// SampleStepMs is the spacing between the sampled frames: the smallest gap
// between two consecutive ones (a frame ffmpeg could not decode leaves a
// double gap, which would overstate it). 0 for fewer than two frames.
func SampleStepMs(frames []Frame) int64 {
	var step int64
	for i := 1; i < len(frames); i++ {
		if gap := frames[i].Ms - frames[i-1].Ms; gap > 0 && (step == 0 || gap < step) {
			step = gap
		}
	}
	return step
}

func normalize(b Box, w, h int) NormBox {
	if w <= 0 || h <= 0 {
		return NormBox{}
	}
	clamp := func(x float64) float64 {
		if x < 0 {
			return 0
		}
		if x > 1 {
			return 1
		}
		return x
	}
	return NormBox{
		X1: clamp(b.X1 / float64(w)), Y1: clamp(b.Y1 / float64(h)),
		X2: clamp(b.X2 / float64(w)), Y2: clamp(b.Y2 / float64(h)),
	}
}

// Cluster is a known person (named or not) as the matcher sees it.
type Cluster struct {
	ID     int64
	Named  bool
	Hidden bool
	Sum    Vec
	N      int64
	// Members are the embeddings of the counted appearances (ASSIGNED or
	// UNNAMED), the same set Sum and N cover; proposals are not members.
	Members []Vec
	// QMembers holds int8-quantized member exemplars when loaded from the
	// worker's bounded in-memory snapshot.
	QMembers []qVec
}

// ClusterSimilarity compares a face with a cluster by its average and by its
// closest individual faces, whichever is higher: a person who looks clearly
// different in some pictures still matches, while averaging the top ExemplarK
// keeps one wrongly assigned face from pulling strangers in.
func ClusterSimilarity(c Cluster, emb Vec) float64 {
	top := closest(topSims{}, c.Members, emb)
	top = closestQ(top, c.QMembers, emb)
	return max(c.Sum.Normalize().Dot(emb), top.mean())
}

// topSims holds the ExemplarK best similarities seen so far, ascending.
type topSims struct {
	best [ExemplarK]float64
	n    int
}

// add records one similarity, without allocating.
func (t *topSims) add(sim float64) {
	if t.n == 0 {
		for i := range t.best {
			t.best[i] = math.Inf(-1)
		}
	}
	t.n = min(t.n+1, ExemplarK)
	for i := 0; i < ExemplarK && sim > t.best[i]; i++ {
		if i > 0 {
			t.best[i-1] = t.best[i]
		}
		t.best[i] = sim
	}
}

// mean is the average of the recorded similarities, -Inf without any.
func (t topSims) mean() float64 {
	if t.n == 0 {
		return math.Inf(-1)
	}
	var sum float64
	for _, sim := range t.best[ExemplarK-t.n:] {
		sum += sim
	}
	return sum / float64(t.n)
}

// closest adds the similarity of emb to each member to t.
func closest(t topSims, members []Vec, emb Vec) topSims {
	for _, m := range members {
		t.add(m.Dot(emb))
	}
	return t
}

// closestQ adds the similarity of emb to each quantized member to t.
func closestQ(t topSims, members []qVec, emb Vec) topSims {
	for i := range members {
		t.add(members[i].Dot(emb))
	}
	return t
}

// Outcome of matching one track.
type Outcome int

const (
	// Assign tags the named cluster without review.
	Assign Outcome = iota
	// Review proposes the named cluster for a person to confirm.
	Review
	// Join adds the track to an unnamed or hidden cluster.
	Join
	// NewCluster starts a new unnamed cluster.
	NewCluster
)

// Decision is the matcher's verdict for one track.
type Decision struct {
	Outcome    Outcome
	ClusterID  int64 // 0 for NewCluster
	Similarity float64
}

// Match decides where a track embedding belongs. autoAssign is the
// similarity at or above which a named, visible person is tagged directly.
// rejected lists clusters a person already said this face is not.
//
//  1. best named, visible cluster >= autoAssign            -> Assign
//  2. best unnamed/hidden cluster >= JoinSimilarity and at
//     least as similar as the best named one               -> Join
//  3. best named, visible cluster >= ReviewSimilarity      -> Review
//  4. otherwise                                            -> NewCluster
//
// Ties go to the lowest cluster id (clusters are scanned in the given order,
// which callers keep id-ascending).
func Match(emb Vec, clusters []Cluster, rejected map[int64]bool, autoAssign float64) Decision {
	return matchBy(clusters, rejected, autoAssign, func(i int) float64 { return ClusterSimilarity(clusters[i], emb) })
}

// matchBy is Match with the similarity to clusters[i] supplied by sim.
func matchBy(clusters []Cluster, rejected map[int64]bool, autoAssign float64, sim func(i int) float64) Decision {
	namedID, namedSim := int64(0), -2.0
	otherID, otherSim := int64(0), -2.0
	for i, c := range clusters {
		if c.N <= 0 || rejected[c.ID] {
			continue
		}
		s := sim(i)
		if c.Named && !c.Hidden {
			if s > namedSim {
				namedID, namedSim = c.ID, s
			}
		} else if s > otherSim {
			otherID, otherSim = c.ID, s
		}
	}
	switch {
	case namedID != 0 && namedSim >= autoAssign:
		return Decision{Outcome: Assign, ClusterID: namedID, Similarity: namedSim}
	case otherID != 0 && otherSim >= JoinSimilarity && otherSim >= namedSim:
		return Decision{Outcome: Join, ClusterID: otherID, Similarity: otherSim}
	case namedID != 0 && namedSim >= ReviewSimilarity:
		return Decision{Outcome: Review, ClusterID: namedID, Similarity: namedSim}
	}
	return Decision{Outcome: NewCluster}
}

// PlanTimestamps returns the seconds to sample from a clip of duration
// seconds: every interval seconds starting at half an interval (skipping a
// black first frame), at most max of them spread evenly over the clip, and
// at least one (the middle) for a clip shorter than an interval or of
// unknown (<= 0) duration.
func PlanTimestamps(duration float64, interval, max int) []float64 {
	if interval <= 0 {
		interval = 10
	}
	if max <= 0 {
		max = 1
	}
	if duration <= 0 {
		return []float64{0}
	}
	n := int(duration / float64(interval))
	if n < 1 {
		return []float64{duration / 2}
	}
	if n > max {
		n = max
	}
	step := duration / float64(n)
	out := make([]float64, n)
	for i := range out {
		out[i] = step*float64(i) + step/2
	}
	return out
}
