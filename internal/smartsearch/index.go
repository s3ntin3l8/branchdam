// Package smartsearch is semantic ("smart") search over footage
// (docs/smart-search.md): a background Worker embeds sampled frames of
// masters and exports with a CLIP model in Immich's machine-learning
// service (internal/immichml), stores the vectors in node_clip_frames, and
// keeps them in an in-memory Index that the asset list scores a text query
// against. Vectors never leave the server.
package smartsearch

import (
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// Frame is one sampled frame's embedding.
type Frame struct {
	Ms  int64
	Vec []float32 // L2-normalised
}

// Match is a node's score for a query: the best of its frames.
type Match struct {
	NodeID  int64
	Score   float64
	FrameMs int64
	// SourceMs is, for Similar, the source's frame of the best pair (0
	// for a text query).
	SourceMs int64
}

// qframe is an int8-quantised frame vector: v[i] ~= scale * q[i].
type qframe struct {
	ms    int64
	scale float32
	q     []int8
}

// ErrDimension is returned for a vector whose length differs from the
// index's (a model change the index was not told about).
var ErrDimension = errors.New("smartsearch: vector dimension does not match the index")

// ErrModel is returned when a caller's model differs from the index's.
var ErrModel = errors.New("smartsearch: index holds another model's vectors")

// Index holds the frame vectors of one CLIP model in memory, int8
// quantised, for brute-force scoring. Only the Worker mutates it; queries
// take the read lock.
type Index struct {
	mu    sync.RWMutex
	model string
	dim   int
	nodes map[int64][]qframe
}

// NewIndex returns an empty index for no model.
func NewIndex() *Index { return &Index{nodes: map[int64][]qframe{}} }

// Model is the model whose vectors the index holds ("" before the first load).
func (x *Index) Model() string {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.model
}

// Len is the number of nodes with vectors.
func (x *Index) Len() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.nodes)
}

// Has reports whether node has frame vectors in the index.
func (x *Index) Has(nodeID int64) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.nodes[nodeID]) > 0
}

// NodeIDs lists the nodes with vectors, ascending.
func (x *Index) NodeIDs() []int64 {
	x.mu.RLock()
	ids := make([]int64, 0, len(x.nodes))
	for id := range x.nodes {
		ids = append(ids, id)
	}
	x.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// Reset drops every vector and switches the index to model.
func (x *Index) Reset(model string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.model, x.dim, x.nodes = model, 0, map[int64][]qframe{}
}

// adopt atomically takes over from's model and vectors. from must not be
// used afterwards.
func (x *Index) adopt(from *Index) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.model, x.dim, x.nodes = from.model, from.dim, from.nodes
}

// Set replaces a node's frames (none removes the node). The first vector
// fixes the index's dimension; a vector of another length is refused.
func (x *Index) Set(model string, nodeID int64, frames []Frame) error {
	qs := make([]qframe, 0, len(frames))
	dim := 0
	for _, f := range frames {
		if dim == 0 {
			dim = len(f.Vec)
		}
		if len(f.Vec) == 0 || len(f.Vec) != dim {
			return ErrDimension
		}
		qs = append(qs, quantize(f.Ms, f.Vec))
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if model != x.model {
		return ErrModel
	}
	if len(qs) == 0 {
		delete(x.nodes, nodeID)
		return nil
	}
	if x.dim == 0 {
		x.dim = dim
	} else if x.dim != dim {
		return ErrDimension
	}
	x.nodes[nodeID] = qs
	return nil
}

func quantize(ms int64, v []float32) qframe {
	var maxAbs float32
	for _, f := range v {
		if a := float32(math.Abs(float64(f))); a > maxAbs {
			maxAbs = a
		}
	}
	qf := qframe{ms: ms, q: make([]int8, len(v))}
	if maxAbs == 0 {
		return qf
	}
	qf.scale = maxAbs / 127
	for i, f := range v {
		qf.q[i] = int8(math.Round(float64(f / qf.scale)))
	}
	return qf
}

func (f qframe) dot(q []float32) float64 {
	var sum float32
	for i, v := range f.q {
		sum += float32(v) * q[i]
	}
	return float64(sum * f.scale)
}

// best is a node's max-over-frames score; ok is false for an unknown node.
func (x *Index) best(id int64, q []float32) (Match, bool) {
	frames, ok := x.nodes[id]
	if !ok || len(frames) == 0 {
		return Match{}, false
	}
	m := Match{NodeID: id, Score: math.Inf(-1)}
	for _, f := range frames {
		if s := f.dot(q); s > m.Score {
			m.Score, m.FrameMs = s, f.ms
		}
	}
	return m, true
}

// FrameScore is one sampled frame's score for a query vector.
type FrameScore struct {
	Ms    int64
	Score float64
}

// FrameScores scores every frame of one node against a query vector, in
// time order. A node without vectors of its own scores as its best master
// (the one with the highest-scoring frame, as Search resolves a proxy).
// An unknown node returns nil. Only timestamps and scores leave the index.
func (x *Index) FrameScores(model string, id int64, vec []float32, masters []int64) ([]FrameScore, error) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if model != x.model {
		return nil, fmt.Errorf("%w: index %q, query %q", ErrModel, x.model, model)
	}
	if len(x.nodes) == 0 {
		return nil, nil
	}
	if len(vec) != x.dim {
		return nil, fmt.Errorf("%w: index %d, query %d", ErrDimension, x.dim, len(vec))
	}
	frames := x.nodes[id]
	if len(frames) == 0 {
		var bestScore float64
		for _, master := range masters {
			mf := x.nodes[master]
			if len(mf) == 0 {
				continue
			}
			if m, _ := x.best(master, vec); frames == nil || m.Score > bestScore {
				frames, bestScore = mf, m.Score
			}
		}
	}
	if len(frames) == 0 {
		return nil, nil
	}
	out := make([]FrameScore, len(frames))
	for i, f := range frames {
		out[i] = FrameScore{Ms: f.ms, Score: f.dot(vec)}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ms < out[j].Ms })
	return out, nil
}

