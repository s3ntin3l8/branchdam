package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func companionNode(t *testing.T, env *cascadeEnv, rel string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(env.root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(rel), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	var n sqlcgen.MediaNode
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.New().String(),
			StorageLocationID: env.locID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           strings.ToLower(filepath.Ext(rel)),
			SizeBytes:         info.Size(),
			MtimeUnix:         info.ModTime().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	}))
	return n
}

func TestTrashCompanionCascade_RollbackUndoesDiskAndDB(t *testing.T) {
	t.Parallel()
	env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
	ctx := context.Background()
	log := testLogger()

	parent := companionNode(t, env, "dji/DJI_0001.mp4")
	srt := companionNode(t, env, "dji/DJI_0001.srt")
	lrf := companionNode(t, env, "dji/DJI_0001.lrf")
	env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")
	env.edge(t, parent.ID, lrf.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")

	ml := &moveLog{}
	boom := errors.New("forced failure after companion move")
	err := env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := trashAssetTx(ctx, q, env.guard, log, parent.ID, false, trashOptions{}, ml); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	ml.undo(env.guard, log)

	for _, n := range []sqlcgen.MediaNode{parent, srt, lrf} {
		require.FileExists(t, n.FilePath)
		got, err := env.db.Reader.GetMediaNodeByID(ctx, n.ID)
		require.NoError(t, err)
		require.Equal(t, "ACTIVE", got.LifecycleState)
	}
	for _, id := range []int64{srt.ID, lrf.ID} {
		// Open cascades should not exist after rollback.
		open, err := env.db.Reader.ListOpenTrashCascadeExports(ctx, parent.ID)
		require.NoError(t, err)
		require.NotContains(t, open, id)
	}
}

func TestTrashCompanionCascade_RetentionPurgeSameTimestampAndPass(t *testing.T) {
	// Serial: freezes the process-wide clock, so no t.Parallel.
	env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
	ctx := context.Background()
	log := testLogger()

	// Freeze clock so we can advance cleanly to cutoff, and verify exact equality.
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	clock.Freeze(base)
	defer clock.Unfreeze()

	parent := companionNode(t, env, "dji/DJI_0001.mp4")
	srt := companionNode(t, env, "dji/DJI_0001.srt")
	xmp := companionNode(t, env, "dji/DJI_0001.xmp")
	env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")
	env.edge(t, parent.ID, xmp.ID, "PROJECT_SIDECAR", "test", "AUTO_ACCEPTED")

	_, err := TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
	require.NoError(t, err)

	ttParent, err := env.db.Reader.GetNodeTrashTime(ctx, parent.ID)
	require.NoError(t, err)
	ttSrt, err := env.db.Reader.GetNodeTrashTime(ctx, srt.ID)
	require.NoError(t, err)
	ttXmp, err := env.db.Reader.GetNodeTrashTime(ctx, xmp.ID)
	require.NoError(t, err)

	require.True(t, ttParent.TrashedAt.Valid)
	require.Equal(t, ttParent.TrashedAt.Int64, ttSrt.TrashedAt.Int64)
	require.Equal(t, ttParent.TrashedAt.Int64, ttXmp.TrashedAt.Int64)

	// Run retention purge 31 days later (retentionDays=30): all three must purge in one pass.
	now := base.Add(31 * 24 * time.Hour)
	res, err := prune.PurgeTrash(ctx, env.guard, env.root, 30, now, TrashTimeLookup(env.db, log))
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Equal(t, 3, res.FilesPurged)

	reconcile := ReconcilePurgedTrash(env.db, env.guard, nil)
	marked, err := reconcile(ctx, now.Add(-30*24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3, marked)

	for _, id := range []int64{parent.ID, srt.ID, xmp.ID} {
		purged, err := env.db.Reader.IsNodePurged(ctx, id)
		require.NoError(t, err)
		require.True(t, purged, "node %d should be marked purged", id)
	}
}

func TestTrashCompanionCascade_Tier3LogicalTrashRestorePurge(t *testing.T) {
	t.Parallel()
	env := newCascadeEnvTier(t, "TIER3_MASTER_ARCHIVE")
	ctx := context.Background()
	log := testLogger()

	parent := companionNode(t, env, "dji/DJI_0001.mp4")
	srt := companionNode(t, env, "dji/DJI_0001.srt")
	env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")

	// Trash on Tier 3: logical only, bytes stay on disk.
	_, err := TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
	require.NoError(t, err)
	require.FileExists(t, parent.FilePath)
	require.FileExists(t, srt.FilePath)

	gotSrt, err := env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)

	// Restore on Tier 3: logical only, both back to ACTIVE.
	_, err = RestoreTrashedAsset(ctx, env.db, env.guard, log, parent.ID)
	require.NoError(t, err)
	gotSrt, err = env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", gotSrt.LifecycleState)

	// Re-trash and purge: both Tier-3 originals are unlinked and marked purged.
	_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
	require.NoError(t, err)
	purgeRes, err := PurgeTrashedAsset(ctx, env.db, env.guard, log, parent.ID, sql.NullInt64{})
	require.NoError(t, err)
	require.Len(t, purgeRes.PurgedCompanions, 1)
	require.Equal(t, srt.ID, purgeRes.PurgedCompanions[0].ID)
	require.NoFileExists(t, parent.FilePath)
	require.NoFileExists(t, srt.FilePath)

	purged, err := env.db.Reader.IsNodePurged(ctx, srt.ID)
	require.NoError(t, err)
	require.True(t, purged)
}

func TestCommitSupersede_CarriesCompanionEdgesAndPreservesRejected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))

	mp4Path := filepath.Join(root, "DJI_0001.mp4")
	srtPath := filepath.Join(root, "DJI_0001.srt")
	lrfPath := filepath.Join(root, "DJI_0001.lrf")
	require.NoError(t, os.WriteFile(mp4Path, []byte("v1"), 0o644))
	require.NoError(t, os.WriteFile(srtPath, []byte("srt"), 0o644))
	require.NoError(t, os.WriteFile(lrfPath, []byte("lrf"), 0o644))

	now := time.Now().UTC()
	_, err = Commit(ctx, database, loc.ID, []Result{
		{Path: mp4Path, FileName: "DJI_0001.mp4", FileExt: ".mp4", Size: 2, ModTime: now, FastHash: "1111111111111111", FullHash: "1111111111111111111111111111111111111111111111111111111111111111"},
		{Path: srtPath, FileName: "DJI_0001.srt", FileExt: ".srt", Size: 3, ModTime: now, FastHash: "2222222222222222", FullHash: "2222222222222222222222222222222222222222222222222222222222222222"},
		{Path: lrfPath, FileName: "DJI_0001.lrf", FileExt: ".lrf", Size: 3, ModTime: now, FastHash: "3333333333333333", FullHash: "3333333333333333333333333333333333333333333333333333333333333333"},
	}, 0)
	require.NoError(t, err)

	mp4V1, err := database.Reader.GetLiveNodeByPath(ctx, mp4Path)
	require.NoError(t, err)
	srtNode, err := database.Reader.GetLiveNodeByPath(ctx, srtPath)
	require.NoError(t, err)
	lrfNode, err := database.Reader.GetLiveNodeByPath(ctx, lrfPath)
	require.NoError(t, err)

	// Link srt as CONFIRMED companion, and lrf as human-REJECTED.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		srtEdge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: mp4V1.ID, TargetNodeID: srtNode.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: srtEdge.ID}); err != nil {
			return err
		}
		lrfEdge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: mp4V1.ID, TargetNodeID: lrfNode.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: lrfEdge.ID})
		return err
	}))

	// Overwrite DJI_0001.mp4 with changed content at the same path.
	require.NoError(t, os.WriteFile(mp4Path, []byte("v2-changed"), 0o644))
	stats, err := Commit(ctx, database, loc.ID, []Result{
		{Path: mp4Path, FileName: "DJI_0001.mp4", FileExt: ".mp4", Size: 10, ModTime: now, FastHash: "4444444444444444", FullHash: "4444444444444444444444444444444444444444444444444444444444444444"},
	}, 0)
	require.NoError(t, err)
	require.Equal(t, 1, stats.VersionCollisions)

	mp4V2, err := database.Reader.GetLiveNodeByPath(ctx, mp4Path)
	require.NoError(t, err)
	require.NotEqual(t, mp4V1.ID, mp4V2.ID)

	// Run graph.Engine on both companions afterwards to verify REJECTED stays rejected
	// and CONFIRMED is not downgraded.
	engine := graph.NewEngine(database, nil, graph.FilenameStemResolver{})
	_, _, err = engine.ResolveAndCommit(ctx, graph.ToNode(srtNode))
	require.NoError(t, err)
	_, _, err = engine.ResolveAndCommit(ctx, graph.ToNode(lrfNode))
	require.NoError(t, err)

	// srt should be folded (not orphaned) under mp4V2, with CONFIRMED preserved.
	orphans, err := database.Reader.ListOrphanedCompanionIDs(ctx, "["+strconv.FormatInt(srtNode.ID, 10)+"]")
	require.NoError(t, err)
	require.Empty(t, orphans)

	srtEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: mp4V2.ID, TargetNodeID: srtNode.ID, RelationshipType: "PROXY_OF",
	})
	require.NoError(t, err)
	require.Equal(t, "CONFIRMED", srtEdge.ReviewState)
	require.Equal(t, int64(1), srtEdge.IsActive)

	// lrf's REJECTED edge must stay REJECTED on mp4V2.
	lrfEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: mp4V2.ID, TargetNodeID: lrfNode.ID, RelationshipType: "PROXY_OF",
	})
	require.NoError(t, err)
	require.Equal(t, "REJECTED", lrfEdge.ReviewState)
}

