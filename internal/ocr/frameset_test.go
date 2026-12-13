package ocr

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func (e *ocrEnv) stills(n int) []int64 {
	e.t.Helper()
	ids := make([]int64, n)
	for i := range ids {
		path := filepath.Join(e.root, "archive", fmt.Sprintf("still%d.jpg", e.n+1))
		e.write(path)
		ids[i] = e.node(path, 0)
	}
	return ids
}

func (e *ocrEnv) frameEdge(first, frame int64) sqlcgen.MediaEdge {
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

func (e *ocrEnv) pass(w *Worker) Stats {
	e.t.Helper()
	stats, err := w.Run(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return stats
}

func TestWorkerSkipsWholeFrameSet(t *testing.T) {
	e := newOcrEnv(t)
	set := e.stills(5)
	photo := e.stills(1)[0]
	for _, id := range set[1:] {
		e.frameEdge(set[0], id)
	}
	if stats := e.pass(e.worker(e.frames)); stats.Done != 1 {
		t.Fatalf("stats = %+v, want only the photo", stats)
	}
	scans := e.scans()
	if _, ok := scans[photo]; !ok || len(scans) != 1 {
		t.Fatalf("scans = %+v, want only the photo", scans)
	}
}

func TestWorkerRemovesTextOfLateFrameSet(t *testing.T) {
	e := newOcrEnv(t)
	ids := e.stills(3)
	w := e.worker(e.frames)
	e.pass(w)
	metadata := func(id int64) int {
		rows, err := e.db.Reader.ListNodeMetadata(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	if len(e.lines(ids[1])) == 0 || metadata(ids[1]) == 0 {
		t.Fatal("precondition: lines and slate proposal expected")
	}

	e.frameEdge(ids[0], ids[1])
	edge := e.frameEdge(ids[0], ids[2])
	e.pass(w)
	for _, id := range ids {
		if len(e.lines(id)) != 0 || metadata(id) != 0 {
			t.Errorf("node %d keeps lines or slate proposal", id)
		}
	}
	if scans := e.scans(); len(scans) != 0 {
		t.Errorf("scans = %+v, want none", scans)
	}

	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
		return err
	})
	if stats := e.pass(w); stats.Done != 1 || len(e.lines(ids[2])) == 0 {
		t.Fatalf("rejected frame not rescanned: %+v", stats)
	}
}
