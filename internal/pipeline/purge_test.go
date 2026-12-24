package pipeline

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// purgeFixture seeds one location of tier at a temp root and one ACTIVE
// node with a real file, and returns the node, its path and the guard.
func purgeFixture(t *testing.T, database *db.DB, tier string) (sqlcgen.MediaNode, string, *storage.Guard) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "2026", "clip.mov")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("clip bytes"), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)

	var node sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "loc", RootPath: root, Tier: tier})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018d3b2f-7630-7e50-9844-3d96e9592491", StorageLocationID: loc.ID, FilePath: path, FileName: "clip.mov",
			SizeBytes: info.Size(), MtimeUnix: info.ModTime().Unix(),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	guard := storage.NewGuard(nil)
	require.NoError(t, guard.ReloadLocations([]storage.Location{{ID: 1, Name: "loc", RootPath: root, Tier: tier}}))
	return node, path, guard
}

func isPurged(t *testing.T, database *db.DB, id int64) bool {
	t.Helper()
	p, err := database.Reader.IsNodePurged(context.Background(), id)
	require.NoError(t, err)
	return p
}

func TestPurgeTrashedAsset_RemovesTrashCopyAndBlocksRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	trashCopy := trashPathFor(filepath.Dir(filepath.Dir(path)), "2026/clip.mov", node.NodeUuid)
	require.FileExists(t, trashCopy)

	res, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Equal(t, []string{trashCopy}, res.Removed)
	require.NoFileExists(t, trashCopy)
	require.NoFileExists(t, path)
	require.True(t, isPurged(t, database, node.ID))

	_, err = RestoreTrashedAsset(ctx, database, guard, testLogger(), node.ID)
	require.ErrorIs(t, err, ErrAssetPurged)

	_, err = PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.ErrorIs(t, err, ErrAssetPurged)
}

func TestPurgeTrashedAsset_Tier3LogicalTrashUnlinksOriginal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER3_MASTER_ARCHIVE")

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	require.FileExists(t, path, "a Tier-3 trash leaves the master in place")

	res, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Equal(t, []string{path}, res.Removed)
	require.NoFileExists(t, path)
	require.True(t, isPurged(t, database, node.ID))
}

func TestPurgeTrashedAsset_Tier3ChangedFileIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER3_MASTER_ARCHIVE")

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("different, longer bytes"), 0o644))

	_, err = PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.ErrorIs(t, err, ErrPurgeFileChanged)
	require.FileExists(t, path)
	require.False(t, isPurged(t, database, node.ID))
}

func TestPurgeTrashedAsset_RefusesActiveAndReadOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")

	_, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.ErrorIs(t, err, ErrAssetNotTrashed)
	require.FileExists(t, path)

	// Mark it TRASHED directly (a read-only location never moves bytes),
	// then purge through a guard that sees the location read-only.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return markTrashedAt(ctx, q, node.ID, clock.Unix(), nil) }))
	roGuard := storage.NewGuard(nil)
	require.NoError(t, roGuard.ReloadLocations([]storage.Location{{ID: 1, Name: "loc", RootPath: filepath.Dir(filepath.Dir(path)), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: true}}))
	_, err = PurgeTrashedAsset(ctx, database, roGuard, testLogger(), node.ID, sql.NullInt64{})
	require.ErrorIs(t, err, ErrPurgeReadOnly)
	require.FileExists(t, path)
	require.False(t, isPurged(t, database, node.ID))
}

func TestReconcilePurgedTrash_MarksOnlyExpiredNodesWithBytesGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")
	root := filepath.Dir(filepath.Dir(path))

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	reconcile := ReconcilePurgedTrash(database, guard, nil)
	future := time.Now().Add(48 * time.Hour)

	// The .trash/ copy is still there: not gone, not marked.
	n, err := reconcile(ctx, future)
	require.NoError(t, err)
	require.Zero(t, n)

	trashCopy := trashPathFor(root, "2026/clip.mov", node.NodeUuid)
	require.NoError(t, os.Remove(trashCopy))

	// Before the retention cutoff: not marked.
	n, err = reconcile(ctx, time.Now().Add(-48*time.Hour))
	require.NoError(t, err)
	require.Zero(t, n)
	require.False(t, isPurged(t, database, node.ID))

	n, err = reconcile(ctx, future)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.True(t, isPurged(t, database, node.ID))
}

