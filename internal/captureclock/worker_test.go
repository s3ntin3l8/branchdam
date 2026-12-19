package captureclock

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

func TestCaptureClockReconcilesBatchesAndReresolvesTier3(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	base := config.Config{CameraClockOffsets: []config.CameraClockOffset{{Camera: "untouched", OffsetSeconds: 42}}}
	store, err := settings.NewStore(ctx, database, base, nil, nil)
	require.NoError(t, err)

	const capture = 1773482400
	var original, proxy, unrelated, last, extreme sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		location, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		insert := func(name, ext, model, serial string, value int64) sqlcgen.MediaNode {
			t.Helper()
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: ext,
				StorageLocationID: location.ID, IndexingStatus: "INDEXED_SHALLOW",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraModel:    sql.NullString{String: model, Valid: model != ""},
				CameraSerial:   sql.NullString{String: serial, Valid: serial != ""},
				CapturedAtUnix: sql.NullInt64{Int64: value, Valid: value != 0},
				Phash:          sql.NullInt64{Int64: 12345, Valid: true},
			})
			require.NoError(t, err)
			return node
		}
		original = insert("original.braw", "braw", "Cinema Camera", "", capture)
		proxy = insert("transcode.mp4", "mp4", "Cinema Camera", "recorder-a", capture+3600)
		unrelated = insert("unrelated.mp4", "mp4", "Phone", "untouched", capture)
		extreme = insert("out-of-range.braw", "braw", "Cinema Camera", "", math.MaxInt64)
		for i := range batchSize {
			last = insert(fmt.Sprintf("undated%d.braw", i), "braw", "Cinema Camera", "", 0)
		}
		return nil
	}))

	engine := graph.NewEngine(database, nil, graph.HeuristicSpatialTemporalResolver{})
	edges, _, err := engine.ResolveAndCommit(ctx, graph.ToNode(proxy))
	require.NoError(t, err)
	require.Empty(t, edges)
	require.EqualValues(t, capture+42, unrelated.CapturedAtCorrectedUnix.Int64, "ingest applies the active offset")

	save := func(seconds int) {
		t.Helper()
		require.NoError(t, store.Apply(ctx, map[string]any{
			"cameraClockOffsets": []config.CameraClockOffset{
				base.CameraClockOffsets[0], {Camera: "Cinema Camera", OffsetSeconds: seconds},
			},
		}, nil, "test"))
	}
	save(3600)

	// A partial pass commits a cursor. The next pass finishes the second
	// batch, then revisits the unchanged proxy near the shifted original.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return applyBatch(ctx, q, "Cinema Camera")
	}))
	got, err := database.Reader.GetMediaNodeByID(ctx, last.ID)
	require.NoError(t, err)
	require.Zero(t, got.CaptureClockOffsetSeconds)
	notifications := 0
	notify := func() { notifications++ }
	require.NoError(t, Process(ctx, database, engine, notify))
	require.Equal(t, 1, notifications, "projection and re-resolution share one notification")
	got, err = database.Reader.GetMediaNodeByID(ctx, last.ID)
	require.NoError(t, err)
	require.EqualValues(t, 3600, got.CaptureClockOffsetSeconds)
	require.False(t, got.CapturedAtCorrectedUnix.Valid)
	got, err = database.Reader.GetMediaNodeByID(ctx, extreme.ID)
	require.NoError(t, err)
	require.Equal(t, extreme.CapturedAtUnix, got.CapturedAtUnix)
	require.False(t, got.CapturedAtCorrectedUnix.Valid, "overflowing capture times stay readable")

	edges, err = database.Reader.ListEdgesByTarget(ctx, proxy.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	require.Equal(t, original.ID, edges[0].SourceNodeID)
	require.EqualValues(t, 3, edges[0].Tier)
	require.Equal(t, "NEEDS_REVIEW", edges[0].ReviewState)

	edgeID := edges[0].ID
	save(7200)
	require.NoError(t, Process(ctx, database, engine, notify))
	require.Equal(t, 2, notifications)
	edges, err = database.Reader.ListEdgesByTarget(ctx, proxy.ID)
	require.NoError(t, err)
	require.Empty(t, edges, "misaligned machine proposal leaves the review queue")
	got, err = database.Reader.GetMediaNodeByID(ctx, proxy.ID)
	require.NoError(t, err)
	require.Equal(t, "UNLINKED", got.GraphStatus)

	save(3600)
	require.NoError(t, Process(ctx, database, engine, notify))
	require.Equal(t, 3, notifications)
	require.NoError(t, Process(ctx, database, engine, notify))
	require.Equal(t, 3, notifications, "an idle drain is silent")
	edges, err = database.Reader.ListEdgesByTarget(ctx, proxy.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	require.Equal(t, edgeID, edges[0].ID, "a valid match reactivates the existing edge")

	// A matching correction and then removal both preserve the human rejection.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID: edges[0].ID, ReviewedBy: sql.NullString{String: "reviewer", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))
	rejected, err := database.Reader.GetMediaEdge(ctx, edges[0].ID)
	require.NoError(t, err)
	save(3599)
	require.NoError(t, Process(ctx, database, engine, func() {}))
	reviewed, err := database.Reader.GetMediaEdge(ctx, rejected.ID)
	require.NoError(t, err)
	require.Equal(t, rejected, reviewed)

	require.NoError(t, store.Apply(ctx, nil, []string{"cameraClockOffsets"}, "test"))
	require.NoError(t, Process(ctx, database, engine, func() {}))
	reviewed, err = database.Reader.GetMediaEdge(ctx, rejected.ID)
	require.NoError(t, err)
	require.Equal(t, rejected, reviewed)
	for _, before := range []sqlcgen.MediaNode{original, proxy, unrelated} {
		got, err := database.Reader.GetMediaNodeByID(ctx, before.ID)
		require.NoError(t, err)
		require.Equal(t, before.CapturedAtUnix, got.CapturedAtUnix)
		require.Equal(t, before.CapturedAtCorrectedUnix, got.CapturedAtCorrectedUnix)
	}
}

// An offset keyed by the model a file reported reaches a node stored under
// another camera name (internal:camera_model_raw), so renaming never leaves
// the node without its correction.
func TestCaptureClockProjectsOffsetKeyedByRawCameraModel(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	store, err := settings.NewStore(ctx, database, config.Config{}, nil, nil)
	require.NoError(t, err)

	const capture = 1773482400
	var renamed, other sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		location, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		insert := func(name, model string) sqlcgen.MediaNode {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: "dng",
				StorageLocationID: location.ID, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraModel:    sql.NullString{String: model, Valid: true},
				CapturedAtUnix: sql.NullInt64{Int64: capture, Valid: true},
			})
			require.NoError(t, err)
			return node
		}
		renamed = insert("still.dng", "Osmo Pocket 3")
		other = insert("other.dng", "Osmo Action 4")
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: renamed.ID, Source: "internal", Key: "internal:camera_model_raw", Value: "PP-101",
		})
	}))

	require.NoError(t, store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{{Camera: "PP-101", OffsetSeconds: 90}},
	}, nil, "test"))
	require.NoError(t, Process(ctx, database, nil, func() {}))

	got, err := database.Reader.GetMediaNodeByID(ctx, renamed.ID)
	require.NoError(t, err)
	require.EqualValues(t, 90, got.CaptureClockOffsetSeconds)
	require.EqualValues(t, capture+90, got.CapturedAtCorrectedUnix.Int64)
	got, err = database.Reader.GetMediaNodeByID(ctx, other.ID)
	require.NoError(t, err)
	require.EqualValues(t, 0, got.CaptureClockOffsetSeconds)
}

