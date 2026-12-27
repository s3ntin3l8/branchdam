package faces

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// seen is the face of the named person in these tests: Anna's own.
func seen(ms int64) Track { return trackAt(axis(0), ms) }

// weak is a face only the clip rule can connect with Anna: similarity sim to
// her, and hardly any to the other weak faces.
func weak(dir int, sim float64, ms int64) Track { return trackAt(near(0, dir, sim), ms) }

// noEmptyUnnamed asserts no unnamed cluster is left without a face.
func (e *env) noEmptyUnnamed() {
	e.t.Helper()
	ctx := context.Background()
	clusters, err := e.db.Reader.ListFaceClusters(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, c := range clusters {
		rows, err := e.db.Reader.ListFaceAppearanceIDsForCluster(ctx, sql.NullInt64{Int64: c.ID, Valid: true})
		if err != nil {
			e.t.Fatal(err)
		}
		if !c.PersonName.Valid && len(rows) == 0 {
			e.t.Fatalf("empty unnamed cluster %d left", c.ID)
		}
	}
}

// proposed asserts face i of node is a proposal for Anna at sim.
func (s *sameFrame) proposed(node int64, i int, sim float64) {
	s.t.Helper()
	a := s.appearances(node)[i]
	if a.State != StateNeedsReview || a.ClusterID.Int64 != s.anna || a.AssignedBy.Valid || math.Abs(a.Similarity-sim) > 1e-6 {
		s.t.Fatalf("face %d = %+v, want a proposal for %d at %v", i, a, s.anna, sim)
	}
}

// unproposed asserts face i of node is still unnamed, outside Anna.
func (s *sameFrame) unproposed(node int64, i int) {
	s.t.Helper()
	a := s.appearances(node)[i]
	if a.State != StateUnnamed || a.ClusterID.Int64 == s.anna {
		s.t.Fatalf("face %d = %+v, want unnamed", i, a)
	}
}

// named stores tracks on a new node without matching them (each its own
// unnamed person) and moves the first one to Anna.
func (s *sameFrame) named(tracks ...Track) int64 {
	s.t.Helper()
	node := s.unnamed(tracks...)
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := MoveTx(context.Background(), q, s.appearances(node)[0].ID, s.anna)
		return err
	})
	return node
}

func TestClipRuleScanProposes(t *testing.T) {
	for _, reversed := range []bool{false, true} {
		s := newSameFrame(t)
		tracks := []Track{seen(1000), weak(1, 0.4, 5000)}
		if reversed {
			slices.Reverse(tracks)
		}
		// Faces are listed by time, whatever the track order.
		node := s.rescanNew(tracks...)
		s.proposed(node, 1, 0.4)
		if a := s.appearances(node)[0]; a.State != StateAssigned {
			t.Fatalf("reversed=%v: %+v", reversed, a)
		}
		s.noEmptyUnnamed()
	}
}

func TestClipRuleNoProposal(t *testing.T) {
	ctx := context.Background()
	hide := func(s *sameFrame) {
		s.tx(func(q *sqlcgen.Queries) error { _, err := SetHiddenTx(ctx, q, s.anna, true); return err })
	}
	for name, tc := range map[string]struct {
		tracks []Track
		setup  func(*sameFrame)
	}{
		"below the floor":      {tracks: []Track{seen(1000), weak(1, 0.34, 5000)}},
		"same frame":           {tracks: []Track{seen(1000), weak(1, 0.4, 1000)}},
		"proposed in frame":    {tracks: []Track{seen(1000), weak(1, 0.5, 5000), weak(2, 0.4, 5000)}},
		"no times":             {tracks: []Track{seen(1000), {Sum: near(0, 1, 0.4), Frames: 1, BestMs: 5000, FirstMs: 5000}}},
		"person without times": {tracks: []Track{{Sum: axis(0), Frames: 1, BestMs: 1000, FirstMs: 1000}, weak(1, 0.4, 5000)}},
		"hidden":               {tracks: []Track{seen(1000), weak(1, 0.4, 5000)}, setup: hide},
		"only in another clip": {tracks: []Track{weak(1, 0.4, 5000)}},
	} {
		t.Run(name, func(t *testing.T) {
			// Through a scan.
			s := newSameFrame(t)
			if tc.setup != nil {
				tc.setup(s)
			}
			node := s.rescanNew(tc.tracks...)
			s.unproposed(node, len(tc.tracks)-1)
			s.noEmptyUnnamed()
			if name == "proposed in frame" || name == "person without times" {
				return // needs the normal pass of a scan
			}
			// Through a re-match of stored faces.
			s = newSameFrame(t)
			if len(tc.tracks) == 1 {
				node = s.unnamed(tc.tracks...)
			} else {
				node = s.named(tc.tracks...)
			}
			if tc.setup != nil {
				tc.setup(s)
			}
			if res := s.rematch([]int64{s.anna}); res.Proposed != 0 || res.Assigned != 0 {
				t.Fatalf("result = %+v, want nothing", res)
			}
			s.unproposed(node, len(tc.tracks)-1)
			s.noEmptyUnnamed()
		})
	}
}

