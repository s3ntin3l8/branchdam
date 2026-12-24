package smartsearch

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// allFrames reads every stored frame vector of model.
func (e *env) allFrames(model string) ([]sqlcgen.ListClipFramesPageRow, error) {
	return e.db.Reader.ListClipFramesPage(context.Background(), sqlcgen.ListClipFramesPageParams{Model: model, Lim: 1 << 30})
}

// seedFrames stores frames vectors of model for each of n new nodes.
func (e *env) seedFrames(model string, n, frames int) []int64 {
	e.t.Helper()
	ids := make([]int64, n)
	for i := range ids {
		path := filepath.Join(e.root, "exports", fmt.Sprintf("%s-%d.png", model, i))
		ids[i] = e.node(path, e.expID)
		e.tx(func(q *sqlcgen.Queries) error {
			for f := range frames {
				if err := q.InsertClipFrame(context.Background(), sqlcgen.InsertClipFrameParams{
					NodeID: ids[i], FrameMs: int64(f) * 1000, Embedding: EncodeVec([]float32{1, 0, 0, 0}), Model: model,
				}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return ids
}

func (e *env) requireIndexed(model string, ids []int64, frames int) {
	e.t.Helper()
	if e.idx.Model() != model || e.idx.Len() != len(ids) {
		e.t.Fatalf("index model %q len %d, want %q %d", e.idx.Model(), e.idx.Len(), model, len(ids))
	}
	for _, id := range ids {
		got, err := e.idx.FrameScores(model, id, []float32{1, 0, 0, 0}, nil)
		if err != nil || len(got) != frames {
			e.t.Fatalf("node %d: %d frames (%v), want %d", id, len(got), err, frames)
		}
	}
}

func TestLoadIndexReadsInPages(t *testing.T) {
	e := newEnv(t)
	const nodes, frames, page = 7, 3, 2
	ids := e.seedFrames(DefaultModel, nodes, frames)

	var pages []int
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithLoadPages(page, func(rows []sqlcgen.ListClipFramesPageRow) {
		pages = append(pages, len(rows))
		// Nothing is served before the last page is in.
		if m := e.idx.Model(); m != "" {
			t.Errorf("index reports model %q during the load", m)
		}
	}))
	if err := w.LoadIndex(context.Background(), DefaultModel); err != nil {
		t.Fatal(err)
	}
	if want := "[6 6 6 3]"; fmt.Sprint(pages) != want {
		t.Fatalf("page sizes %v, want %s", pages, want)
	}
	e.requireIndexed(DefaultModel, ids, frames)
}

func TestLoadIndexModelSwitch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const other = "ViT-L-14__openai"
	oldIDs := e.seedFrames(DefaultModel, 3, 2)
	newIDs := e.seedFrames(other, 5, 4)
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithLoadPages(2, nil))
	if err := w.LoadIndex(ctx, DefaultModel); err != nil {
		t.Fatal(err)
	}
	e.requireIndexed(DefaultModel, oldIDs, 2)
	if err := w.LoadIndex(ctx, other); err != nil {
		t.Fatal(err)
	}
	e.requireIndexed(other, newIDs, 4)

	// A failed load leaves nothing to serve, and is retried.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := w.LoadIndex(cancelled, DefaultModel); err == nil {
		t.Fatal("load with a cancelled context succeeded")
	}
	if e.idx.Model() != "" || e.idx.Len() != 0 {
		t.Fatalf("after failed load: model %q len %d", e.idx.Model(), e.idx.Len())
	}
	if err := w.LoadIndex(ctx, DefaultModel); err != nil {
		t.Fatal(err)
	}
	e.requireIndexed(DefaultModel, oldIDs, 2)
}
