package pipeline

import (
	"context"
	"testing"
	"time"
)

// TestSameContentTouchesNotDuplicates: re-scanning a file whose content
// hasn't changed must not create a second node.
func TestSameContentTouchesNotDuplicates(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	for i := 0; i < 2; i++ {
		stats, err := Commit(ctx, database, locationID, []Result{
			{Path: "/x/stable.jpg", FileName: "stable.jpg", FileExt: "jpg", Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff"},
		}, 0)
		if err != nil {
			t.Fatalf("Commit (pass %d): %v", i, err)
		}
		if i == 0 && stats.Inserted != 1 {
			t.Fatalf("pass 0: stats = %+v, want Inserted=1", stats)
		}
		if i == 1 && stats.Touched != 1 {
			t.Fatalf("pass 1: stats = %+v, want Touched=1", stats)
		}
	}

	node := mustGetLiveNode(t, database, "/x/stable.jpg")
	if node.ID == 0 {
		t.Fatal("no live node found")
	}
}

func TestSameContentTouchDoesNotDuplicateMetadata(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
		Make: "CANON",
		ExifRaw: map[string]string{
			"EXIF:ISO":   "100",
			"XMP:Rating": "5",
		},
	}
	for i := 0; i < 2; i++ {
		stats, err := Commit(ctx, database, locationID, []Result{result}, 0)
		if err != nil {
			t.Fatalf("Commit (pass %d): %v", i, err)
		}
		if i == 0 && stats.Inserted != 1 {
			t.Fatalf("pass 0: stats = %+v, want Inserted=1", stats)
		}
		if i == 1 && stats.Touched != 1 {
			t.Fatalf("pass 1: stats = %+v, want Touched=1", stats)
		}
	}

	node := mustGetLiveNode(t, database, "/stable.jpg")
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("metadata rows = %d, want 3 (EXIF:Make, EXIF:ISO, XMP:Rating -- one set, not duplicated)", len(rows))
	}
}

// TestTouchBackfillsMetadataForProbelessFirstScan backs #86: a node first
// indexed while exiftool/ffprobe were absent from PATH stays metadata-less
// forever under its unchanged fast_hash unless the touched branch itself
// persists metadata -- installing the binaries and rescanning must
// backfill it, not require a content change. Unlike
// TestSameContentTouchDoesNotDuplicateMetadata (which starts with metadata
// present both passes and so passes regardless of whether the touched
// branch does anything), this starts with none and asserts the second pass
// adds it.
func TestTouchBackfillsMetadataForProbelessFirstScan(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	bare := Result{Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg", Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff"}
	stats, err := Commit(ctx, database, locationID, []Result{bare}, 0)
	if err != nil {
		t.Fatalf("Commit (initial, probe-less): %v", err)
	}
	if stats.Inserted != 1 {
		t.Fatalf("stats = %+v, want Inserted=1", stats)
	}
	node := mustGetLiveNode(t, database, "/stable.jpg")
	if rows, err := database.Reader.ListNodeMetadata(ctx, node.ID); err != nil {
		t.Fatalf("ListNodeMetadata (initial): %v", err)
	} else if len(rows) != 0 {
		t.Fatalf("initial metadata rows = %d, want 0 (simulating a probe-less first scan)", len(rows))
	}

	withProbeData := bare
	withProbeData.Make = "CANON"
	withProbeData.ExifRaw = map[string]string{"EXIF:ISO": "100"}
	stats, err = Commit(ctx, database, locationID, []Result{withProbeData}, 0)
	if err != nil {
		t.Fatalf("Commit (touched, with probe data): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("stats = %+v, want Touched=1", stats)
	}
	if stats.MetadataWritten != 2 {
		t.Fatalf("stats = %+v, want MetadataWritten=2 (EXIF:Make, EXIF:ISO -- the backfill pass genuinely writes)", stats)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata (after touched backfill): %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("metadata rows after backfill = %d, want 2 (EXIF:Make, EXIF:ISO)", len(rows))
	}
}

// TestTouchWithUnchangedMetadataWritesNothing pins the all-unchanged case: a
// touched (unchanged fast_hash) node whose derived metadata is identical to
// what's already stored must report zero rows written on that pass, and its
// values must stay correct. Stats.MetadataWritten is the oracle --
// node_metadata has no updated_at column and #85 removed the raw-handle test
// escape hatch, so there is no other way to observe "no write happened" from
// outside the package.
//
// This test alone does NOT discriminate pre-#105 code from the fix: a
// counter that's simply never wired up would also read 0 here. The actual
// regression guards -- verified to fail against pre-#105's commit.go/
// watcher.go -- are TestTouchWithChangedMetadataWritesOnlyTheDelta (proves
// only the genuinely-changed key is written, not the whole set) and
// TestTouchBackfillsMetadataForProbelessFirstScan's MetadataWritten==2
// assertion (proves a real backfill pass is counted at all). This test's
// job is the mirror-image sanity check once those two establish the counter
// is real: an unchanged pass through the same reconcileAllMetadata code
// path is 0, not some nonzero leftover.
func TestTouchWithUnchangedMetadataWritesNothing(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
		Make:    "CANON",
		ExifRaw: map[string]string{"EXIF:ISO": "100"},
	}
	stats, err := Commit(ctx, database, locationID, []Result{result}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	}
	// insertNewNode still goes through persistAllMetadata unconditionally (a
	// brand-new node can never have prior rows, so a pre-read/diff would be
	// pure overhead) -- MetadataWritten only accumulates on the
	// reconcileAllMetadata (touched/rebase) paths, so it's 0 here regardless.
	if stats.Inserted != 1 || stats.MetadataWritten != 0 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1, MetadataWritten=0", stats)
	}

	// Pass 2: identical Result, same content, same metadata -- the ordinary
	// "re-scan an unchanged file" case.
	stats, err = Commit(ctx, database, locationID, []Result{result}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("pass 2: stats = %+v, want Touched=1", stats)
	}
	if stats.MetadataWritten != 0 {
		t.Fatalf("pass 2: stats = %+v, want MetadataWritten=0 (nothing changed)", stats)
	}

	node := mustGetLiveNode(t, database, "/stable.jpg")
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("metadata rows = %d, want 2 (values still correct)", len(rows))
	}
}

