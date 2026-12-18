package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A DJI still and a DJI video of one camera store one camera_model, and the
// file's own value is kept as internal:camera_model_raw only when it differs.
func TestScanStoresCanonicalCameraModel(t *testing.T) {
	exiftoolDouble(t)
	database := openTestDB(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	cases := []struct {
		file, tags, wantModel, wantRaw string
	}{
		{"DJI_0001.DNG", "EXIF:Make=DJI\nEXIF:Model=PP-101\n", "Osmo Pocket 3", "PP-101"},
		{"DJI_0002.MP4", "EXIF:Make=DJI\nEXIF:Model=OsmoPocket3\n", "Osmo Pocket 3", "OsmoPocket3"},
		{"IMG_0003.JPG", "EXIF:Make=Canon\nEXIF:Model=Canon EOS R5\n", "Canon EOS R5", ""},
		{"IMG_0004.JPG", "EXIF:Make=Sony\nEXIF:Model=AC003\n", "AC003", ""},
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
		r.FastHash = []string{"bbbbbbbbbbbbbbb1", "bbbbbbbbbbbbbbb2", "bbbbbbbbbbbbbbb3", "bbbbbbbbbbbbbbb4"}[i]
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

// A configured raw name and the canonical name pick the same camera zone,
// whichever of the two the node or the setting carries.
func TestChooseCaptureZoneMatchesRawAndCanonicalModels(t *testing.T) {
	raw := ZoneSettings{Cameras: []config.CameraTimezone{{Camera: "PP-101", Timezone: "Asia/Tokyo"}}, Default: "Europe/Berlin"}
	canon := ZoneSettings{Cameras: []config.CameraTimezone{{Camera: "Osmo Pocket 3", Timezone: "Asia/Tokyo"}}, Default: "Europe/Berlin"}
	for _, c := range []struct {
		name  string
		zs    ZoneSettings
		model string
	}{
		{"raw setting, canonical node", raw, "Osmo Pocket 3"},
		{"canonical setting, raw node", canon, "PP-101"},
		{"raw setting, raw node", raw, "PP-101"},
		{"canonical setting, canonical node", canon, "Osmo Pocket 3"},
		{"video name setting, canonical node", ZoneSettings{Cameras: []config.CameraTimezone{{Camera: "OsmoPocket3", Timezone: "Asia/Tokyo"}}}, "Osmo Pocket 3"},
	} {
		zone, source := ChooseCaptureZone(c.zs, ZoneInput{CameraModel: c.model})
		if zone != "Asia/Tokyo" || source != CaptureTZCamera {
			t.Errorf("%s: zone %q/%q, want Asia/Tokyo/camera", c.name, zone, source)
		}
	}
	if zone, _ := ChooseCaptureZone(raw, ZoneInput{CameraModel: "Osmo Action 4"}); zone == "Asia/Tokyo" {
		t.Error("another camera matched the Osmo Pocket 3 zone")
	}
}
