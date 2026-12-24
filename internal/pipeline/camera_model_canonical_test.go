package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A DJI still and a DJI video of one camera store one camera_model, and the
// file's own value is kept as internal:camera_model_raw only when it differs.
func TestScanStoresCanonicalCameraModel(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	exiftoolDouble(t)
	database := openTestDB(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	deps.CameraNames = func() *cameramodel.Names {
		return cameramodel.New([]config.CameraName{{Camera: "X100V", Name: "Fuji X100V"}})
	}
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	cases := []struct {
		file, tags, wantModel, wantRaw string
	}{
		{"DJI_0001.DNG", "EXIF:Make=DJI\nEXIF:Model=PP-101\n", "Osmo Pocket 3", "PP-101"},
		{"DJI_0002.MP4", "EXIF:Make=DJI\nEXIF:Model=OsmoPocket3\n", "Osmo Pocket 3", "OsmoPocket3"},
		{"IMG_0003.JPG", "EXIF:Make=Canon\nEXIF:Model=Canon EOS R5\n", "Canon EOS R5", ""},
		{"IMG_0004.JPG", "EXIF:Make=Sony\nEXIF:Model=AC003\n", "AC003", ""},
		// No make: the DJI defaults are make-bound, so the code stays as read.
		{"IMG_0005.DNG", "EXIF:Model=AC003\n", "AC003", ""},
		{"IMG_0006.JPG", "EXIF:Make=FUJIFILM\nEXIF:Model=X100V\n", "Fuji X100V", "X100V"},
	}
	for i, c := range cases {
		path := filepath.Join(root, c.file)
		writeFile(t, path, c.tags)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		r, err := processFile(ctx, deps, loc, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}, false)
		if err != nil {
			t.Fatalf("%s: processFile: %v", c.file, err)
		}
		r.FastHash = fmt.Sprintf("bbbbbbbbbbbbbbb%d", i+1)
		if _, err := Commit(ctx, database, locationID, []Result{*r}, 0); err != nil {
			t.Fatalf("%s: Commit: %v", c.file, err)
		}
		node := mustGetLiveNode(t, database, path)
		if node.CameraModel.String != c.wantModel {
			t.Errorf("%s: camera_model = %q, want %q", c.file, node.CameraModel.String, c.wantModel)
		}
		rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, found := "", false
		for _, row := range rows {
			if row.Source == "internal" && row.Key == cameramodel.RawKey {
				raw, found = row.Value, true
			}
		}
		if found != (c.wantRaw != "") || raw != c.wantRaw {
			t.Errorf("%s: %s = %q (present %v), want %q", c.file, cameramodel.RawKey, raw, found, c.wantRaw)
		}
	}
}

// A configured model matches a node by the name it is stored under or by the
// model its file reported (internal:camera_model_raw).
func TestChooseCaptureZoneMatchesStoredAndRawModels(t *testing.T) {
	t.Parallel()
	cfg := func(camera string) ZoneSettings {
		return ZoneSettings{Cameras: []config.CameraTimezone{{Camera: camera, Timezone: "Asia/Tokyo"}}, Default: "Europe/Berlin"}
	}
	for _, c := range []struct {
		name   string
		zs     ZoneSettings
		in     ZoneInput
		wantTZ string
	}{
		{"raw setting, node stored under mapped name", cfg("PP-101"), ZoneInput{CameraModel: "Osmo Pocket 3", CameraModelRaw: "PP-101"}, "Asia/Tokyo"},
		{"mapped-name setting", cfg("Osmo Pocket 3"), ZoneInput{CameraModel: "Osmo Pocket 3", CameraModelRaw: "PP-101"}, "Asia/Tokyo"},
		{"video name setting", cfg("OsmoPocket3"), ZoneInput{CameraModel: "Osmo Pocket 3", CameraModelRaw: "OsmoPocket3"}, "Asia/Tokyo"},
		{"unmapped node", cfg("PP-101"), ZoneInput{CameraModel: "PP-101"}, "Asia/Tokyo"},
		// The stills' code does not match the other raw name of one camera.
		{"another raw name of the same camera", cfg("OsmoPocket3"), ZoneInput{CameraModel: "Osmo Pocket 3", CameraModelRaw: "PP-101"}, "Europe/Berlin"},
		{"another camera", cfg("PP-101"), ZoneInput{CameraModel: "Osmo Action 4", CameraModelRaw: "AC003"}, "Europe/Berlin"},
	} {
		zone, _ := ChooseCaptureZone(c.zs, c.in)
		if zone != c.wantTZ {
			t.Errorf("%s: zone %q, want %q", c.name, zone, c.wantTZ)
		}
	}
}

// When a rescan removes the raw row, the applied clock offset follows the view
// (it no longer matches the raw-keyed offset) instead of staying stale.
func TestRefreshRawModelClockOffsetAfterRawRowRemoved(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/a.dng", FileName: "a.dng", FileExt: "dng", Size: 1, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa", CameraModel: "Osmo Pocket 3"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/a.dng")
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpsertCameraClockOffset(ctx, sqlcgen.UpsertCameraClockOffsetParams{Camera: "PP-101", OffsetSeconds: 60}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "internal", Key: cameramodel.RawKey, Value: "PP-101"}); err != nil {
			return err
		}
		if err := refreshRawModelClockOffset(ctx, q, node.ID); err != nil {
			return err
		}
		got, err := q.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			return err
		}
		if got.CaptureClockOffsetSeconds != 60 {
			t.Errorf("offset with raw row = %d, want 60", got.CaptureClockOffsetSeconds)
		}
		if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: node.ID, Source: "internal", Key: cameramodel.RawKey}); err != nil {
			return err
		}
		return refreshRawModelClockOffset(ctx, q, node.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CaptureClockOffsetSeconds != 0 {
		t.Errorf("offset after raw row removed = %d, want 0", got.CaptureClockOffsetSeconds)
	}
}