func TestTrashCopyGone_EmptyRootIsNotTrusted(t *testing.T) {
	t.Parallel()
	root := t.TempDir() // an empty (unmounted-looking) location root
	guard := storage.NewGuard(nil)
	require.NoError(t, guard.ReloadLocations([]storage.Location{{ID: 1, Name: "loc", RootPath: root, Tier: "TIER2_EXPORTS"}}))
	require.False(t, TrashCopyGone(guard, filepath.Join(root, "a", "b.jpg"), "018d3b2f-7630-7e50-9844-3d96e9592491"))

	require.NoError(t, os.WriteFile(filepath.Join(root, "other.jpg"), []byte("x"), 0o644))
	require.True(t, TrashCopyGone(guard, filepath.Join(root, "a", "b.jpg"), "018d3b2f-7630-7e50-9844-3d96e9592491"))
}

// On a tier whose trash moves the bytes, a file found at the original path
// after the .trash/ copy is gone was put back by someone: never deleted.
func TestPurgeTrashedAsset_NonTier3FileAtOriginalPathIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	root := filepath.Dir(filepath.Dir(path))
	require.NoError(t, os.Remove(trashPathFor(root, "2026/clip.mov", node.NodeUuid)))
	require.NoError(t, os.WriteFile(path, []byte("clip bytes"), 0o644)) // put back by hand

	res, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Empty(t, res.Removed)
	require.FileExists(t, path)
	require.True(t, isPurged(t, database, node.ID))
}

func TestReconcilePurgedTrash_ReportsMarkedNodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")
	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	require.NoError(t, os.Remove(trashPathFor(filepath.Dir(filepath.Dir(path)), "2026/clip.mov", node.NodeUuid)))

	var got []string
	reconcile := ReconcilePurgedTrash(database, guard, func(_ context.Context, nodes []ReconciledPurge) {
		for _, n := range nodes {
			got = append(got, n.NodeUUID)
		}
	})
	n, err := reconcile(ctx, time.Now().Add(48*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{node.NodeUuid}, got)

	// A second pass finds nothing new and does not call back.
	got = nil
	n, err = reconcile(ctx, time.Now().Add(48*time.Hour))
	require.NoError(t, err)
	require.Zero(t, n)
	require.Nil(t, got)
}

// A legacy 8-char .trash/ name can belong to another node trashed in the
// same window: purge never unlinks it (retention ages it by mtime).
func TestPurgeTrashedAsset_LeavesLegacyNamedCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER1_LOCAL_SCRATCH")
	root := filepath.Dir(filepath.Dir(path))

	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	current := trashPathFor(root, "2026/clip.mov", node.NodeUuid)
	legacy := legacyTrashPathFor(root, "2026/clip.mov", node.NodeUuid)
	require.NoError(t, os.Rename(current, legacy))

	res, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Empty(t, res.Removed)
	require.Equal(t, []string{legacy}, res.Leftover)
	require.FileExists(t, legacy)
	require.True(t, isPurged(t, database, node.ID))
}

// Removed lists only files actually unlinked: a Tier-3 original already
// gone is recorded purged with nothing removed.
func TestPurgeTrashedAsset_Tier3AlreadyGoneRemovesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	node, path, guard := purgeFixture(t, database, "TIER3_MASTER_ARCHIVE")
	_, err := TrashAsset(ctx, database, guard, testLogger(), node.ID, false)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))

	res, err := PurgeTrashedAsset(ctx, database, guard, testLogger(), node.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Empty(t, res.Removed)
	require.True(t, isPurged(t, database, node.ID))
}