// TestTouchWithChangedMetadataWritesOnlyTheDelta: a genuinely changed value
// (e.g. an XMP:Rating edited outside this pipeline) must still be written on
// a touched pass -- #105's diff must not become a "skip metadata on touch"
// regression of #86's fix. Only the changed key should count toward
// MetadataWritten, not the whole set.
func TestTouchWithChangedMetadataWritesOnlyTheDelta(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	first := Result{
		Path: "/rated.jpg", FileName: "rated.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
		Make:    "CANON",
		ExifRaw: map[string]string{"EXIF:ISO": "100", "XMP:Rating": "3"},
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	} else if stats.Inserted != 1 || stats.MetadataWritten != 0 {
		// insertNewNode uses persistAllMetadata, not the counted
		// reconcileAllMetadata path -- see TestTouchWithUnchangedMetadataWritesNothing.
		t.Fatalf("pass 1: stats = %+v, want Inserted=1, MetadataWritten=0", stats)
	}

	changed := first
	changed.ExifRaw = map[string]string{"EXIF:ISO": "100", "XMP:Rating": "5"} // only the rating changed
	stats, err := Commit(ctx, database, locationID, []Result{changed}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched, changed rating): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("pass 2: stats = %+v, want Touched=1", stats)
	}
	if stats.MetadataWritten != 1 {
		t.Fatalf("pass 2: stats = %+v, want MetadataWritten=1 (only XMP:Rating changed)", stats)
	}

	node := mustGetLiveNode(t, database, "/rated.jpg")
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := make(map[string]string, len(rows))
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	if got["XMP:Rating"] != "5" {
		t.Errorf("XMP:Rating = %q, want %q (updated)", got["XMP:Rating"], "5")
	}
	if got["EXIF:ISO"] != "100" {
		t.Errorf("EXIF:ISO = %q, want %q (unchanged)", got["EXIF:ISO"], "100")
	}
}

