package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestVideoCameraIdentityFromContainerTags covers #726 through the real
// scan path: processFile probes the clip with (a double of) exiftool and
// Commit persists the result. A DJI clip with no EXIF block gets
// camera_model from its QuickTime:Encoder on insert, and an Android clip
// already indexed without one picks camera_model and camera_serial up on
// its next touched pass.
func TestVideoCameraIdentityFromContainerTags(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	exiftoolDouble(t) // before scanTestDeps' probe.New() resolves exiftool
	database := openTestDB(t)
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	if !deps.Prober.HasExiftool() {
		t.Fatal("the exiftool double was not picked up on PATH")
	}
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	probeFile := func(path string) Result {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		r, err := processFile(ctx, deps, loc, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}, false)
		if err != nil {
			t.Fatalf("processFile %s: %v", path, err)
		}
		return *r
	}

	t.Run("new DJI clip", func(t *testing.T) {
		path := filepath.Join(root, "DJI_0001.MP4")
		writeFile(t, path, "QuickTime:Encoder=DJI NEO2\nQuickTime:Category=pb_file:dvtm_NEO2.proto;model_name:FC9470;\n")
		r := probeFile(path)
		if stats, err := Commit(ctx, database, locationID, []Result{r}, 0); err != nil {
			t.Fatalf("Commit: %v", err)
		} else if stats.Inserted != 1 {
			t.Fatalf("stats = %+v, want Inserted=1", stats)
		}
		got := mustGetLiveNode(t, database, path)
		if got.CameraModel.String != "Neo 2" {
			t.Errorf("camera_model = %q, want Neo 2", got.CameraModel.String)
		}
	})

	t.Run("existing Android clip on its next touched pass", func(t *testing.T) {
		path := filepath.Join(root, "PXL_0001.mp4")
		writeFile(t, path, "QuickTime:AndroidManufacturer=Google\nQuickTime:AndroidModel=Pixel 10 Pro Fold\nMakerNotes:SerialNumber=PX-42\n")
		r := probeFile(path)

		// Pass 1: the node as an older build indexed it, before #726 --
		// no camera identity at all.
		before := r
		before.CameraModel, before.Make, before.SerialNumber = "", "", ""
		if stats, err := Commit(ctx, database, locationID, []Result{before}, 0); err != nil {
			t.Fatalf("Commit (pass 1): %v", err)
		} else if stats.Inserted != 1 {
			t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
		}
		if n := mustGetLiveNode(t, database, path); n.CameraModel.Valid || n.CameraSerial.Valid {
			t.Fatalf("pre-condition broken: camera columns already set (%+v)", n)
		}

		// Pass 2: same bytes, now probed with the fallbacks.
		stats, err := Commit(ctx, database, locationID, []Result{r}, 0)
		if err != nil {
			t.Fatalf("Commit (pass 2): %v", err)
		}
		if stats.Touched != 1 || stats.PromotedColumnsRefreshed != 1 {
			t.Fatalf("pass 2: stats = %+v, want Touched=1 PromotedColumnsRefreshed=1", stats)
		}
		got := mustGetLiveNode(t, database, path)
		if got.CameraModel.String != "Pixel 10 Pro Fold" {
			t.Errorf("camera_model = %q, want Pixel 10 Pro Fold", got.CameraModel.String)
		}
		if got.CameraSerial.String != "PX-42" {
			t.Errorf("camera_serial = %q, want PX-42", got.CameraSerial.String)
		}
	})
}
