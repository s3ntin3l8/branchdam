package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestOwnSidecarIsNotIngestedAsEmbedded is the loop-break of the sidecar
// write-back (#745): a sidecar branchDAM wrote and nobody changed since adds
// no embedded tags or fields, but the moment another tool edits it, its
// values are ingested as embedded like any third-party sidecar's.
func TestOwnSidecarIsNotIngestedAsEmbedded(t *testing.T) {
	t.Parallel()
	exiftool := requireTool(t, "exiftool")
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := makeTaggedFixtureJPEG(t, root)
	sidecar := media + ".xmp"
	doc := metadata.Sidecar{NodeID: 1, Owned: true, Rating: "4", Label: "Red", Tags: []string{"river"}}.XMP()
	if err := os.WriteFile(sidecar, doc, 0o644); err != nil {
		t.Fatal(err)
	}

	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "own-sidecar-test", RootPath: root, Tier: "TIER2_EXPORTS"}
	ctx := context.Background()
	run := func(sweep bool) {
		t.Helper()
		var jobID int64
		var err error
		if sweep {
			jobID, err = RunSweep(ctx, deps, loc)
		} else {
			jobID, err = RunScan(ctx, deps, loc)
		}
		if err != nil {
			t.Fatal(err)
		}
		if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" || job.FilesFailed != 0 {
			t.Fatalf("scan failed: %+v", job)
		}
	}
	embedded := func() (tags map[string]string, fields map[string]string) {
		t.Helper()
		node := mustGetLiveNode(t, database, media)
		rows, err := database.Reader.ListAssetTags(ctx, node.ID)
		if err != nil {
			t.Fatal(err)
		}
		tags = map[string]string{}
		for _, row := range rows {
			tags[row.Tag] = row.Source
		}
		ids, _ := json.Marshal([]int64{node.ID})
		frows, err := database.Reader.ListEmbeddedAssetFields(ctx, string(ids))
		if err != nil {
			t.Fatal(err)
		}
		fields = map[string]string{}
		for _, row := range frows {
			fields[row.Field] = row.Value
		}
		return tags, fields
	}

	run(false)
	run(false) // a re-scan changes nothing either
	tags, fields := embedded()
	if len(tags) != 0 {
		t.Errorf("tags after scanning a branchDAM-written sidecar = %v, want none", tags)
	}
	if len(fields) != 0 {
		t.Errorf("embedded fields after scanning a branchDAM-written sidecar = %v, want none", fields)
	}

	// Another tool edits the sidecar's rating: the hash no longer matches.
	waitForNextSecond(t)
	if out, err := exec.Command(exiftool, "-overwrite_original", "-XMP-xmp:Rating=2", sidecar).CombinedOutput(); err != nil {
		t.Fatalf("edit sidecar: %v\n%s", err, out)
	}
	run(true)
	tags, fields = embedded()
	if fields["rating"] != "2" {
		t.Errorf("embedded rating after an external edit = %q, want 2 (fields %v)", fields["rating"], fields)
	}
	if tags["river"] != "embedded" {
		t.Errorf("tags after an external edit = %v, want river as embedded", tags)
	}
}