// TestTouchRefreshesPromotedColumnsWhenValueDiffers backs #197: a node whose
// freshly-probed promoted EXIF/XMP values differ from what's stored must have
// its media_nodes columns refreshed on the Touched branch. Before #188 this
// happened incidentally -- an in-place metadata write (inherit-metadata)
// changed fast_hash, the next scan version-collided, and insertNewNode
// repopulated the columns from the freshly-probed file. #188 made the node
// touch instead, and the touch's backfill (reconcileAllMetadata) only wrote
// node_metadata; without this fix a XMP-xmpMM:DerivedFromDocumentID written by
// inherit-metadata would never reach media_nodes.derived_from_id. This test
// models exactly that: pass 1 indexes the file probe-less, pass 2 touches it
// (same fast_hash -- the #188 refresh made the DB and file agree) carrying the
// inherited identity tags.
func TestTouchRefreshesPromotedColumnsWhenValueDiffers(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	first := Result{
		Path: "/inherit/child.jpg", FileName: "child.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, probe-less insert): %v", err)
	} else if stats.Inserted != 1 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
	}
	node := mustGetLiveNode(t, database, "/inherit/child.jpg")
	if node.DerivedFromID.Valid || node.CameraModel.Valid {
		t.Fatalf("pre-condition broken: node already has promoted columns set (%+v)", node)
	}

	// Pass 2: same content, seen again -- but the file's XMP now carries the
	// identity tags inherit-metadata wrote into it (DerivedFrom = parent
	// node_uuid, plus Model/LensModel/SerialNumber/DocumentIDs/CapturedAt --
	// the last one is #204: captured_at_unix refreshes on this same branch).
	capturedAt := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	second := first
	second.DerivedFromID = "uuid-parent"
	second.OriginalDocumentID = "orig-doc-xyz"
	second.DocumentID = "doc-abc-123"
	second.CameraModel = "ILCE-7M4"
	second.LensModel = "FE 24-70mm F2.8 GM"
	second.SerialNumber = "1234567"
	second.CapturedAt = &capturedAt
	stats, err := Commit(ctx, database, locationID, []Result{second}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("pass 2: stats = %+v, want Touched=1", stats)
	}
	if stats.PromotedColumnsRefreshed != 1 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=1", stats)
	}

	got := mustGetLiveNode(t, database, "/inherit/child.jpg")
	if got.ID != node.ID {
		t.Fatalf("node id changed %d -> %d (must be a touch, not a version collision)", node.ID, got.ID)
	}
	if got.DerivedFromID.String != "uuid-parent" {
		t.Errorf("derived_from_id = %q, want %q (the inherited XMP-xmpMM:DerivedFromDocumentID must reach the promoted column)", got.DerivedFromID.String, "uuid-parent")
	}
	if got.CameraModel.String != "ILCE-7M4" {
		t.Errorf("camera_model = %q, want ILCE-7M4", got.CameraModel.String)
	}
	if got.LensModel.String != "FE 24-70mm F2.8 GM" {
		t.Errorf("lens_model = %q, want FE 24-70mm F2.8 GM", got.LensModel.String)
	}
	if got.CameraSerial.String != "1234567" {
		t.Errorf("camera_serial = %q, want 1234567", got.CameraSerial.String)
	}
	if got.OriginalDocumentID.String != "orig-doc-xyz" {
		t.Errorf("original_document_id = %q, want orig-doc-xyz", got.OriginalDocumentID.String)
	}
	if got.DocumentID.String != "doc-abc-123" {
		t.Errorf("document_id = %q, want doc-abc-123", got.DocumentID.String)
	}
	if !got.CapturedAtUnix.Valid || got.CapturedAtUnix.Int64 != capturedAt.Unix() {
		t.Errorf("captured_at_unix = %+v, want Valid with %d (%s)", got.CapturedAtUnix, capturedAt.Unix(), capturedAt)
	}
}

