package hashbackfill

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestNodeRepointedDuringReadGetsNoHash: the node is re-pointed at another
// path, with the same size and mtime, while its old file is read. The hash
// describes the old file and is not stored.
func TestNodeRepointedDuringReadGetsNoHash(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "old.mov", "master bytes")
	n := e.get(t, id)
	w := e.worker("tier3_and_collision")
	w.afterHash = func(string) {
		ctx := context.Background()
		if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.RebaseNodePathByUUID(ctx, sqlcgen.RebaseNodePathByUUIDParams{
				NodeUuid: n.NodeUuid, FilePath: filepath.Join(e.archive, "new.mov"), FileName: "new.mov",
				StorageLocationID: e.tier3ID, MtimeUnix: n.MtimeUnix, SizeBytes: n.SizeBytes,
			})
		}); err != nil {
			t.Error(err)
		}
	}
	if s := process(t, w); s.Hashed != 0 || s.Changed != 1 {
		t.Fatalf("stats = %+v, want one changed and none hashed", s)
	}
	if got := e.get(t, id); got.FullHash != nil {
		t.Errorf("full_hash = %s, want NULL", *got.FullHash)
	}
}