// A node renamed to its mapped name keeps the offset keyed by the file's own
// model when both that and the mapped name carry an offset.
func TestClockOffsetViewPrefersRawModelOverStoredName(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	store, err := settings.NewStore(ctx, database, config.Config{}, nil, nil)
	require.NoError(t, err)

	var id int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		location, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "a", FileName: "a.dng", FilePath: "/clips/a.dng", FileExt: "dng",
			StorageLocationID: location.ID, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraModel:    sql.NullString{String: "Osmo Pocket 3", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: 1773482400, Valid: true},
		})
		id = node.ID
		if err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: id, Source: "internal", Key: "internal:camera_model_raw", Value: "PP-101",
		})
	}))
	require.NoError(t, store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{
			{Camera: "PP-101", OffsetSeconds: 60},
			{Camera: "Osmo Pocket 3", OffsetSeconds: 120},
		},
	}, nil, "test"))
	require.NoError(t, Process(ctx, database, nil, func() {}))

	got, err := database.Reader.GetMediaNodeByID(ctx, id)
	require.NoError(t, err)
	require.EqualValues(t, 60, got.CaptureClockOffsetSeconds)
}

// A camera clock offset saved in Settings never moves an asset whose capture
// time a person typed in; its neighbours from the same camera still shift.
func TestCaptureClockLeavesAHandSetTimeAlone(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	store, err := settings.NewStore(ctx, database, config.Config{}, nil, nil)
	require.NoError(t, err)

	const capture = 1773482400
	var handSet, other sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		location, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		insert := func(name string) sqlcgen.MediaNode {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: "mp4",
				StorageLocationID: location.ID, IndexingStatus: "INDEXED_SHALLOW",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraModel:    sql.NullString{String: "Cinema Camera", Valid: true},
				CapturedAtUnix: sql.NullInt64{Int64: capture, Valid: true},
			})
			require.NoError(t, err)
			return node
		}
		handSet, other = insert("typed.mp4"), insert("camera.mp4")
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: handSet.ID, Source: "internal", Key: "internal:capture_time_source", Value: "user",
		})
	}))

	require.NoError(t, store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{{Camera: "Cinema Camera", OffsetSeconds: 3600}},
	}, nil, "test"))
	require.NoError(t, Process(ctx, database, graph.NewEngine(database, nil), func() {}))

	got, err := database.Reader.GetMediaNodeByID(ctx, handSet.ID)
	require.NoError(t, err)
	require.Zero(t, got.CaptureClockOffsetSeconds)
	require.EqualValues(t, capture, got.CapturedAtCorrectedUnix.Int64)
	got, err = database.Reader.GetMediaNodeByID(ctx, other.ID)
	require.NoError(t, err)
	require.EqualValues(t, 3600, got.CaptureClockOffsetSeconds)
}