// Query scores a text vector against the index.
type Query struct {
	Model string
	Vec   []float32
	// IDs restricts scoring to these nodes; nil scores every indexed node
	// and every proxy of one.
	IDs []int64
	// Masters maps a proxy to its masters: a proxy has no vectors of its
	// own and scores as its best master (FrameMs is the master's).
	Masters map[int64][]int64
	// MinScore drops weaker matches; Max caps the result (0 = no cap).
	MinScore float64
	Max      int
}

// Search returns the matches of q at or above MinScore, best first (ties
// by id descending), at most Max of them.
func (x *Index) Search(q Query) ([]Match, error) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if q.Model != x.model {
		return nil, fmt.Errorf("%w: index %q, query %q", ErrModel, x.model, q.Model)
	}
	if len(x.nodes) == 0 {
		return nil, nil
	}
	if len(q.Vec) != x.dim {
		return nil, fmt.Errorf("%w: index %d, query %d", ErrDimension, x.dim, len(q.Vec))
	}
	score := func(id int64) (Match, bool) {
		if m, ok := x.best(id, q.Vec); ok {
			return m, true
		}
		var out Match
		found := false
		for _, master := range q.Masters[id] {
			if m, ok := x.best(master, q.Vec); ok && (!found || m.Score > out.Score) {
				out, found = m, true
			}
		}
		out.NodeID = id
		return out, found
	}
	var out []Match
	keep := func(id int64) {
		if m, ok := score(id); ok && m.Score >= q.MinScore {
			out = append(out, m)
		}
	}
	if q.IDs != nil {
		for _, id := range q.IDs {
			keep(id)
		}
	} else {
		for id := range x.nodes {
			keep(id)
		}
		for id := range q.Masters {
			if _, indexed := x.nodes[id]; !indexed {
				keep(id)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].NodeID > out[j].NodeID
	})
	if q.Max > 0 && len(out) > q.Max {
		out = out[:q.Max]
	}
	return out, nil
}

// ErrNoVectors is returned by Similar when the source node (and, for a
// proxy, every one of its masters) has no frame vectors in the index.
var ErrNoVectors = errors.New("smartsearch: source has no frame vectors")

// SimilarQuery scores a node already in the index against the index:
// image-to-image similarity, where Query is text-to-image.
type SimilarQuery struct {
	Model string
	// Source is the node to compare against. Its own frames are used when
	// it has any; otherwise (a proxy) the frames of its masters.
	Source int64
	// IDs are the candidates; nil scores every indexed node and every
	// proxy of one.
	IDs []int64
	// Masters maps a proxy to its masters, as in Query: a candidate proxy
	// scores as its best master.
	Masters map[int64][]int64
	// Exclude drops these candidates (the source, its proxy family, and
	// any frame-set parent).
	Exclude map[int64]bool
	// Max caps the result (0 = no cap).
	Max int
}

