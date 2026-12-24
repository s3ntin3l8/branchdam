package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// embeddedPickOf is the node's embedded pick value, "" when it has no row.
func embeddedPickOf(t *testing.T, database *db.DB, path string) string {
	t.Helper()
	rows, err := database.Reader.ListAssetFields(context.Background(), mustGetLiveNode(t, database, path).ID)
	if err != nil {
		t.Fatalf("ListAssetFields: %v", err)
	}
	for _, r := range rows {
		if r.Field == fields.Pick && r.Source == fields.SourceEmbedded {
			return r.Value
		}
	}
	return ""
}

func TestCommitProjectsEmbeddedPick(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	cases := []struct {
		name string
		raw  map[string]string
		want string
	}{
		{"pick", map[string]string{"XMP:Flag": "pick"}, "pick"},
		{"reject", map[string]string{"XMP:Flag": "reject"}, "reject"},
		{"none", map[string]string{"XMP:Flag": "none"}, ""},
		{"other", map[string]string{"XMP:Flag": "maybe"}, ""},
		{"rating-minus-one", map[string]string{"XMP:Rating": "-1"}, "reject"},
		{"flag-beats-rating", map[string]string{"XMP:Flag": "pick", "XMP:Rating": "-1"}, "pick"},
		{"none-with-rating-minus-one", map[string]string{"XMP:Flag": "none", "XMP:Rating": "-1"}, "reject"},
		{"rated", map[string]string{"XMP:Rating": "3"}, ""},
	}
	for i, c := range cases {
		path := "/exports/" + c.name + ".jpg"
		result := Result{
			Path: path, FileName: c.name + ".jpg", FileExt: "jpg", Size: 100, ModTime: time.Unix(1_700_000_000, 0),
			FastHash: "aaaaaaaaaaaaaaa" + string(rune('0'+i)), ExifRaw: c.raw, ExifProbed: true,
		}
		if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
			t.Fatalf("%s: Commit: %v", c.name, err)
		}
		if got := embeddedPickOf(t, database, path); got != c.want {
			t.Errorf("%s: pick = %q, want %q", c.name, got, c.want)
		}
	}

	// The file loses its flag: the next probed pass drops the row.
	again := Result{
		Path: "/exports/pick.jpg", FileName: "pick.jpg", FileExt: "jpg", Size: 100, ModTime: time.Unix(1_700_000_000, 0),
		FastHash: "aaaaaaaaaaaaaaa0", ExifProbed: true,
	}
	if _, err := Commit(ctx, database, locationID, []Result{again}, 0); err != nil {
		t.Fatalf("Commit (flag removed): %v", err)
	}
	if got := embeddedPickOf(t, database, "/exports/pick.jpg"); got != "" {
		t.Errorf("pick after the flag was removed = %q, want no row", got)
	}

	// The rating field keeps the file's -1.
	rows, err := database.Reader.ListAssetFields(ctx, mustGetLiveNode(t, database, "/exports/rating-minus-one.jpg").ID)
	if err != nil {
		t.Fatal(err)
	}
	var rating string
	for _, r := range rows {
		if r.Field == fields.Rating {
			rating = r.Value
		}
	}
	if rating != "-1" {
		t.Errorf("rating = %q, want -1", rating)
	}
}

// TestScanReadsLightCraftFlag: a real exiftool read of an lc:flag sidecar
// reaches the pick field as XMP:Flag.
func TestScanReadsLightCraftFlag(t *testing.T) {
	requireTool(t, "exiftool")
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	media := makeTaggedFixtureJPEG(t, root)
	sidecar := media[:len(media)-len(filepath.Ext(media))] + ".xmp"
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:lc="http://ns.lightcraft.app/1.0/" lc:flag="reject"/>
 </rdf:RDF>
</x:xmpmeta>
`
	if err := os.WriteFile(sidecar, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	jobID, err := RunScan(context.Background(), deps, storage.Location{ID: locationID, Name: "pick", RootPath: root, Tier: "TIER2_EXPORTS"})
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %q (last_error=%v)", job.State, job.LastError)
	}
	if v, err := database.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
		NodeID: mustGetLiveNode(t, database, media).ID, Source: "exiftool", Key: "XMP:Flag",
	}); err != nil || v != "reject" {
		t.Fatalf("XMP:Flag = %q, %v; want reject", v, err)
	}
	if got := embeddedPickOf(t, database, media); got != "reject" {
		t.Errorf("pick = %q, want reject", got)
	}
}
