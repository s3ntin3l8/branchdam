package pipeline

import (
	"log/slog"
	"os"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// The container's turn is stored under its own key, never as an EXIF tag, and
// not at all beside an EXIF orientation.
func TestProbeFileRecordsContainerOrientation(t *testing.T) {
	// Only exiftool is needed: no pixel is decoded here.
	if !probe.New().HasExiftool() {
		if os.Getenv("BRANCHDAM_REQUIRE_PROBE_TOOLS") != "" {
			t.Fatal("exiftool not installed")
		}
		t.Skip("exiftool not installed")
	}
	for _, tc := range []struct {
		path, exif, container string
	}{
		{"../probe/testdata/heic_grid_irot.heic", "", "6"},
		{"../probe/testdata/heic_grid.heic", "3", ""},
	} {
		result := &Result{FileExt: "heic"}
		probeFile(t.Context(), ScanDeps{Prober: probe.New()}, indexer.Record{Path: tc.path}, result, false)
		if got := exifMetadata(*result)["EXIF:Orientation"]; got != tc.exif {
			t.Errorf("%s: EXIF:Orientation = %q, want %q", tc.path, got, tc.exif)
		}
		if got := internalMetadata(*result)[probe.ContainerOrientationMetadataKey]; got != tc.container {
			t.Errorf("%s: container orientation = %q, want %q", tc.path, got, tc.container)
		}
	}
}

// A re-read that no longer derives the container's turn drops the stored row.
func TestReconcileDropsStaleContainerOrientation(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "a", RootPath: "/a", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "stale-irot", StorageLocationID: loc.ID, FilePath: "/a/x.heic", FileName: "x.heic",
			FileExt: "heic", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		log := slog.New(slog.DiscardHandler)
		for _, step := range []struct {
			result Result
			want   string
		}{
			{Result{ContainerOrientation: 6, ExifProbed: true}, "6"},
			{Result{}, "6"}, // exiftool did not run
			{Result{ExifProbed: true, ContainerOrientationUnknown: true}, "6"},
			{Result{ExifProbed: true}, ""},
		} {
			step.result.FileExt = "heic"
			if err := reconcileAllMetadata(ctx, q, node, step.result, nil, log); err != nil {
				return err
			}
			rows, err := metadataByKey(ctx, q, node.ID)
			if err != nil {
				return err
			}
			if got := rows[metadataRowKey{"internal", probe.ContainerOrientationMetadataKey}]; got != step.want {
				t.Errorf("after %+v: row = %q, want %q", step.result, got, step.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The inherit-metadata re-read (PersistExifMetadata) drops the row too.
func TestPersistExifMetadataDropsStaleContainerOrientation(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()
	var nodeID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "a", RootPath: "/a", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "persist-irot", StorageLocationID: loc.ID, FilePath: "/a/x.heic", FileName: "x.heic",
			FileExt: "heic", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		nodeID = node.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		exif probe.ExifResult
		want string
	}{
		{probe.ExifResult{ContainerOrientation: 6}, "6"},
		{probe.ExifResult{ContainerOrientationUnknown: true}, "6"},
		{probe.ExifResult{}, ""},
	} {
		if err := PersistExifMetadata(ctx, database, nodeID, &step.exif, nil); err != nil {
			t.Fatal(err)
		}
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			rows, err := metadataByKey(ctx, q, nodeID)
			if got := rows[metadataRowKey{"internal", probe.ContainerOrientationMetadataKey}]; got != step.want {
				t.Errorf("after %+v: row = %q, want %q", step.exif, got, step.want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}