func TestPurgeCompanionCascade_ReadOnlyAndUnresolvableCompanionDoNotBlockParent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := testLogger()

	t.Run("read-only companion location", func(t *testing.T) {
		env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
		roRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		var roLoc sqlcgen.StorageLocation
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			roLoc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: 1,
			})
			return err
		}))
		require.NoError(t, env.guard.ReloadLocations([]storage.Location{
			{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
			{ID: roLoc.ID, Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: true},
		}))

		parent := companionNode(t, env, "dji/DJI_0001.mp4")
		xmpPath := filepath.Join(roRoot, "dji/DJI_0001.xmp")
		require.NoError(t, os.MkdirAll(filepath.Dir(xmpPath), 0o755))
		require.NoError(t, os.WriteFile(xmpPath, []byte("xmp"), 0o644))
		info, err := os.Stat(xmpPath)
		require.NoError(t, err)
		var xmp sqlcgen.MediaNode
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			xmp, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: roLoc.ID,
				FilePath:          xmpPath,
				FileName:          "DJI_0001.xmp",
				FileExt:           ".xmp",
				SizeBytes:         info.Size(),
				MtimeUnix:         info.ModTime().Unix(),
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			return err
		}))
		env.edge(t, parent.ID, xmp.ID, "PROJECT_SIDECAR", "test", "AUTO_ACCEPTED")

		_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
		require.NoError(t, err)
		require.NoFileExists(t, parent.FilePath)
		require.FileExists(t, xmpPath)

		purgeRes, err := PurgeTrashedAsset(ctx, env.db, env.guard, log, parent.ID, sql.NullInt64{})
		require.NoError(t, err)
		require.Len(t, purgeRes.PurgedCompanions, 1)
		require.Equal(t, xmp.ID, purgeRes.PurgedCompanions[0].ID)
		require.Contains(t, purgeRes.Leftover, xmpPath)

		parentPurged, err := env.db.Reader.IsNodePurged(ctx, parent.ID)
		require.NoError(t, err)
		require.True(t, parentPurged)
		xmpPurged, err := env.db.Reader.IsNodePurged(ctx, xmp.ID)
		require.NoError(t, err)
		require.True(t, xmpPurged)
		require.FileExists(t, xmpPath)

		open, err := env.db.Reader.ListOpenTrashCascadeExports(ctx, parent.ID)
		require.NoError(t, err)
		require.Empty(t, open)
	})

	t.Run("read-only companion with bytes already in .trash/", func(t *testing.T) {
		env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
		roRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		var roLoc sqlcgen.StorageLocation
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			roLoc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0,
			})
			return err
		}))
		require.NoError(t, env.guard.ReloadLocations([]storage.Location{
			{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
			{ID: roLoc.ID, Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
		}))

		parent := companionNode(t, env, "dji/DJI_0004.mp4")
		xmpPath := filepath.Join(roRoot, "dji/DJI_0004.xmp")
		require.NoError(t, os.MkdirAll(filepath.Dir(xmpPath), 0o755))
		require.NoError(t, os.WriteFile(xmpPath, []byte("xmp"), 0o644))
		info, err := os.Stat(xmpPath)
		require.NoError(t, err)
		var xmp sqlcgen.MediaNode
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			xmp, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: roLoc.ID,
				FilePath:          xmpPath,
				FileName:          "DJI_0004.xmp",
				FileExt:           ".xmp",
				SizeBytes:         info.Size(),
				MtimeUnix:         info.ModTime().Unix(),
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			return err
		}))
		env.edge(t, parent.ID, xmp.ID, "PROJECT_SIDECAR", "test", "AUTO_ACCEPTED")

		_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
		require.NoError(t, err)
		require.NoFileExists(t, xmpPath)
		expectedTrashCopy := trashPathFor(roRoot, "dji/DJI_0004.xmp", xmp.NodeUuid)
		require.FileExists(t, expectedTrashCopy)

		// Flip the companion's location to read-only before purge, and place an
		// unrelated file at the original path; Leftover must report only the
		// .trash/ copy, not the live file at xmpPath.
		require.NoError(t, os.WriteFile(xmpPath, []byte("new-live-file"), 0o644))
		require.NoError(t, env.guard.ReloadLocations([]storage.Location{
			{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
			{ID: roLoc.ID, Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: true},
		}))

		purgeRes, err := PurgeTrashedAsset(ctx, env.db, env.guard, log, parent.ID, sql.NullInt64{})
		require.NoError(t, err)
		require.Len(t, purgeRes.PurgedCompanions, 1)
		require.Contains(t, purgeRes.Leftover, expectedTrashCopy)
		require.NotContains(t, purgeRes.Leftover, xmpPath)
		require.FileExists(t, expectedTrashCopy)
	})

	t.Run("unresolvable companion location", func(t *testing.T) {
		env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
		otherRoot, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		var otherLoc sqlcgen.StorageLocation
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			otherLoc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH",
			})
			return err
		}))
		require.NoError(t, env.guard.ReloadLocations([]storage.Location{
			{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
			{ID: otherLoc.ID, Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH"},
		}))

		parent := companionNode(t, env, "dji/DJI_0002.mp4")
		srtPath := filepath.Join(otherRoot, "dji/DJI_0002.srt")
		require.NoError(t, os.MkdirAll(filepath.Dir(srtPath), 0o755))
		require.NoError(t, os.WriteFile(srtPath, []byte("srt"), 0o644))
		info, err := os.Stat(srtPath)
		require.NoError(t, err)
		var srt sqlcgen.MediaNode
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			srt, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: otherLoc.ID,
				FilePath:          srtPath,
				FileName:          "DJI_0002.srt",
				FileExt:           ".srt",
				SizeBytes:         info.Size(),
				MtimeUnix:         info.ModTime().Unix(),
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			return err
		}))
		env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")

		_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
		require.NoError(t, err)

		// Drop otherLoc from guard so the companion's location is now unresolvable.
		require.NoError(t, env.guard.ReloadLocations([]storage.Location{
			{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
		}))

		purgeRes, err := PurgeTrashedAsset(ctx, env.db, env.guard, log, parent.ID, sql.NullInt64{})
		require.NoError(t, err)
		require.Len(t, purgeRes.PurgedCompanions, 1)
		require.Equal(t, srt.ID, purgeRes.PurgedCompanions[0].ID)
		require.Contains(t, purgeRes.Leftover, srtPath)

		parentPurged, err := env.db.Reader.IsNodePurged(ctx, parent.ID)
		require.NoError(t, err)
		require.True(t, parentPurged)
		srtPurged, err := env.db.Reader.IsNodePurged(ctx, srt.ID)
		require.NoError(t, err)
		require.True(t, srtPurged)
	})
}

