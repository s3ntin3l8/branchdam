package pipeline

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A node trashed or archived between rebaseIfMoved's reader lookup and its
// writer transaction is not a move: the new file gets its own node and the
// retired row is left alone (#1496).
func TestWatcherMoveSkipsNodeRetiredAfterLookup(t *testing.T) {
	t.Parallel()
	for name, retire := range map[string]func(context.Context, *sqlcgen.Queries, int64) error{
		"TRASHED":  func(ctx context.Context, q *sqlcgen.Queries, id int64) error { return q.MarkNodeTrashed(ctx, id) },
		"ARCHIVED": func(ctx context.Context, q *sqlcgen.Queries, id int64) error { return q.ArchiveMediaNode(ctx, id) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := openTestDB(t)
			ctx := context.Background()
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			oldPath, newPath := filepath.Join(root, "old.txt"), filepath.Join(root, "new.txt")
			writeFile(t, oldPath, "renamed content")
			locationID := seedPipelineLocation(t, database, root)
			deps := scanTestDeps(t, database, root, locationID)
			deps.FullHashPolicy = "never"
			loc := storage.Location{ID: locationID, Name: "rebase-test", RootPath: root, Tier: "TIER2_EXPORTS"}
			jobID, err := RunScan(ctx, deps, loc)
			require.NoError(t, err)
			waitJobDone(t, database, jobID)
			original := mustGetLiveNode(t, database, oldPath)
			// A sentinel any rebase reconcile of the new file would overwrite.
			require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: original.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: "sentinel",
				})
			}))

			// The new name carries a full hash, the retired row none.
			require.NoError(t, os.Rename(oldPath, newPath))
			info, err := os.Stat(newPath)
			require.NoError(t, err)
			deps.FullHashPolicy = "always"

			w := NewWatcherSupervisor(deps, nil)
			var before sqlcgen.MediaNode
			var beforeMeta []sqlcgen.NodeMetadatum
			var calls int
			w.beforeRebaseTx = func(id int64) {
				calls++
				require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return retire(ctx, q, id) }))
				before, err = database.Reader.GetMediaNodeByID(ctx, id)
				require.NoError(t, err)
				beforeMeta, err = database.Reader.ListNodeMetadata(ctx, id)
				require.NoError(t, err)
				require.NotEmpty(t, beforeMeta)
			}
			var seen, hashed, failed, edges atomic.Int32
			item := watchItem{rec: indexer.Record{Path: newPath, Size: info.Size(), ModTime: info.ModTime()}}
			assert.True(t, w.handleWatchItem(ctx, loc, item, &seen, &hashed, &failed, &edges))
			require.Equal(t, 1, calls)
			assert.Zero(t, failed.Load())

			created := mustGetLiveNode(t, database, newPath)
			assert.NotEqual(t, original.ID, created.ID)
			after, err := database.Reader.GetMediaNodeByID(ctx, original.ID)
			require.NoError(t, err)
			assert.Equal(t, name, after.LifecycleState)
			assert.Equal(t, before, after)
			assert.Nil(t, after.FullHash)
			afterMeta, err := database.Reader.ListNodeMetadata(ctx, original.ID)
			require.NoError(t, err)
			assert.Equal(t, beforeMeta, afterMeta)
			_, err = database.Reader.GetFullHashProvenance(ctx, original.ID)
			assert.ErrorIs(t, err, sql.ErrNoRows, "no provenance for a file at another path")
		})
	}
}
