package faces

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// trackAt is a track of emb seen at the given sampled times.
func trackAt(emb Vec, ms ...int64) Track {
	t := Track{Sum: emb, Frames: len(ms), BestScore: 0.9, BestMs: ms[0], FirstMs: ms[0], LastMs: ms[len(ms)-1]}
	for _, m := range ms {
		t.Sightings = append(t.Sightings, Sighting{Ms: m, Score: 0.9})
	}
	return t
}

// sameFrame is an env with one named person, Anna (the face axis(0)).
type sameFrame struct {
	*env
	w    *Worker
	anna int64
}

func newSameFrame(t *testing.T) *sameFrame {
	t.Helper()
	s := &sameFrame{env: newEnv(t)}
	s.w = s.worker()
	seed := s.rescanNew(trackAt(axis(0), 0))
	s.anna = s.clusterOf(seed, 0)
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(context.Background(), q, s.anna, "Anna")
		return err
	})
	return s
}

func (s *sameFrame) rescanNew(tracks ...Track) int64 {
	s.t.Helper()
	id, _ := s.node(".mp4", s.locID)
	s.rescanNode(id, tracks...)
	return id
}

// rescanNode rescans with the long-lived worker, then checks the stored sums
// and that the worker's snapshot equals a fresh load.
func (s *sameFrame) rescanNode(id int64, tracks ...Track) {
	s.t.Helper()
	s.tx(func(q *sqlcgen.Queries) error {
		_, _, err := s.w.RescanTx(context.Background(), q, id, tracks, s.cfg.Model, s.cfg.AutoAssign)
		return err
	})
	s.checkSums()
	s.checkSnapshot()
}

func (s *sameFrame) checkSnapshot() {
	s.t.Helper()
	if s.w.snap == nil || s.w.snap.gen != clusterGen.Load() {
		return // reloaded before its next use
	}
	s.tx(func(q *sqlcgen.Queries) error {
		fresh, err := loadClusterSnapshot(context.Background(), q, s.w.snap.gen)
		if err != nil {
			return err
		}
		if len(fresh.clusters) != len(s.w.snap.clusters) {
			s.t.Fatalf("snapshot has %d clusters, fresh %d", len(s.w.snap.clusters), len(fresh.clusters))
		}
		for i, f := range fresh.clusters {
			got := s.w.snap.clusters[i]
			if got.cluster.ID != f.cluster.ID || got.cluster.N != f.cluster.N || !slices.Equal(got.meta, f.meta) {
				s.t.Fatalf("snapshot cluster %+v %+v, fresh %+v %+v", got.cluster.ID, got.meta, f.cluster.ID, f.meta)
			}
			for k := range f.cluster.Members {
				if !slices.Equal(got.cluster.Members[k], f.cluster.Members[k]) {
					s.t.Fatalf("snapshot cluster %d member %d differs", f.cluster.ID, k)
				}
			}
		}
		return nil
	})
}

// check asserts that face i of node is Anna's in the given state.
func (s *sameFrame) check(node int64, states ...string) {
	s.t.Helper()
	got := s.appearances(node)
	if len(got) != len(states) {
		s.t.Fatalf("node %d has %d faces, want %d: %+v", node, len(got), len(states), got)
	}
	for i, a := range got {
		if a.State != states[i] || a.ClusterID.Int64 != s.anna {
			s.t.Fatalf("node %d face %d = %s in %d, want %s in %d", node, i, a.State, a.ClusterID.Int64, states[i], s.anna)
		}
	}
}

func TestSameFrameScanAssignsOnlyTheBestMatch(t *testing.T) {
	better, worse := near(0, 1, 0.9), near(0, 2, 0.8)
	s := newSameFrame(t)
	s.check(s.rescanNew(trackAt(better, 5000), trackAt(worse, 5000)), StateAssigned, StateNeedsReview)
	s = newSameFrame(t)
	s.check(s.rescanNew(trackAt(worse, 5000), trackAt(better, 5000)), StateNeedsReview, StateAssigned)
	// A tie goes to the earlier track.
	s = newSameFrame(t)
	s.check(s.rescanNew(trackAt(better, 5000), trackAt(better, 5000)), StateAssigned, StateNeedsReview)
}

