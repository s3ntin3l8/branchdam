package cameranames

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

type seeded struct{ still, still2, video, sony, canon, noMake sqlcgen.MediaNode }

func TestWorkerAppliesAndReversesCameraNames(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	// A clock offset keyed by the stills' code must keep applying however the
	// camera is named.
	base := config.Config{CameraClockOffsets: []config.CameraClockOffset{
		{Camera: "PP-101", OffsetSeconds: 60}, {Camera: "OsmoPocket3", OffsetSeconds: 120},
	}}
	store, err := settings.NewStore(ctx, database, base, nil, nil)
	require.NoError(t, err)
	names := func() *cameramodel.Names { return cameramodel.New(store.Effective().CameraNames) }

	const capture = 1773482400
	var n seeded
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		insert := func(name, make, model, upload string) sqlcgen.MediaNode {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: "x",
				StorageLocationID: loc.ID, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraMake:        sql.NullString{String: make, Valid: make != ""},
				CameraModel:       sql.NullString{String: model, Valid: true},
				UploadCameraModel: sql.NullString{String: upload, Valid: upload != ""},
				CapturedAtUnix:    sql.NullInt64{Int64: capture, Valid: true},
			})
			require.NoError(t, err)
			return node
		}
		n.still = insert("still.dng", "DJI", "PP-101", "PP-101")
		n.still2 = insert("still2.dng", "DJI", "PP-101", "")
		n.video = insert("video.mp4", "DJI", "OsmoPocket3", "")
		n.sony = insert("sony.jpg", "Sony", "AC003", "")
		n.canon = insert("canon.jpg", "Canon", "Canon EOS R5", "")
		n.noMake = insert("nomake.jpg", "", "OsmoPocket3", "")
		return nil
	}))

	view := func(id int64) (model string, raw string, hasRaw bool, upload string, corrected, desired int64) {
		t.Helper()
		node, err := database.Reader.GetMediaNodeByID(ctx, id)
		require.NoError(t, err)
		rows, err := database.Reader.ListNodeMetadata(ctx, id)
		require.NoError(t, err)
		for _, r := range rows {
			if r.Source == "internal" && r.Key == cameramodel.RawKey {
				raw, hasRaw = r.Value, true
			}
		}
		desired, err = database.Reader.GetNodeDesiredClockOffset(ctx, id)
		require.NoError(t, err)
		return node.CameraModel.String, raw, hasRaw, node.UploadCameraModel.String, node.CapturedAtCorrectedUnix.Int64, desired
	}
	type state struct {
		model, raw, upload string
		hasRaw             bool
		corrected, desired int64
	}
	snap := func(id int64) state {
		m, r, h, u, c, d := view(id)
		return state{m, r, u, h, c, d}
	}
	before := map[int64]state{}
	for _, node := range []sqlcgen.MediaNode{n.still, n.still2, n.video, n.sony, n.canon, n.noMake} {
		before[node.ID] = snap(node.ID)
	}
	require.EqualValues(t, 60, before[n.still.ID].desired)
	require.EqualValues(t, 120, before[n.video.ID].desired)

	process := func() {
		t.Helper()
		require.NoError(t, Process(ctx, database, names, nil))
		_, err := database.Reader.GetCameraNameReapplyCursor(ctx)
		require.ErrorIs(t, err, sql.ErrNoRows, "the queue drains")
	}
	// Capture times and the offsets nodes resolve to never move.
	requireTimesUnchanged := func() {
		t.Helper()
		for id, b := range before {
			got := snap(id)
			require.Equal(t, b.corrected, got.corrected, "node %d capture time", id)
			require.Equal(t, b.desired, got.desired, "node %d clock offset", id)
		}
	}

	// Startup pass: the built-in defaults reach existing nodes.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.QueueCameraNameReapply(ctx) }))
	process()
	want := func(id int64, model, raw, upload string) {
		t.Helper()
		got := snap(id)
		require.Equal(t, model, got.model, "node %d camera_model", id)
		require.Equal(t, raw, got.raw, "node %d raw", id)
		require.Equal(t, raw != "", got.hasRaw, "node %d: raw row exists exactly when the name differs", id)
		require.Equal(t, upload, got.upload, "node %d upload_camera_model", id)
	}
	want(n.still.ID, "Osmo Pocket 3", "PP-101", "Osmo Pocket 3")
	want(n.still2.ID, "Osmo Pocket 3", "PP-101", "")
	want(n.video.ID, "Osmo Pocket 3", "OsmoPocket3", "")
	want(n.sony.ID, "AC003", "", "")
	want(n.canon.ID, "Canon EOS R5", "", "")
	want(n.noMake.ID, "OsmoPocket3", "", "") // the DJI defaults are make-bound
	requireTimesUnchanged()

	// A save re-applies through the settings store: the videos are renamed, the
	// stills keep the default.
	entry := []config.CameraName{{Camera: "OsmoPocket3", Name: "Pocket 3"}}
	require.NoError(t, store.Apply(ctx, map[string]any{"cameraNames": entry}, nil, "test"))
	_, err = database.Reader.GetCameraNameReapplyCursor(ctx)
	require.NoError(t, err, "the save queued the re-apply in its own transaction")
	process()
	want(n.still.ID, "Osmo Pocket 3", "PP-101", "Osmo Pocket 3")
	want(n.video.ID, "Pocket 3", "OsmoPocket3", "")
	want(n.noMake.ID, "Pocket 3", "OsmoPocket3", "") // a user entry applies to any make
	requireTimesUnchanged()

	// An entry equal to its camera switches a default off.
	require.NoError(t, store.Apply(ctx, map[string]any{"cameraNames": []config.CameraName{{Camera: "PP-101", Name: "PP-101"}}}, nil, "test"))
	process()
	want(n.still.ID, "PP-101", "", "PP-101")
	want(n.video.ID, "Osmo Pocket 3", "OsmoPocket3", "")
	requireTimesUnchanged()

	// Removing the entries restores the defaults, and the raw names stay.
	require.NoError(t, store.Apply(ctx, nil, []string{"cameraNames"}, "test"))
	process()
	want(n.still.ID, "Osmo Pocket 3", "PP-101", "Osmo Pocket 3")
	want(n.video.ID, "Osmo Pocket 3", "OsmoPocket3", "")
	require.Equal(t, before[n.sony.ID], snap(n.sony.ID))
	requireTimesUnchanged()

	// Invalid input is refused and queues nothing.
	err = store.Apply(ctx, map[string]any{"cameraNames": []config.CameraName{{Camera: "A", Name: "B"}, {Camera: "B", Name: "C"}}}, nil, "test")
	require.Error(t, err)
	require.True(t, errors.Is(err, settings.ErrInvalidInput))
	_, err = database.Reader.GetCameraNameReapplyCursor(ctx)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestWorkerResumesBatchesAfterTheCursor(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "catalogue.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	var ids []int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		for i := range batchSize + 5 {
			name := string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".dng"
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: "dng",
				StorageLocationID: loc.ID, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraMake: sql.NullString{String: "DJI", Valid: true}, CameraModel: sql.NullString{String: "AC003", Valid: true},
			})
			if err != nil {
				return err
			}
			ids = append(ids, node.ID)
		}
		return q.QueueCameraNameReapply(ctx)
	}))
	// One batch, then a crash: the cursor survives and the next pass finishes.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := applyBatch(ctx, q, nil)
		require.EqualValues(t, batchSize, n)
		return err
	}))
	cursor, err := database.Reader.GetCameraNameReapplyCursor(ctx)
	require.NoError(t, err)
	require.Equal(t, ids[batchSize-1], cursor)
	require.NoError(t, Process(ctx, database, func() *cameramodel.Names { return nil }, nil))
	for _, id := range ids {
		node, err := database.Reader.GetMediaNodeByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, "Osmo Action 4", node.CameraModel.String)
	}
}
