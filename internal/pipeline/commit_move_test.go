package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestMissingNodeRebasesOnMove is Pillar 5: a node marked MISSING whose
// fast_hash reappears at a new path is rebased in place -- same id, same
// node_uuid -- rather than creating a new node.
func TestMissingNodeRebasesOnMove(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/old/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (initial): %v", err)
	}
	original := mustGetLiveNode(t, database, "/old/place.jpg")

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeMissing(ctx, original.ID)
	}); err != nil {
		t.Fatalf("mark missing: %v", err)
	}

	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/new/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (after move): %v", err)
	}
	if stats.Moved != 1 {
		t.Fatalf("stats = %+v, want Moved=1", stats)
	}

	moved := mustGetLiveNode(t, database, "/new/place.jpg")
	if moved.ID != original.ID {
		t.Errorf("moved node id = %d, want %d (same row, rebased)", moved.ID, original.ID)
	}
	if moved.NodeUuid != original.NodeUuid {
		t.Errorf("moved node_uuid = %q, want %q (identity must survive a move)", moved.NodeUuid, original.NodeUuid)
	}
	if moved.LifecycleState != "ACTIVE" {
		t.Errorf("moved node lifecycle_state = %q, want ACTIVE", moved.LifecycleState)
	}
}

// TestRebasedNodeBackfillsMetadata backs #86: a node indexed before
// exiftool/ffprobe were on PATH, then later moved, must gain its metadata
// on the rebase pass -- not stay permanently metadata-less just because
// RebaseMissingNodePath (unlike insertNewNode) never called persistMetadata
// before this fix.
func TestRebasedNodeBackfillsMetadata(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	// First pass: no probe data at all, as if exiftool/ffprobe were absent.
	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/old/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (initial, probe-less): %v", err)
	}
	original := mustGetLiveNode(t, database, "/old/place.jpg")
	if rows, err := database.Reader.ListNodeMetadata(ctx, original.ID); err != nil {
		t.Fatalf("ListNodeMetadata (initial): %v", err)
	} else if len(rows) != 0 {
		t.Fatalf("initial metadata rows = %d, want 0", len(rows))
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeMissing(ctx, original.ID)
	}); err != nil {
		t.Fatalf("mark missing: %v", err)
	}

	// Second pass: same content at a new path, now with probe data -- the
	// tools were installed in between, or this is the first pass to reach
	// this file after they were.
	stats, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/new/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee",
			Make: "CANON", ExifRaw: map[string]string{"EXIF:ISO": "100"},
		},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (after move): %v", err)
	}
	if stats.Moved != 1 {
		t.Fatalf("stats = %+v, want Moved=1", stats)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, original.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata (after move): %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("metadata rows after rebase = %d, want 2 (EXIF:Make, EXIF:ISO)", len(rows))
	}
}

// TestRebasedNodeRefreshesPromotedColumns: the rebase/move branch uses the
// same reconcileAllMetadata backfill as the touched branch, so a node that
// was indexed probe-less and then moved (with the tools now available) gains
// its promoted columns on the rebase pass too -- not just its node_metadata
// rows (TestRebasedNodeBackfillsMetadata).
func TestRebasedNodeRefreshesPromotedColumns(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	// First pass: no probe data at all, as if exiftool/ffprobe were absent.
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/old/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee"},
	}, 0); err != nil {
		t.Fatalf("Commit (initial, probe-less): %v", err)
	}
	original := mustGetLiveNode(t, database, "/old/place.jpg")

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeMissing(ctx, original.ID)
	}); err != nil {
		t.Fatalf("mark missing: %v", err)
	}

	// Second pass: same content at a new path, now with probe data.
	stats, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/new/place.jpg", FileName: "place.jpg", FileExt: "jpg", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee",
			CameraModel:  "ILCE-7M4",
			SerialNumber: "1234567",
		},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (after move): %v", err)
	}
	if stats.Moved != 1 {
		t.Fatalf("stats = %+v, want Moved=1", stats)
	}
	if stats.PromotedColumnsRefreshed != 1 {
		t.Fatalf("stats = %+v, want PromotedColumnsRefreshed=1 (rebase must refresh promoted columns like a touch)", stats)
	}

	moved := mustGetLiveNode(t, database, "/new/place.jpg")
	if moved.ID != original.ID {
		t.Fatalf("moved node id = %d, want %d (same row, rebased)", moved.ID, original.ID)
	}
	if moved.CameraModel.String != "ILCE-7M4" {
		t.Errorf("camera_model = %q, want ILCE-7M4", moved.CameraModel.String)
	}
	if moved.CameraSerial.String != "1234567" {
		t.Errorf("camera_serial = %q, want 1234567", moved.CameraSerial.String)
	}
}

func TestMovePlausible(t *testing.T) {
	t.Parallel()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	tests := []struct {
		name    string
		nodeLoc int64
		nodeFH  *string
		loc     int64
		newFH   string
		want    bool
	}{
		{"same location, no full hashes", 1, nil, 1, "", true},
		{"different location, no full hashes: not a move", 1, nil, 2, "", false},
		{"different location, only the new file hashed: not a move", 1, nil, 2, a, false},
		{"equal full hashes may cross locations", 1, &a, 2, a, true},
		{"differing full hashes never a move", 1, &a, 1, b, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := movePlausible(tt.nodeLoc, tt.nodeFH, tt.loc, tt.newFH); got != tt.want {
				t.Fatalf("movePlausible = %v, want %v", got, tt.want)
			}
		})
	}
}

// A copy dropped into one location must not steal a MISSING node (and its
// edges/lineage) from an unrelated location just because the fast hashes match.
func TestMissingNodeNotStolenAcrossLocations(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	archiveLoc := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	scratchLoc := seedLocation(t, database, "TIER1_LOCAL_SCRATCH", false)

	if _, err := Commit(ctx, database, archiveLoc, []Result{
		{Path: "/archive/master.raw", FileName: "master.raw", FileExt: "raw", Size: 9, ModTime: time.Now(), FastHash: "abababababababab"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	master := mustGetLiveNode(t, database, "/archive/master.raw")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, master.ID) }); err != nil {
		t.Fatal(err)
	}

	stats, err := Commit(ctx, database, scratchLoc, []Result{
		{Path: "/scratch/copy.raw", FileName: "copy.raw", FileExt: "raw", Size: 9, ModTime: time.Now(), FastHash: "abababababababab"},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Moved != 0 || stats.Inserted != 1 {
		t.Fatalf("stats = %+v, want a fresh insert (Moved=0), not a cross-location steal", stats)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, master.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FilePath != "/archive/master.raw" || got.LifecycleState != "MISSING" {
		t.Fatalf("master was modified: path=%q state=%q", got.FilePath, got.LifecycleState)
	}
}