func TestSameFrameScanAssignsTracksWithoutSharedTime(t *testing.T) {
	s := newSameFrame(t)
	s.check(s.rescanNew(trackAt(near(0, 1, 0.9), 5000, 15000), trackAt(near(0, 2, 0.8), 25000)), StateAssigned, StateAssigned)
}

func TestSameFrameRescanKeepsUserFace(t *testing.T) {
	ctx := context.Background()
	s := newSameFrame(t)
	mine, other := near(0, 1, 0.8), near(0, 2, 0.95)
	node := s.rescanNew(trackAt(mine, 5000))
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := MoveTx(ctx, q, s.appearances(node)[0].ID, s.anna)
		return err
	})
	s.rescanNode(node, trackAt(other, 5000), trackAt(mine, 5000))
	s.check(node, StateNeedsReview, StateAssigned)
	if by := s.appearances(node)[1].AssignedBy.String; by != "user" {
		t.Fatalf("assigned by %q, want user", by)
	}
}

func TestSameFrameRescanCarriesUserFaces(t *testing.T) {
	ctx := context.Background()
	s := newSameFrame(t)
	first, second := near(0, 1, 0.9), near(0, 2, 0.8)

	// A confirmed mirror: two faces of one frame, both Anna by a person.
	mirror := s.rescanNew(trackAt(first, 5000), trackAt(second, 5000))
	s.tx(func(q *sqlcgen.Queries) error {
		for _, a := range s.appearances(mirror) {
			if _, err := MoveTx(ctx, q, a.ID, s.anna); err != nil {
				return err
			}
		}
		return nil
	})
	s.rescanNode(mirror, trackAt(first, 5000), trackAt(second, 5000))
	s.check(mirror, StateAssigned, StateAssigned)
	for _, a := range s.appearances(mirror) {
		if a.AssignedBy.String != "user" {
			t.Fatalf("mirror face = %+v, want assigned by user", a)
		}
	}

	// One user face goes to only one of two new tracks of its frame, the
	// most similar, whatever their order.
	node := s.rescanNew(trackAt(first, 5000))
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := MoveTx(ctx, q, s.appearances(node)[0].ID, s.anna)
		return err
	})
	s.rescanNode(node, trackAt(second, 5000), trackAt(first, 5000))
	s.check(node, StateNeedsReview, StateAssigned)
	if by := s.appearances(node)[1].AssignedBy.String; by != "user" {
		t.Fatalf("assigned by %q, want user", by)
	}
}

func TestSameFrameKeptFaceOfFrameSetCounts(t *testing.T) {
	ctx := context.Background()
	s := newSameFrame(t)
	first, _ := s.node(".jpg", s.locID)
	node, _ := s.node(".jpg", s.locID)
	mine := near(0, 1, 0.8)
	s.rescanNode(node, trackAt(mine, 0))
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := MoveTx(ctx, q, s.appearances(node)[0].ID, s.anna)
		return err
	})
	s.frameEdge(first, node)
	s.rescanNode(node, trackAt(mine, 0), trackAt(near(0, 2, 0.95), 0))
	s.check(node, StateAssigned, StateNeedsReview)
}

// Two faces that only reach the threshold once a third face of the scan was
// added: the more similar one still keeps the name, whatever the order.
func TestSameFrameScanOrderWithLateMatches(t *testing.T) {
	blend := func(parts map[int]float32) Vec {
		v := Zero()
		for i, x := range parts {
			v[i] = x
		}
		return v.Normalize()
	}
	sure := blend(map[int]float32{0: 0.7, 1: 0.714})
	hi := blend(map[int]float32{0: 0.55, 1: 0.6, 2: 0.58})
	lo := blend(map[int]float32{0: 0.5, 1: 0.5, 3: 0.707})
	for _, v := range []Vec{hi, lo} {
		if v.Dot(axis(0)) >= 0.6 {
			t.Fatal("fixture: matches before the sure face was added")
		}
	}
	s := newSameFrame(t)
	s.check(s.rescanNew(trackAt(sure, 1000), trackAt(lo, 5000), trackAt(hi, 5000)), StateAssigned, StateNeedsReview, StateAssigned)
	s = newSameFrame(t)
	s.check(s.rescanNew(trackAt(sure, 1000), trackAt(hi, 5000), trackAt(lo, 5000)), StateAssigned, StateAssigned, StateNeedsReview)
}