func TestTrashCompanionCascade_UnresolvableCompanionDoesNotBlockParent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := testLogger()

	env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
	otherRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var otherLoc sqlcgen.StorageLocation
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		otherLoc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH",
		})
		return err
	}))

	parent := companionNode(t, env, "dji/DJI_0003.mp4")
	srtPath := filepath.Join(otherRoot, "dji/DJI_0003.srt")
	require.NoError(t, os.MkdirAll(filepath.Dir(srtPath), 0o755))
	require.NoError(t, os.WriteFile(srtPath, []byte("srt"), 0o644))
	info, err := os.Stat(srtPath)
	require.NoError(t, err)
	var srt sqlcgen.MediaNode
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		srt, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.New().String(),
			StorageLocationID: otherLoc.ID,
			FilePath:          srtPath,
			FileName:          "DJI_0003.srt",
			FileExt:           ".srt",
			SizeBytes:         info.Size(),
			MtimeUnix:         info.ModTime().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	}))
	env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")

	// Drop otherLoc from guard before trashing parent; companion is unresolvable
	// and must not block trashing the healthy parent.
	require.NoError(t, env.guard.ReloadLocations([]storage.Location{
		{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
	}))

	_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
	require.NoError(t, err)

	require.NoFileExists(t, parent.FilePath)
	require.FileExists(t, srtPath)

	gotParent, err := env.db.Reader.GetMediaNodeByID(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotParent.LifecycleState)

	gotSrt, err := env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)

	open, err := env.db.Reader.ListOpenTrashCascadeExports(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{srt.ID}, open)

	// Restoring the parent must also succeed: the unresolvable companion
	// stays TRASHED (keeping any recorded trash time) while the cascade closes.
	_, err = RestoreTrashedAsset(ctx, env.db, env.guard, log, parent.ID)
	require.NoError(t, err)
	require.FileExists(t, parent.FilePath)
	require.FileExists(t, srtPath)

	gotParent, err = env.db.Reader.GetMediaNodeByID(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", gotParent.LifecycleState)

	gotSrt, err = env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)

	open, err = env.db.Reader.ListOpenTrashCascadeExports(ctx, parent.ID)
	require.NoError(t, err)
	require.Empty(t, open)
}