// TestTouchPromotedColumnsCapturedAtNullToValue backs #204's literal
// symptom: a node indexed before exiftool derived a capture time (or before
// inherit-metadata copied one in) has captured_at_unix NULL; the next
// Touched pass with a non-nil CapturedAt must promote it, exactly like the
// six sibling columns.
func TestTouchPromotedColumnsCapturedAtNullToValue(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	first := Result{
		Path: "/timeless.jpg", FileName: "timeless.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "cccccccccccccccc",
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, probe-less insert): %v", err)
	} else if stats.Inserted != 1 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
	}
	node := mustGetLiveNode(t, database, "/timeless.jpg")
	if node.CapturedAtUnix.Valid {
		t.Fatalf("pre-condition broken: captured_at_unix already set (%+v)", node.CapturedAtUnix)
	}

	capturedAt := time.Date(2026, 3, 4, 8, 0, 0, 0, time.UTC)
	second := first
	second.CapturedAt = &capturedAt
	stats, err := Commit(ctx, database, locationID, []Result{second}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("pass 2: stats = %+v, want Touched=1", stats)
	}
	if stats.PromotedColumnsRefreshed != 1 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=1", stats)
	}

	got := mustGetLiveNode(t, database, "/timeless.jpg")
	if got.ID != node.ID {
		t.Fatalf("node id changed %d -> %d (must be a touch, not a version collision)", node.ID, got.ID)
	}
	if !got.CapturedAtUnix.Valid || got.CapturedAtUnix.Int64 != capturedAt.Unix() {
		t.Errorf("captured_at_unix = %+v, want Valid with %d (%s)", got.CapturedAtUnix, capturedAt.Unix(), capturedAt)
	}
}

// TestTouchPromotedColumnsCapturedAtNilDoesNotClear guards the pointer-typed
// case of the non-empty-only contract: captured_at_unix goes through its own
// branch in reconcilePromotedColumns (not the sql.NullString assign
// closure), so a nil CapturedAt on a later pass -- exiftool removed from
// PATH, or a file that genuinely has no DateTimeOriginal on this probe --
// must leave a previously-promoted captured_at_unix untouched, exactly like
// an empty string does for the six sibling columns.
func TestTouchPromotedColumnsCapturedAtNilDoesNotClear(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	capturedAt := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	first := Result{
		Path: "/loses-probe.jpg", FileName: "loses-probe.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "dddddddddddddddd",
		CapturedAt: &capturedAt,
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	} else if stats.Inserted != 1 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
	}

	// Pass 2: probe-less Result -- CapturedAt nil, as if exiftool were gone
	// from PATH on this scan.
	probeLess := Result{
		Path: "/loses-probe.jpg", FileName: "loses-probe.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "dddddddddddddddd",
	}
	stats, err := Commit(ctx, database, locationID, []Result{probeLess}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched, probe-less): %v", err)
	}
	if stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=0 (nil CapturedAt is a no-op, not a wipe)", stats)
	}
	got := mustGetLiveNode(t, database, "/loses-probe.jpg")
	if !got.CapturedAtUnix.Valid || got.CapturedAtUnix.Int64 != capturedAt.Unix() {
		t.Errorf("captured_at_unix = %+v, want it to survive the probe-less touch unchanged (%d)", got.CapturedAtUnix, capturedAt.Unix())
	}
}

// TestTouchPromotedColumnsRefreshesPHash verifies that a touched pass updates
// media_nodes.phash when the freshly computed pHash differs (or was NULL),
// skips the write when unchanged, and never clears it when PHash is nil.
func TestTouchPromotedColumnsRefreshesPHash(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	oldHash := int64(111111)
	newHash := int64(222222)
	first := Result{
		Path: "/reoriented.jpg", FileName: "reoriented.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee",
		PHash: &oldHash,
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	} else if stats.Inserted != 1 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
	}

	// Pass 2: unchanged pHash -> no write.
	same := first
	if stats, err := Commit(ctx, database, locationID, []Result{same}, 0); err != nil {
		t.Fatalf("Commit (pass 2, unchanged): %v", err)
	} else if stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=0", stats)
	}

	// Pass 3: new pHash (e.g. orientation-aware after upgrade) -> updated.
	updated := first
	updated.PHash = &newHash
	if stats, err := Commit(ctx, database, locationID, []Result{updated}, 0); err != nil {
		t.Fatalf("Commit (pass 3, updated): %v", err)
	} else if stats.Touched != 1 || stats.PromotedColumnsRefreshed != 1 {
		t.Fatalf("pass 3: stats = %+v, want Touched=1 PromotedColumnsRefreshed=1", stats)
	}
	got := mustGetLiveNode(t, database, "/reoriented.jpg")
	if !got.Phash.Valid || got.Phash.Int64 != newHash {
		t.Fatalf("phash = %+v, want Valid %d", got.Phash, newHash)
	}

	// Pass 4: nil pHash -> never clears stored pHash.
	noHash := first
	noHash.PHash = nil
	if stats, err := Commit(ctx, database, locationID, []Result{noHash}, 0); err != nil {
		t.Fatalf("Commit (pass 4, nil): %v", err)
	} else if stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 4: stats = %+v, want PromotedColumnsRefreshed=0", stats)
	}
	got = mustGetLiveNode(t, database, "/reoriented.jpg")
	if !got.Phash.Valid || got.Phash.Int64 != newHash {
		t.Fatalf("phash after nil pass = %+v, want Valid %d", got.Phash, newHash)
	}
}