// Similar returns the candidates most like q.Source, best first (ties by
// id ascending). A candidate's score is the best cosine over every pair of
// a source frame and one of its frames; FrameMs is the candidate's frame of
// that pair. It returns ErrNoVectors when the source has no frames.
//
// The read lock is held only to snapshot the frame slices (Set replaces a
// node's slice and never mutates one); the source x candidate scoring,
// which costs up to frames-per-clip times a text query, runs without it so
// the worker's Set and other queries are not held up behind it.
func (x *Index) Similar(q SimilarQuery) ([]Match, error) {
	src, ids, frames, err := x.similarSnapshot(q)
	if err != nil {
		return nil, err
	}
	bestOf := func(id int64) (Match, bool) {
		fs := frames[id]
		if len(fs) == 0 {
			return Match{}, false
		}
		m := Match{NodeID: id, Score: math.Inf(-1)}
		for _, f := range fs {
			for _, s := range src {
				if v := f.dotQ(s); v > m.Score {
					m.Score, m.FrameMs, m.SourceMs = v, f.ms, s.ms
				}
			}
		}
		return m, true
	}
	top := matchTop{max: q.Max}
	for _, id := range ids {
		if q.Exclude[id] {
			continue
		}
		if m, ok := bestOf(id); ok {
			top.add(m)
			continue
		}
		// A proxy has no vectors of its own and scores as its best master.
		var best Match
		found := false
		for _, master := range q.Masters[id] {
			if m, ok := bestOf(master); ok && (!found || m.Score > best.Score) {
				best, found = m, true
			}
		}
		if found {
			best.NodeID = id
			top.add(best)
		}
	}
	return top.sorted(), nil
}

// matchRanksBefore orders matches best first: higher score, then lower id.
func matchRanksBefore(a, b Match) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.NodeID < b.NodeID
}

// matchTop keeps the best max matches seen (every match when max is 0) as
// a heap whose root is the worst kept one, so Similar holds O(limit)
// matches rather than one per candidate.
type matchTop struct {
	max int
	h   matchHeap
}

func (t *matchTop) add(m Match) {
	if t.max <= 0 || len(t.h) < t.max {
		heap.Push(&t.h, m)
		return
	}
	if matchRanksBefore(m, t.h[0]) {
		t.h[0] = m
		heap.Fix(&t.h, 0)
	}
}

// sorted returns the kept matches best first.
func (t *matchTop) sorted() []Match {
	out := []Match(t.h)
	sort.Slice(out, func(i, j int) bool { return matchRanksBefore(out[i], out[j]) })
	return out
}

// matchHeap is a heap with the worst-ranked match at the root.
type matchHeap []Match

func (h matchHeap) Len() int           { return len(h) }
func (h matchHeap) Less(i, j int) bool { return matchRanksBefore(h[j], h[i]) }
func (h matchHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *matchHeap) Push(x any)        { *h = append(*h, x.(Match)) }
func (h *matchHeap) Pop() any {
	old := *h
	m := old[len(old)-1]
	*h = old[:len(old)-1]
	return m
}

// similarSnapshot resolves, under the read lock, the source's frames, the
// candidate ids and the frame slices of every candidate not in q.Exclude
// and of every such candidate's masters; Similar skips q.Exclude itself.
func (x *Index) similarSnapshot(q SimilarQuery) (src []qframe, ids []int64, frames map[int64][]qframe, err error) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if q.Model != x.model {
		return nil, nil, nil, fmt.Errorf("%w: index %q, query %q", ErrModel, x.model, q.Model)
	}
	src = x.nodes[q.Source]
	if len(src) == 0 {
		for _, master := range q.Masters[q.Source] {
			src = append(src, x.nodes[master]...)
		}
	}
	if len(src) == 0 {
		return nil, nil, nil, ErrNoVectors
	}
	if q.IDs != nil {
		ids = q.IDs
	} else {
		ids = make([]int64, 0, len(x.nodes)+len(q.Masters))
		for id := range x.nodes {
			ids = append(ids, id)
		}
		for id := range q.Masters {
			if _, indexed := x.nodes[id]; !indexed {
				ids = append(ids, id)
			}
		}
	}
	frames = make(map[int64][]qframe, len(ids))
	for _, id := range ids {
		if q.Exclude[id] {
			continue
		}
		if fs, ok := x.nodes[id]; ok {
			frames[id] = fs
			continue
		}
		for _, master := range q.Masters[id] {
			if fs, ok := x.nodes[master]; ok {
				frames[master] = fs
			}
		}
	}
	return src, ids, frames, nil
}

// dotQ is the dot product of two quantised frames of the same dimension.
func (f qframe) dotQ(o qframe) float64 {
	var sum int32
	for i, v := range f.q {
		sum += int32(v) * int32(o.q[i])
	}
	return float64(sum) * float64(f.scale) * float64(o.scale)
}

// EncodeVec packs v as little-endian float32, the node_clip_frames BLOB.
func EncodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// DecodeVec unpacks an EncodeVec-d vector.
func DecodeVec(b []byte) ([]float32, error) {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil, fmt.Errorf("smartsearch: malformed embedding blob of %d bytes", len(b))
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v, nil
}
