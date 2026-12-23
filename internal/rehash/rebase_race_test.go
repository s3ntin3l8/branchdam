package rehash

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestOutcomeIsDroppedWhenTheNodeWasRebasedDuringTheRead: a read of the old
// file that finishes after the node was re-pointed says nothing about the new
// one, whether it matched, mismatched or failed.
func TestOutcomeIsDroppedWhenTheNodeWasRebasedDuringTheRead(t *testing.T) {
	content := "master bytes"
	for _, tc := range []struct {
		name    string
		onDisk  *string
		newName string
		mtime   int64
	}{
		{"match, new path", strp(content), "new.mov", 1},
		{"match, same path with new mtime", strp(content), "old.mov", 2},
		{"mismatch, new path", strp("other bytes"), "new.mov", 1},
		{"read error, new path", nil, "new.mov", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			id := e.node(t, e.tier3ID, e.archive, "old.mov", tc.onDisk, hashOf(t, content), db.HashSourceAgent)
			rows, err := e.db.Reader.ListRehashCandidates(ctx, sqlcgen.ListRehashCandidatesParams{
				RetryBefore: sql.NullInt64{Valid: true}, NowUnix: sql.NullInt64{Valid: true}, BatchLimit: 1,
			})
			if err != nil || len(rows) != 1 {
				t.Fatalf("ListRehashCandidates = %+v, %v; want one row", rows, err)
			}
			if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.RebaseNodePathByUUID(ctx, sqlcgen.RebaseNodePathByUUIDParams{
					NodeUuid: rows[0].NodeUuid, FilePath: filepath.Join(e.archive, tc.newName), FileName: tc.newName,
					StorageLocationID: e.tier3ID, MtimeUnix: tc.mtime, SizeBytes: 1,
				})
			}); err != nil {
				t.Fatal(err)
			}

			var stats Stats
			if err := NewWorker(e.db, e.guard, nil).processOne(ctx, rows[0], &stats); err != nil {
				t.Fatal(err)
			}
			if p := e.provenance(t, id); p.Source != db.HashSourceAgent || p.RehashState.Valid || p.RehashAttempts != 0 {
				t.Errorf("provenance = %+v, want an untouched AGENT row", p)
			}
		})
	}
}
