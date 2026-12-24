package pipeline

import (
	"context"
	"testing"
	"time"
)

// TestCommitProjectsEmbeddedKeywords: a new node's file keywords become
// embedded tags in the commit transaction, and a touched node whose
// keywords changed is re-projected.
func TestCommitProjectsEmbeddedKeywords(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/kw.jpg", FileName: "kw.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee",
		ExifProbed: true,
		ExifRaw: map[string]string{
			"XMP:Subject":             `["Sunset","Beach"]`,
			"XMP:HierarchicalSubject": `["Places|Portugal|Lisbon"]`,
		},
	}
	tagsOf := func() map[string]string {
		t.Helper()
		node := mustGetLiveNode(t, database, "/kw.jpg")
		rows, err := database.Reader.ListAssetTags(ctx, node.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, row := range rows {
			out[row.Tag] = row.Source
		}
		return out
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatal(err)
	}
	got := tagsOf()
	if len(got) != 3 || got["sunset"] != "embedded" || got["beach"] != "embedded" || got["lisbon"] != "embedded" {
		t.Fatalf("tags after insert = %v", got)
	}

	result.ExifRaw = map[string]string{
		"XMP:Subject":             `["Sunset"]`,
		"XMP:HierarchicalSubject": `["Places|Portugal|Lisbon"]`,
	}
	stats, err := Commit(ctx, database, locationID, []Result{result}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Touched != 1 {
		t.Fatalf("stats = %+v, want Touched=1", stats)
	}
	got = tagsOf()
	if len(got) != 2 || got["beach"] != "" {
		t.Fatalf("tags after the keyword was removed = %v", got)
	}

	// The file loses a whole keyword key: its tags go with it.
	result.ExifRaw = map[string]string{"XMP:Subject": `["Sunset"]`}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatal(err)
	}
	got = tagsOf()
	if len(got) != 1 || got["sunset"] != "embedded" {
		t.Fatalf("tags after XMP:HierarchicalSubject was removed = %v", got)
	}

	// A pass without exiftool output (exiftool absent or failing) deletes
	// nothing.
	result.ExifRaw = nil
	result.ExifProbed = false
	result.Make = ""
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatal(err)
	}
	if got = tagsOf(); len(got) != 1 {
		t.Fatalf("tags after a probe-less pass = %v", got)
	}

	// exiftool ran and reported nothing allowlisted: the keywords were the
	// file's only allowlisted tags and are gone now, so their tags go too.
	result.ExifProbed = true
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatal(err)
	}
	if got = tagsOf(); len(got) != 0 {
		t.Fatalf("tags after a probe that reported no keywords = %v", got)
	}
}
