package faces

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func (e *env) frameEdge(first, frame int64) sqlcgen.MediaEdge {
	e.t.Helper()
	var edge sqlcgen.MediaEdge
	e.tx(func(q *sqlcgen.Queries) (err error) {
		edge, err = q.UpsertMediaEdge(context.Background(), sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID: first, TargetNodeID: frame, RelationshipType: "FRAME_OF",
			Confidence: 1, Tier: 1, Resolver: "frame_set", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	return edge
}

func (e *env) pass(w *Worker) Stats {
	e.t.Helper()
	stats, err := w.Run(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return stats
}

func (e *env) faces(node int64) []sqlcgen.ListFaceAppearancesForNodeRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListFaceAppearancesForNode(context.Background(), node)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func TestWorkerSkipsWholeFrameSet(t *testing.T) {
	e := newEnv(t)
	var set []int64
	for range 5 {
		id, _ := e.node(".jpg", e.locID, []int{1})
		set = append(set, id)
	}
	photo, _ := e.node(".jpg", e.locID, []int{2})
	for _, id := range set[1:] {
		e.frameEdge(set[0], id)
	}
	if stats := e.pass(e.worker()); stats.Done != 1 {
		t.Fatalf("stats = %+v, want only the photo", stats)
	}
	for _, id := range set {
		if n := len(e.faces(id)); n != 0 {
			t.Errorf("set member %d has %d faces", id, n)
		}
	}
	if len(e.faces(photo)) != 1 {
		t.Error("normal photo not scanned")
	}
}

func TestWorkerRemovesFacesOfLateFrameSet(t *testing.T) {
	e := newEnv(t)
	first, _ := e.node(".jpg", e.locID, []int{1})
	frame, _ := e.node(".jpg", e.locID, []int{2})
	named, _ := e.node(".jpg", e.locID, []int{3, 4})
	w := e.worker()
	e.pass(w)

	// A person names one of the two faces on the last frame.
	keep := e.faces(named)[0]
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(context.Background(), q, keep.ClusterID.Int64, "Alex")
		return err
	})

	e.frameEdge(first, frame)
	edge := e.frameEdge(first, named)
	e.pass(w)

	for _, id := range []int64{first, frame} {
		if n := len(e.faces(id)); n != 0 {
			t.Errorf("node %d keeps %d automatic faces", id, n)
		}
	}
	got := e.faces(named)
	if len(got) != 1 || got[0].ID != keep.ID {
		t.Fatalf("faces on the named frame = %+v, want only the named one", got)
	}
	states, err := e.db.Reader.CountFaceScanStates(context.Background())
	if err != nil || len(states) != 0 {
		t.Errorf("scan states = %+v, %v; want none", states, err)
	}

	// Rejected from the set: a normal photo again on the next pass.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
		return err
	})
	if stats := e.pass(w); stats.Done != 1 {
		t.Fatalf("stats after reject = %+v", stats)
	}
	// The first frame is still in the set through the other frame.
	if len(e.faces(first)) != 0 {
		t.Error("first frame scanned")
	}
	// The named face survives the rescan, and its twin is not added again.
	after := e.faces(named)
	if len(after) != 2 || after[0].ID != keep.ID {
		t.Fatalf("faces after the rescan = %+v, want the named one and the other person", after)
	}
}

func TestWorkerKeepsRejectedFaceOnLateFrameSet(t *testing.T) {
	e := newEnv(t)
	first, _ := e.node(".jpg", e.locID, []int{1})
	frame, _ := e.node(".jpg", e.locID, []int{1})
	w := e.worker()
	e.pass(w)
	face := e.faces(frame)[0]
	e.tx(func(q *sqlcgen.Queries) error {
		if _, err := NameClusterTx(context.Background(), q, face.ClusterID.Int64, "Alex"); err != nil {
			return err
		}
		_, err := RejectTx(context.Background(), q, face.ID)
		return err
	})
	e.frameEdge(first, frame)
	e.pass(w)
	if got := e.faces(frame); len(got) != 1 || got[0].ID != face.ID {
		t.Fatalf("faces = %+v, want the face a person said is not them", got)
	}
}

// The resolver retires a frame edge by deactivating it, leaving its
// review_state AUTO_ACCEPTED: that must end the exclusion just as a rejection does.
func TestWorkerRescansFramesOfRetiredEdge(t *testing.T) {
	e := newEnv(t)
	first, _ := e.node(".jpg", e.locID, []int{1})
	frame, _ := e.node(".jpg", e.locID, []int{2})
	edge := e.frameEdge(first, frame)
	w := e.worker()
	if stats := e.pass(w); stats.Done != 0 {
		t.Fatalf("stats in the set = %+v", stats)
	}

	e.tx(func(q *sqlcgen.Queries) error {
		return q.DeactivateFrameEdge(context.Background(), edge.ID)
	})
	if stats := e.pass(w); stats.Done != 2 || len(e.faces(frame)) != 1 {
		t.Fatalf("stats after retiring = %+v, faces = %d; want both rescanned", stats, len(e.faces(frame)))
	}

	e.frameEdge(first, frame)
	e.pass(w)
	for _, id := range []int64{first, frame} {
		if n := len(e.faces(id)); n != 0 {
			t.Errorf("node %d keeps %d faces once back in the set", id, n)
		}
	}
}