func TestTrashCompanionCascade_UnresolvableMovedCompanionPreservesTrashTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := testLogger()

	env := newCascadeEnvTier(t, "TIER1_LOCAL_SCRATCH")
	otherRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var otherLoc sqlcgen.StorageLocation
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		otherLoc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH",
		})
		return err
	}))
	require.NoError(t, env.guard.ReloadLocations([]storage.Location{
		{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: otherLoc.ID, Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH"},
	}))

	parent := companionNode(t, env, "dji/DJI_0009.mp4")
	srtPath := filepath.Join(otherRoot, "dji/DJI_0009.srt")
	require.NoError(t, os.MkdirAll(filepath.Dir(srtPath), 0o755))
	require.NoError(t, os.WriteFile(srtPath, []byte("srt"), 0o644))
	info, err := os.Stat(srtPath)
	require.NoError(t, err)
	var srt sqlcgen.MediaNode
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		srt, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.New().String(),
			StorageLocationID: otherLoc.ID,
			FilePath:          srtPath,
			FileName:          "DJI_0009.srt",
			FileExt:           ".srt",
			SizeBytes:         info.Size(),
			MtimeUnix:         info.ModTime().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	}))
	env.edge(t, parent.ID, srt.ID, "PROXY_OF", "test", "AUTO_ACCEPTED")

	// Trash parent while otherLoc is mounted: companion moves into .trash/.
	_, err = TrashAsset(ctx, env.db, env.guard, log, parent.ID, false)
	require.NoError(t, err)
	require.NoFileExists(t, srtPath)
	trashedSrtPath := trashPathFor(otherRoot, "dji/DJI_0009.srt", srt.NodeUuid)
	require.FileExists(t, trashedSrtPath)

	// Unmount / drop otherLoc, then restore the parent.
	require.NoError(t, env.guard.ReloadLocations([]storage.Location{
		{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
	}))
	_, err = RestoreTrashedAsset(ctx, env.db, env.guard, log, parent.ID)
	require.NoError(t, err)
	require.FileExists(t, parent.FilePath)
	require.FileExists(t, trashedSrtPath)

	gotSrt, err := env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)

	// Re-mount otherLoc: recorded trash time is still intact and companion can still be restored.
	require.NoError(t, env.guard.ReloadLocations([]storage.Location{
		{ID: env.locID, Name: "scratch", RootPath: env.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: otherLoc.ID, Name: "other", RootPath: otherRoot, Tier: "TIER1_LOCAL_SCRATCH"},
	}))
	lookup := TrashTimeLookup(env.db, log)
	_, known, err := lookup(ctx, otherRoot, trashedSrtPath)
	require.NoError(t, err)
	require.True(t, known)

	_, err = RestoreTrashedAsset(ctx, env.db, env.guard, log, srt.ID)
	require.NoError(t, err)
	require.FileExists(t, srtPath)
	require.NoFileExists(t, trashedSrtPath)
}