func TestClipRuleKeepsRejection(t *testing.T) {
	ctx := context.Background()
	s := newSameFrame(t)
	tracks := []Track{seen(1000), weak(1, 0.4, 5000)}
	node := s.rescanNew(tracks...)
	s.tx(func(q *sqlcgen.Queries) error {
		_, err := RejectTx(ctx, q, s.appearances(node)[1].ID)
		return err
	})
	if res := s.rematch(nil); res.Proposed != 0 {
		t.Fatalf("result = %+v, want nothing", res)
	}
	s.unproposed(node, 1)
	// Nor on a rescan, which carries the rejection over.
	s.rescanNode(node, tracks...)
	s.unproposed(node, 1)
}

// A cluster with faces of another asset is somebody known: it is not pulled
// apart, by a scan or by a re-match.
func TestClipRuleLeavesClustersOfOtherAssets(t *testing.T) {
	s := newSameFrame(t)
	other := s.unnamed(weak(1, 0.4, 0))
	node := s.rescanNew(seen(1000), weak(1, 0.4, 5000))
	s.unproposed(node, 1)
	if got, want := s.clusterOf(node, 1), s.clusterOf(other, 0); got != want {
		t.Fatalf("face in cluster %d, want %d", got, want)
	}
	if res := s.rematch(nil); res.Proposed != 0 {
		t.Fatalf("result = %+v, want nothing", res)
	}
	s.unproposed(node, 1)
}

func TestClipRuleOnePerFrame(t *testing.T) {
	for _, rematch := range []bool{false, true} {
		for _, reversed := range []bool{false, true} {
			s := newSameFrame(t)
			tracks := []Track{weak(1, 0.38, 5000), weak(2, 0.42, 5000)}
			if reversed {
				slices.Reverse(tracks)
			}
			better := 1
			if reversed {
				better = 0
			}
			var node int64
			if rematch {
				node = s.named(append([]Track{seen(1000)}, tracks...)...)
				if res := s.rematch([]int64{s.anna}); res.Proposed != 1 || res.Assigned != 0 || res.RemovedClusters != 1 {
					t.Fatalf("result = %+v, want 1 proposed", res)
				}
				if res := s.rematch(nil); res != (RematchResult{}) {
					t.Fatalf("second result = %+v, want nothing", res)
				}
			} else {
				node = s.rescanNew(append([]Track{seen(1000)}, tracks...)...)
			}
			s.proposed(node, 1+better, 0.42)
			s.unproposed(node, 2-better)
			s.noEmptyUnnamed()
		}
	}
}

// The track that created a new cluster leaves it while a later one stays: the
// worker's snapshot still equals a fresh load (checked by rescanNew).
func TestClipRuleCreatorLeavesSharedNewCluster(t *testing.T) {
	s := newSameFrame(t)
	stays := Zero()
	stays[0], stays[1], stays[3] = 0.1, 0.8, float32(math.Sqrt(1-0.01-0.64))
	node := s.rescanNew(weak(1, 0.4, 1000), trackAt(axis(7), 2000), trackAt(stays, 3000), seen(4000))
	s.proposed(node, 0, 0.4)
	s.unproposed(node, 2)
	if s.clusterOf(node, 2) >= s.clusterOf(node, 1) {
		t.Fatal("fixture: the shared cluster should be the older one")
	}
	s.noEmptyUnnamed()
}