// A track that loses its best old face to another one of its frame is not
// handed to a different person's user face.
func TestSameFrameRescanDoesNotCarryToAnotherPerson(t *testing.T) {
	ctx := context.Background()
	s := newSameFrame(t)
	anna, bob := near(0, 1, 0.9), near(0, 2, 0.8)
	node := s.rescanNew(trackAt(anna, 5000), trackAt(bob, 20000))
	var bobID int64
	s.tx(func(q *sqlcgen.Queries) (err error) {
		if _, err := MoveTx(ctx, q, s.appearances(node)[0].ID, s.anna); err != nil {
			return err
		}
		bobID, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName: sql.NullString{String: "Bob", Valid: true}, EmbeddingSum: Zero().Encode(),
		})
		if err != nil {
			return err
		}
		_, err = MoveTx(ctx, q, s.appearances(node)[1].ID, bobID)
		return err
	})
	s.rescanNode(node, trackAt(anna, 5000), trackAt(anna, 5000))
	got := s.appearances(node)
	s.check(node, StateAssigned, StateNeedsReview)
	if got[0].AssignedBy.String != "user" {
		t.Fatalf("faces = %+v", got)
	}
}

// unnamed stores tracks on a new node as faces of new unnamed people.
func (s *sameFrame) unnamed(tracks ...Track) int64 {
	s.t.Helper()
	id, _ := s.node(".mp4", s.locID)
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := saveTracksTx(context.Background(), q, id, tracks, s.cfg.Model, s.cfg.AutoAssign, nil, nil)
		return err
	})
	s.checkSums()
	return id
}

func (s *sameFrame) rematch(personIDs []int64) RematchResult {
	s.t.Helper()
	var res RematchResult
	s.tx(func(q *sqlcgen.Queries) (err error) {
		res, err = RematchTx(context.Background(), q, personIDs, s.cfg.AutoAssign)
		return err
	})
	s.checkSums()
	return res
}

func TestSameFrameRematchAssignsTheMoreSimilar(t *testing.T) {
	s := newSameFrame(t)
	// The less similar face is stored first.
	node := s.unnamed(trackAt(near(0, 1, 0.7), 5000), trackAt(near(0, 2, 0.9), 5000))
	apart := s.unnamed(trackAt(near(0, 3, 0.7), 5000), trackAt(near(0, 4, 0.9), 15000))
	res := s.rematch([]int64{s.anna})
	if res.Assigned != 3 || res.Proposed != 1 {
		t.Fatalf("result = %+v, want 3 assigned, 1 proposed", res)
	}
	s.check(node, StateNeedsReview, StateAssigned)
	s.check(apart, StateAssigned, StateAssigned)
}

func TestSameFrameRematchProposesBesideAssignedFace(t *testing.T) {
	s := newSameFrame(t)
	node := s.rescanNew(trackAt(near(0, 1, 0.8), 5000))
	s.tx(func(q *sqlcgen.Queries) error {
		c, err := q.InsertFaceCluster(context.Background(), sqlcgen.InsertFaceClusterParams{EmbeddingSum: Zero().Encode()})
		if err != nil {
			return err
		}
		emb := near(0, 2, 0.95)
		if _, err := q.InsertFaceAppearance(context.Background(), sqlcgen.InsertFaceAppearanceParams{
			NodeID: node, ClusterID: sql.NullInt64{Int64: c, Valid: true}, Embedding: emb.Encode(),
			BestFrameMs: 5000, FirstMs: 5000, Frames: 1, State: StateUnnamed, Model: s.cfg.Model,
		}); err != nil {
			return err
		}
		return adjustCluster(context.Background(), q, c, emb, +1)
	})
	if res := s.rematch([]int64{s.anna}); res.Assigned != 0 || res.Proposed != 1 {
		t.Fatalf("result = %+v, want 1 proposed", res)
	}
	s.check(node, StateAssigned, StateNeedsReview)
}
