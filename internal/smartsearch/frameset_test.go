package smartsearch

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func (e *env) stills(n int) []int64 {
	e.t.Helper()
	ids := make([]int64, n)
	for i := range ids {
		path := filepath.Join(e.root, "archive", fmt.Sprintf("still%d.png", e.n+1))
		writePNG(e.t, path)
		ids[i] = e.node(path, e.locID)
	}
	return ids
}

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

func TestWorkerKeepsOneEntryPerFrameSet(t *testing.T) {
	e := newEnv(t)
	set := e.stills(5)
	photo := e.stills(1)[0]
	for _, id := range set[1:] {
		e.frameEdge(set[0], id)
	}
	if stats := e.pass(e.worker()); stats.Done != 2 {
		t.Fatalf("stats = %+v, want the photo and the first frame", stats)
	}
	states := e.states()
	_, hasFirst := states[set[0]]
	_, hasPhoto := states[photo]
	if len(states) != 2 || !hasFirst || !hasPhoto {
		t.Fatalf("states = %+v", states)
	}
}

func TestWorkerRemovesVectorsOfLateFrameSet(t *testing.T) {
	e := newEnv(t)
	ids := e.stills(3)
	w := e.worker()
	e.pass(w)
	if !e.idx.Has(ids[1]) {
		t.Fatal("precondition: frame indexed")
	}

	e.frameEdge(ids[0], ids[1])
	edge := e.frameEdge(ids[0], ids[2])
	e.pass(w)
	if !e.idx.Has(ids[0]) {
		t.Error("first frame left the index")
	}
	states := e.states()
	for _, id := range ids[1:] {
		rows, err := e.db.Reader.ListNodeMetadata(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := states[id]; ok || e.idx.Has(id) || len(rows) != 0 {
			t.Errorf("frame %d keeps its scan: metadata %+v", id, rows)
		}
	}
	frames, err := e.db.Reader.ListClipFrames(context.Background(), e.config().Model)
	if err != nil || len(frames) != 1 {
		t.Errorf("stored vectors = %d, %v; want the first frame's", len(frames), err)
	}

	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
		return err
	})
	if stats := e.pass(w); stats.Done != 1 || !e.idx.Has(ids[2]) {
		t.Fatalf("rejected frame not rescanned: %+v", stats)
	}
}

// GET /assets/{id}/enrichment reads this; it mirrors the candidate queries.
func TestFrameSetEnrichmentApplicability(t *testing.T) {
	e := newEnv(t)
	ids := e.stills(2)
	e.frameEdge(ids[0], ids[1])
	for i, want := range []struct{ faces, ocr, clip int64 }{{0, 0, 1}, {0, 0, 0}} {
		got, err := e.db.Reader.GetEnrichmentApplicability(context.Background(), sqlcgen.GetEnrichmentApplicabilityParams{
			TranscribeExts: "[]", OcrExts: `["png"]`, NodeID: ids[i],
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Faces != want.faces || got.Ocr != want.ocr || got.Clip != want.clip {
			t.Errorf("node %d: faces %d ocr %d clip %d, want %+v", i, got.Faces, got.Ocr, got.Clip, want)
		}
	}
}