// TestTouchPromotedColumnsUnchangedWritesNothing pins the #105 property for
// the promoted columns: a touched (unchanged fast_hash) node whose fresh
// probe values match what's already stored must not issue the refresh UPDATE
// at all. Stats.PromotedColumnsRefreshed is the oracle -- it must be 0 on the
// unchanged pass, just as MetadataWritten is for node_metadata.
func TestTouchPromotedColumnsUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	stableCapturedAt := time.Date(2026, 2, 3, 9, 0, 0, 0, time.UTC)
	first := Result{
		Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
		CameraModel:  "ILCE-7M4",
		LensModel:    "FE 24-70mm F2.8 GM",
		SerialNumber: "1234567",
		DocumentID:   "doc-abc-123",
		CapturedAt:   &stableCapturedAt,
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	} else if stats.Inserted != 1 || stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1, PromotedColumnsRefreshed=0 (insert sets columns, reconcile only runs on touch/rebase)", stats)
	}

	// Pass 2: identical Result, same content, same promoted values -- the
	// ordinary "re-scan an unchanged file" case.
	stats, err := Commit(ctx, database, locationID, []Result{first}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("pass 2: stats = %+v, want Touched=1", stats)
	}
	if stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=0 (identical promoted values, no UPDATE)", stats)
	}

	got := mustGetLiveNode(t, database, "/stable.jpg")
	if got.CameraModel.String != "ILCE-7M4" || got.LensModel.String != "FE 24-70mm F2.8 GM" ||
		got.CameraSerial.String != "1234567" || got.DocumentID.String != "doc-abc-123" ||
		!got.CapturedAtUnix.Valid || got.CapturedAtUnix.Int64 != stableCapturedAt.Unix() {
		t.Errorf("promoted columns regressed after unchanged touch: %+v", got)
	}
}

// TestTouchPromotedColumnsEmptyFreshValueDoesNotClear: a probe that never ran
// (or ran and found nothing) must not wipe stored promoted columns. The
// reconcile contract is one-directional -- non-empty fresh values may
// overwrite, empty ones are ignored -- so a file re-scanned while exiftool is
// absent from PATH keeps its previously-promoted camera_model etc.
func TestTouchPromotedColumnsEmptyFreshValueDoesNotClear(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	first := Result{
		Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
		Make: "SONY", CameraModel: "ILCE-7M4",
	}
	if stats, err := Commit(ctx, database, locationID, []Result{first}, 0); err != nil {
		t.Fatalf("Commit (pass 1, insert): %v", err)
	} else if stats.Inserted != 1 {
		t.Fatalf("pass 1: stats = %+v, want Inserted=1", stats)
	}

	// Pass 2: probe-less Result -- every promoted field empty, exactly what a
	// scan with no exiftool on PATH produces.
	probeLess := Result{
		Path: "/stable.jpg", FileName: "stable.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "ffffffffffffffff",
	}
	stats, err := Commit(ctx, database, locationID, []Result{probeLess}, 0)
	if err != nil {
		t.Fatalf("Commit (pass 2, touched, probe-less): %v", err)
	}
	if stats.PromotedColumnsRefreshed != 0 {
		t.Fatalf("pass 2: stats = %+v, want PromotedColumnsRefreshed=0 (empty fresh values are a no-op, not a wipe)", stats)
	}
	got := mustGetLiveNode(t, database, "/stable.jpg")
	if got.CameraMake.String != "SONY" {
		t.Errorf("camera_make = %q, want %q (probe-less touch must not clear it)", got.CameraMake.String, "SONY")
	}
	if got.CameraModel.String != "ILCE-7M4" {
		t.Errorf("camera_model = %q, want %q (probe-less touch must not clear it)", got.CameraModel.String, "ILCE-7M4")
	}
}
