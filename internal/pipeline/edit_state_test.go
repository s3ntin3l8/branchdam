package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestScanTracksLightCraftSettings follows one photo through ingest: develop
// settings in its sidecar, an export, newer settings, a newer export, and the
// settings removed (docs/curation.md 3.3).
func TestScanTracksLightCraftSettings(t *testing.T) {
	requireTool(t, "exiftool")
	ctx := context.Background()
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	media := makeTaggedFixtureJPEG(t, root)
	sidecar := media[:len(media)-len(filepath.Ext(media))] + ".xmp"
	jpegBytes, err := os.ReadFile(media)
	require.NoError(t, err)

	at := func(n int64) int64 { return 1_700_000_000 + n*1000 }
	writeAt := func(path string, data []byte, mtime int64) {
		require.NoError(t, os.WriteFile(path, data, 0o644))
		require.NoError(t, os.Chtimes(path, time.Unix(mtime, 0), time.Unix(mtime, 0)))
	}
	writeSidecar := func(attr string, mtime int64) {
		writeAt(sidecar, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:lc="http://ns.lightcraft.app/1.0/" `+attr+`/>
 </rdf:RDF>
</x:xmpmeta>
`), mtime)
	}

	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	location := storage.Location{ID: locationID, Name: "edits", RootPath: root, Tier: "TIER2_EXPORTS"}
	scan := func() {
		jobID, err := RunSweep(ctx, deps, location)
		require.NoError(t, err)
		job := waitJobDone(t, database, jobID)
		require.Equal(t, "COMPLETED", job.State, "last_error=%v", job.LastError)
	}
	export := func(name string, mtime int64) {
		path := filepath.Join(root, name)
		writeAt(path, append(append([]byte{}, jpegBytes...), name...), mtime)
		scan()
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			source, err := q.GetLiveNodeByPath(ctx, media)
			if err != nil {
				return err
			}
			target, err := q.GetLiveNodeByPath(ctx, path)
			if err != nil {
				return err
			}
			_, err = q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
				SourceNodeID: source.ID, TargetNodeID: target.ID, RelationshipType: "FINAL_EXPORT",
				Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}))
	}
	state := func() (sqlcgen.GetEditStateRow, bool) {
		row, err := database.Reader.GetEditState(ctx, mustGetLiveNode(t, database, media).ID)
		if errors.Is(err, sql.ErrNoRows) {
			return row, false
		}
		require.NoError(t, err)
		return row, true
	}

	// Settings, no edit.
	writeSidecar(`lc:settings="{&quot;exposure&quot;:1}"`, at(1))
	scan()
	got, ok := state()
	require.True(t, ok)
	assert.Equal(t, at(1), got.SettingsAt)
	assert.Zero(t, got.HasExport)
	rows, err := database.Reader.ListNodeMetadata(ctx, mustGetLiveNode(t, database, media).ID)
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, r.Value, "exposure", "settings are stored in %s/%s", r.Source, r.Key)
	}

	// An edit arrives.
	export("finished.jpg", at(2))
	got, ok = state()
	require.True(t, ok)
	assert.Equal(t, int64(1), got.HasExport)
	assert.Equal(t, at(2), got.ExportedAt)
	assert.LessOrEqual(t, got.SettingsAt, got.ExportedAt)

	// The settings change again: only the sidecar is touched.
	writeSidecar(`lc:settings="{&quot;exposure&quot;:2}"`, at(3))
	scan()
	got, ok = state()
	require.True(t, ok)
	assert.Equal(t, at(3), got.SettingsAt)
	assert.Greater(t, got.SettingsAt, got.ExportedAt)

	// A newer edit clears it.
	export("finished-again.jpg", at(4))
	got, ok = state()
	require.True(t, ok)
	assert.LessOrEqual(t, got.SettingsAt, got.ExportedAt)

	// Empty settings are no edit.
	writeSidecar(`lc:settings=""`, at(5))
	scan()
	_, ok = state()
	assert.False(t, ok)
}

// TestEditStateExports: which linked files count as an export.
func TestEditStateExports(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node := func(name, state string, mtime int64) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, StorageLocationID: locationID, FilePath: "/exports/" + name, FileName: name,
				FileExt: "jpg", MtimeUnix: mtime, IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: state,
			})
			ids[name] = n.ID
			return err
		}
		link := func(from, to, kind, resolver string) error {
			_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[from], TargetNodeID: ids[to], RelationshipType: kind,
				Confidence: 1, Tier: 1, Resolver: resolver, EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		}
		for _, name := range []string{"raw", "camera", "from-camera", "copied", "immich", "resaved", "old", "published", "published-copy"} {
			state := "ACTIVE"
			if name == "old" {
				state = "ARCHIVED"
			}
			if err := node(name, state, 200); err != nil {
				return err
			}
		}
		for _, name := range []string{"raw", "copied", "resaved", "published"} {
			if _, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
				App: "luminar-neo", CatalogKey: "k", NodeID: ids[name], EditedAt: sql.NullInt64{Int64: 100, Valid: true},
			}); err != nil {
				return err
			}
		}
		if err := q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
			ID: ids["old"], SupersededBy: sql.NullInt64{Int64: ids["from-camera"], Valid: true},
		}); err != nil {
			return err
		}
		for _, l := range [][4]string{
			{"raw", "camera", "CAMERA_PAIR", "test"},
			{"camera", "from-camera", "FINAL_EXPORT", "test"},
			{"copied", "immich", "FINAL_EXPORT", "immich_export"},
			{"resaved", "old", "DERIVED_FROM", "test"},
			{"published", "published-copy", "FINAL_EXPORT", "test"},
		} {
			if err := link(l[0], l[1], l[2], l[3]); err != nil {
				return err
			}
		}
		copy, err := q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: ids["published"], Path: "/exports/published-copy", Method: "COPY", State: "PENDING",
		})
		if err != nil {
			return err
		}
		return q.SetPublishedCopyPublished(ctx, sqlcgen.SetPublishedCopyPublishedParams{
			ID: copy.ID, Method: "COPY", CopyNodeID: sql.NullInt64{Int64: ids["published-copy"], Valid: true},
		})
	}))
	// A camera pair partner's export counts, neither an Immich copy nor a
	// published copy does, and a re-saved export counts as its latest version.
	for name, exported := range map[string]int64{"raw": 1, "copied": 0, "resaved": 1, "published": 0} {
		row, err := database.Reader.GetEditState(ctx, ids[name])
		require.NoError(t, err, name)
		assert.Equal(t, exported, row.HasExport, name)
	}
}
