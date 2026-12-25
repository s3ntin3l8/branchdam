package smartsearch

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestWorkerDropsTrashedAndReloadsRestored(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	still := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, still)
	id := e.node(still, e.expID)
	w := e.worker()
	e.pass(w)
	if !e.idx.Has(id) {
		t.Fatal("not indexed")
	}
	encoded := e.engine.images.Load()

	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, id) })
	e.pass(w)
	if e.idx.Has(id) {
		t.Fatal("trashed node still indexed")
	}
	// A boot load skips the trashed node's stored frames.
	fresh := NewIndex()
	boot := NewWorker(e.db, nil, nil, nil, fresh, e.config, 1, nil)
	if err := boot.LoadIndex(ctx, e.config().Model); err != nil || fresh.Len() != 0 {
		t.Fatalf("boot load: %v len %d", err, fresh.Len())
	}

	e.tx(func(q *sqlcgen.Queries) error { return q.UntrashNode(ctx, id) })
	e.pass(w)
	if !e.idx.Has(id) {
		t.Fatal("restored node not reloaded")
	}
	if got := e.engine.images.Load(); got != encoded {
		t.Fatalf("restore re-embedded: %d encodes, want %d", got, encoded)
	}
}

// A restored node is scored by rules created while it was out of the index.
func TestRestoredNodeGetsRulesAddedWhileTrashed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	still := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, still)
	id := e.node(still, e.expID)
	w := e.worker()
	WithEncoder(func(Config) Encoder { return beachEncoder })(w)
	e.pass(w)

	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, id) })
	e.addRule("beach", "a photo of a beach", 0.2)
	w.RequestRuleSweep()
	e.pass(w)
	if _, ok := e.tagRows(id)["beach"]; ok {
		t.Fatal("trashed node scored")
	}

	e.tx(func(q *sqlcgen.Queries) error { return q.UntrashNode(ctx, id) })
	e.pass(w)
	if _, ok := e.tagRows(id)["beach"]; !ok {
		t.Fatal("restored node not tagged")
	}
}

// Restored nodes are loaded a page at a time, past the first page.
func TestWorkerReloadsRestoredNodesAcrossPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var ids []int64
	for _, name := range []string{"a.png", "b.png", "c.png"} {
		still := filepath.Join(e.root, "exports", name)
		writePNG(t, still)
		ids = append(ids, e.node(still, e.expID))
	}
	w := e.worker()
	WithLoadPages(1, nil)(w)
	e.pass(w)
	encoded := e.engine.images.Load()

	for _, id := range ids {
		e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, id) })
	}
	e.pass(w)
	if n := e.idx.Len(); n != 0 {
		t.Fatalf("trashed nodes still indexed: %d", n)
	}

	for _, id := range ids {
		e.tx(func(q *sqlcgen.Queries) error { return q.UntrashNode(ctx, id) })
	}
	e.pass(w)
	if n := e.idx.Len(); n != len(ids) {
		t.Fatalf("restored %d of %d nodes", n, len(ids))
	}
	if got := e.engine.images.Load(); got != encoded {
		t.Fatalf("restore re-embedded: %d encodes, want %d", got, encoded)
	}
}
