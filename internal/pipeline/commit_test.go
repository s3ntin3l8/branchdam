package pipeline

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pipeline.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return database
}

func seedLocation(t *testing.T, database *db.DB, tier string, readOnly bool) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		ro := int64(0)
		if readOnly {
			ro = 1
		}
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     tier + "-" + t.Name(),
			RootPath: t.TempDir(),
			Tier:     tier,
			ReadOnly: ro,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		id = loc.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed storage location: %v", err)
	}
	return id
}

func mustGetLiveNode(t *testing.T, database *db.DB, path string) sqlcgen.MediaNode {
	t.Helper()
	node, err := database.Reader.GetLiveNodeByPath(context.Background(), path)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath(%q): %v", path, err)
	}
	return node
}

// TestVersionCollisionArchivesOldAndPreservesEdges is T5 (build plan): a
// re-export over an existing filename must create a new node, archive the
// old one, and -- critically -- leave any edge attached to the old node
// intact, proving fix #6 (RESTRICT, not CASCADE) actually holds.
func TestVersionCollisionArchivesOldAndPreservesEdges(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/render_v1.jpg", FileName: "render_v1.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (initial insert): %v", err)
	}
	if stats.Inserted != 1 {
		t.Fatalf("stats = %+v, want Inserted=1", stats)
	}
	node1 := mustGetLiveNode(t, database, "/exports/render_v1.jpg")

	// A second, unrelated node to be node1's CHILD via a DERIVED_FROM edge --
	// node1 is the PARENT (source_node_id) here, matching how a master RAW
	// (or in this case, an earlier export standing in for one) would have a
	// child.
	childStats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/render_v1_proxy.jpg", FileName: "render_v1_proxy.jpg", FileExt: "jpg", Size: 10, ModTime: time.Now(), FastHash: "cccccccccccccccc"},
	}, 0)
	if err != nil || childStats.Inserted != 1 {
		t.Fatalf("Commit (child node): stats=%+v err=%v", childStats, err)
	}
	child := mustGetLiveNode(t, database, "/exports/render_v1_proxy.jpg")

	var edgeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     node1.ID,
			TargetNodeID:     child.ID,
			RelationshipType: "PROXY_OF",
			Confidence:       0.9,
			Tier:             2,
			Resolver:         "test-fixture",
			EvidenceJson:     "{}",
			ReviewState:      "AUTO_ACCEPTED",
		})
		edgeID = edge.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	// Re-export over the same path with different content -- the version
	// collision.
	stats, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/render_v1.jpg", FileName: "render_v1.jpg", FileExt: "jpg", Size: 200, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (version collision): %v", err)
	}
	if stats.VersionCollisions != 1 {
		t.Fatalf("stats = %+v, want VersionCollisions=1", stats)
	}

	node2 := mustGetLiveNode(t, database, "/exports/render_v1.jpg")
	if node2.ID == node1.ID {
		t.Fatal("the live node at the path is still the old node -- no new row was inserted")
	}
	if node2.FastHash == nil || *node2.FastHash != "bbbbbbbbbbbbbbbb" {
		t.Errorf("new live node fast_hash = %v, want bbbbbbbbbbbbbbbb", node2.FastHash)
	}

	// The old node must still exist (not deleted), archived, and pointing
	// at its successor.
	archived, dbErr := database.Reader.GetMediaNodeByID(ctx, node1.ID)
	if dbErr != nil {
		t.Fatalf("old node not found after archiving: %v", dbErr)
	}
	if archived.LifecycleState != "ARCHIVED" {
		t.Errorf("old node lifecycle_state = %q, want ARCHIVED", archived.LifecycleState)
	}
	if !archived.SupersededBy.Valid || archived.SupersededBy.Int64 != node2.ID {
		t.Errorf("old node superseded_by = %v, want %d", archived.SupersededBy, node2.ID)
	}

	// The load-bearing assertion: the edge attached to the OLD (now
	// archived) node must still exist. fix #6 -- RESTRICT, never CASCADE --
	// is what this proves.
	edge, err := database.Reader.GetMediaEdge(ctx, edgeID)
	if err != nil {
		t.Fatalf("edge on archived node was deleted (fix #6 violated): %v", err)
	}
	if edge.SourceNodeID != node1.ID {
		t.Errorf("edge source_node_id = %d, want %d (unchanged)", edge.SourceNodeID, node1.ID)
	}

	// A third write to the same path must succeed too -- the partial
	// unique index permits it because node2 is still live and node1 stays
	// archived, not because uniqueness stopped being enforced.
	stats, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/render_v1.jpg", FileName: "render_v1.jpg", FileExt: "jpg", Size: 300, ModTime: time.Now(), FastHash: "dddddddddddddddd"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (second version collision): %v", err)
	}
	if stats.VersionCollisions != 1 {
		t.Fatalf("stats = %+v, want VersionCollisions=1", stats)
	}
}

// TestFastHashCollisionDoesNotMerge is T1 (spec 9.5): two distinct files at
// different live paths that happen to share a fast_hash must NOT be merged
// into one node. Commit never looks at fast_hash to decide whether two live
// nodes are "the same" -- only file_path (version collision) and
// MISSING-node fast_hash matches (move detection) trigger a merge/rebase.
// This is the regression guard for that design: submitting two Results with
// an identical fast_hash at different paths must produce two live nodes,
// each keeping its own (here: different) full_hash.
func TestFastHashCollisionDoesNotMerge(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	const sharedFastHash = "1111111111111111"
	// full_hash has a length CHECK (64 hex chars, docs/schema.md fix #8) --
	// these stand in for real BLAKE3-256 digests, just distinct from each
	// other, which is all this test needs.
	fullHashA := strings.Repeat("a", 64)
	fullHashB := strings.Repeat("b", 64)
	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/a/one.jpg", FileName: "one.jpg", FileExt: "jpg", Size: 111, ModTime: time.Now(), FastHash: sharedFastHash, FullHash: fullHashA},
		{Path: "/b/two.jpg", FileName: "two.jpg", FileExt: "jpg", Size: 222, ModTime: time.Now(), FastHash: sharedFastHash, FullHash: fullHashB},
	}, 0)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if stats.Inserted != 2 {
		t.Fatalf("stats = %+v, want Inserted=2 (both files, not merged)", stats)
	}

	one := mustGetLiveNode(t, database, "/a/one.jpg")
	two := mustGetLiveNode(t, database, "/b/two.jpg")
	if one.ID == two.ID {
		t.Fatal("the two files were merged into a single node")
	}
	if one.FastHash == nil || two.FastHash == nil || *one.FastHash != *two.FastHash {
		t.Fatalf("fixture invariant broken: both nodes should share fast_hash %q", sharedFastHash)
	}
	if one.FullHash == nil || two.FullHash == nil || *one.FullHash == *two.FullHash {
		t.Error("full_hash did not distinguish the two files -- escalation must have run per-file, with each file's real content")
	}
}

func TestNeedsFullHashPolicy(t *testing.T) {
	cases := []struct {
		name         string
		policy       string
		tier         string
		hasCollision bool
		want         bool
	}{
		{"always, no signal", "always", "TIER2_EXPORTS", false, true},
		{"never, tier3", "never", "TIER3_MASTER_ARCHIVE", true, false},
		{"default tier3", "tier3_and_collision", "TIER3_MASTER_ARCHIVE", false, true},
		{"default collision", "tier3_and_collision", "TIER2_EXPORTS", true, true},
		{"default neither", "tier3_and_collision", "TIER2_EXPORTS", false, false},
		{"writable tier3 (readOnly:false) still escalates", "tier3_and_collision", "TIER3_MASTER_ARCHIVE", false, true},
		{"unknown policy behaves like default", "bogus", "TIER3_MASTER_ARCHIVE", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := needsFullHash(c.policy, c.tier, c.hasCollision); got != c.want {
				t.Errorf("needsFullHash(%q, %q, %v) = %v, want %v", c.policy, c.tier, c.hasCollision, got, c.want)
			}
		})
	}
}

// TestSameContentTouchesNotDuplicates: re-scanning a file whose content
// hasn't changed must not create a second node.
func TestSameContentTouchesNotDuplicates(t *testing.T) {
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

// TestMissingNodeRebasesOnMove is Pillar 5: a node marked MISSING whose
// fast_hash reappears at a new path is rebased in place -- same id, same
// node_uuid -- rather than creating a new node.
func TestMissingNodeRebasesOnMove(t *testing.T) {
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

// TestMarkUnseenNodesMissingScopedToLocation: the set-based MISSING sweep is
// scoped by storage_location_id -- a scan of one mount must never touch
// another mount's nodes, even when both are stale.
func TestMarkUnseenNodesMissingScopedToLocation(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Distinct tiers so the UNIQUE(name) constraint in storage_locations is
	// satisfied -- seedLocation names rows "tier-" + test name.
	locA := seedLocation(t, database, "TIER2_EXPORTS", false)
	locB := seedLocation(t, database, "PROJECTS", false)
	if _, err := Commit(ctx, database, locA, []Result{
		{Path: "/a/node.jpg", FileName: "node.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit A: %v", err)
	}
	if _, err := Commit(ctx, database, locB, []Result{
		{Path: "/b/node.jpg", FileName: "node.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb"},
	}, 0); err != nil {
		t.Fatalf("Commit B: %v", err)
	}
	// Backdate both nodes so a sweep at before_unix=9 would catch them.
	if _, err := database.ExecInTx(ctx, "UPDATE media_nodes SET last_seen_at = 1"); err != nil {
		t.Fatalf("backdate last_seen_at: %v", err)
	}

	var n int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		// KeepActive is this call's "exclude these paths" list; production
		// passes the pass's seen-but-uncertain set marshaled as a JSON array string
		// into json_each(sqlc.arg(keep_active_paths)).
		jsonKeepActive, _ := json.Marshal([]string{""})
		n, err = q.MarkUnseenNodesMissing(ctx, sqlcgen.MarkUnseenNodesMissingParams{
			StorageLocationID: locA, LastSeenAt: 9, KeepActivePaths: string(jsonKeepActive),
		})
		return err
	}); err != nil {
		t.Fatalf("MarkUnseenNodesMissing: %v", err)
	}
	if n != 1 {
		t.Fatalf("affected rows = %d, want 1 (only location A's stale node)", n)
	}
	if got := mustGetLiveNode(t, database, "/a/node.jpg"); got.LifecycleState != "MISSING" {
		t.Errorf("A node = %q, want MISSING", got.LifecycleState)
	}
	if got := mustGetLiveNode(t, database, "/b/node.jpg"); got.LifecycleState != "ACTIVE" {
		t.Errorf("B node = %q, want ACTIVE (untouched)", got.LifecycleState)
	}
}

func TestCommitPersistsExifMetadataExactly(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	gpsLat := -33.915
	gpsLong := 18.411
	gpsAlt, relAlt, absAlt := -12.5, 85.2, 2312.0
	result := Result{
		Path: "/exports/shot.jpg", FileName: "shot.jpg", FileExt: "jpg",
		Size: 100, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa",
		Make:         "SONY",
		LensModel:    "FE 24-70mm F2.8 GM",
		SerialNumber: "1234567",
		GPSLatitude:  &gpsLat,
		GPSLongitude: &gpsLong,
		GPSAltitude:  &gpsAlt, RelativeAltitude: &relAlt, AbsoluteAltitude: &absAlt,
		ExifRaw: map[string]string{
			"EXIF:ISO":          "100",
			"EXIF:JunkTag":      "must-not-persist",
			"XMP:Rating":        "5",
			"EXIF:Particularly": "also-must-not-persist",
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/shot.jpg")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	want := map[string]string{
		"exiftool\x00EXIF:Make":              "SONY",
		"exiftool\x00EXIF:LensModel":         "FE 24-70mm F2.8 GM",
		"exiftool\x00EXIF:SerialNumber":      "1234567",
		"exiftool\x00Composite:GPSLatitude":  "-33.915",
		"exiftool\x00Composite:GPSLongitude": "18.411",
		"exiftool\x00Composite:GPSAltitude":  "-12.5",
		"exiftool\x00DJI:RelativeAltitude":   "85.2",
		"exiftool\x00DJI:AbsoluteAltitude":   "2312",
		"exiftool\x00EXIF:ISO":               "100",
		"exiftool\x00XMP:Rating":             "5",
	}
	if len(got) != len(want) {
		t.Fatalf("metadata rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool\x00EXIF:JunkTag"]; ok {
		t.Error("EXIF:JunkTag persisted, want the allowlist to drop it")
	}
}

// TestPersistExifMetadataWritesExiftoolRows backs #157: the inherit-metadata
// endpoint rewrites a child's file in place, so after the write succeeds the
// node's node_metadata must be backfilled from the file's current EXIF --
// otherwise the DB store stays stale (empty) until the next scan and a second
// inherit call re-plans from stale values. The rows must be keyed source=
// 'exiftool' with the same grouped tag names loadTagSet reads
// (EXIF:Make, EXIF:LensModel, EXIF:SerialNumber, EXIF:ISO,
// Composite:GPSLatitude, ...), and the raw-tag allowlist must still apply.
func TestPersistExifMetadataWritesExiftoolRows(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/inherited.jpg", FileName: "inherited.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/inherited.jpg")

	gpsLat, gpsLong := -33.9151, 18.4115
	exif := &probe.ExifResult{
		Make:         "SONY",
		LensModel:    "FE 24-70mm",
		SerialNumber: "123",
		// Mirrors real probe.Exif output: the Composite GPS coordinates land
		// in the typed fields, while Raw also carries the same strings.
		GPSLatitude:  &gpsLat,
		GPSLongitude: &gpsLong,
		Raw: map[string]string{
			"EXIF:ISO":               "100",
			"EXIF:JunkTag":           "must-not-persist",
			"Composite:GPSLatitude":  "-33.9151",
			"Composite:GPSLongitude": "18.4115",
		},
	}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	want := map[string]string{
		"exiftool\x00EXIF:Make":              "SONY",
		"exiftool\x00EXIF:LensModel":         "FE 24-70mm",
		"exiftool\x00EXIF:SerialNumber":      "123",
		"exiftool\x00EXIF:ISO":               "100",
		"exiftool\x00Composite:GPSLatitude":  "-33.9151",
		"exiftool\x00Composite:GPSLongitude": "18.4115",
	}
	if len(got) != len(want) {
		t.Fatalf("metadata rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool\x00EXIF:JunkTag"]; ok {
		t.Error("EXIF:JunkTag persisted, want the allowlist to drop it")
	}
}

func TestPersistExifMetadataWritesCaptureTimeSource(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/inherited.mp4", FileName: "inherited.mp4", FileExt: "mp4", Size: 100, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/inherited.mp4")

	exif := &probe.ExifResult{
		CapturedAtSource: probe.CaptureSourceQuickTimeUTC,
	}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var got string
	for _, r := range rows {
		if r.Source == "internal" && r.Key == probe.CaptureTimeSourceMetadataKey {
			got = r.Value
		}
	}
	if got != probe.CaptureSourceQuickTimeUTC {
		t.Errorf("%s = %q, want %q", probe.CaptureTimeSourceMetadataKey, got, probe.CaptureSourceQuickTimeUTC)
	}
}

func floatPtr(f float64) *float64 { return &f }

func TestCommitPersistsFFProbeMetadata(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/exports/clip.mp4", FileName: "clip.mp4", FileExt: "mp4",
		Size: 200, ModTime: time.Now(), FastHash: "bbbbbbbbbbbbbbbb",
		FFProbe: &probe.FFProbeResult{
			FormatName: "mov,mp4,m4a,3gp,3g2,mj2", DurationSeconds: floatPtr(1.0),
			VideoCodec: "h264", AudioCodec: "aac", Width: 320, Height: 240,
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/clip.mp4")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	want := map[string]string{
		"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration_seconds": "1",
		"video_codec": "h264", "audio_codec": "aac", "width": "320", "height": "240",
		"ffprobe:hdr": "none", // every video stream gets an HDR classification (#741)
	}
	if len(got) != len(want) {
		t.Fatalf("ffprobe rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}

	// A second Commit with FFProbe nil persists no ffprobe rows at all.
	if _, err := Commit(ctx, database, locationID, []Result{{
		Path: "/exports/photo.jpg", FileName: "photo.jpg", FileExt: "jpg",
		Size: 50, ModTime: time.Now(), FastHash: "cccccccccccccccc",
	}}, 0); err != nil {
		t.Fatalf("Commit (photo): %v", err)
	}
	photo := mustGetLiveNode(t, database, "/exports/photo.jpg")
	prows, err := database.Reader.ListNodeMetadata(ctx, photo.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata (photo): %v", err)
	}
	for _, r := range prows {
		if r.Source == "ffprobe" {
			t.Errorf("photo node has an ffprobe row: %s=%s", r.Key, r.Value)
		}
	}
}

func TestCommitDropsStaleAudioPictureRows(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	base := Result{
		Path: "/exports/voice.m4a", FileName: "voice.m4a", FileExt: "m4a",
		Size: 40, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa",
		FFProbe: &probe.FFProbeResult{
			FormatName: "mov,mp4,m4a", DurationSeconds: floatPtr(12.5), AudioCodec: "aac",
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{base}, 0); err != nil {
		t.Fatal(err)
	}
	node := mustGetLiveNode(t, database, base.Path)
	staleFF := map[string]string{
		"width": "640", "height": "480", "video_codec": "mjpeg",
		probe.FFProbeKeyHDR: "none", probe.FFProbeKeyPixFmt: "yuvj420p",
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for key, value := range staleFF {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: "ffprobe", Key: key, Value: value,
			}); err != nil {
				return err
			}
		}
		for _, key := range []string{"width", "height"} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: "exiftool", Key: key, Value: "640",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A touch that did not probe must keep the cover rows.
	unprobed := base
	unprobed.FFProbe = nil
	if _, err := Commit(ctx, database, locationID, []Result{unprobed}, 0); err != nil {
		t.Fatal(err)
	}
	got := metadataRows(t, database, node.ID)
	for key, value := range staleFF {
		if got["ffprobe|"+key] != value {
			t.Fatalf("unprobed touch ffprobe[%q] = %q, want %q (rows %+v)", key, got["ffprobe|"+key], value, got)
		}
	}
	if got["exiftool|width"] != "640" || got["exiftool|height"] != "640" {
		t.Fatalf("unprobed touch dropped exiftool size: %+v", got)
	}

	probed := base
	probed.ExifProbed = true
	probed.ImageWidth, probed.ImageHeight = 640, 480
	probed.FFProbe = &probe.FFProbeResult{
		FormatName: "mov,mp4,m4a", DurationSeconds: floatPtr(12.5), AudioCodec: "aac",
		VideoCodec: "mjpeg", Width: 640, Height: 480, PixFmt: "yuvj420p", ColorTransfer: "bt709",
	}
	if _, err := Commit(ctx, database, locationID, []Result{probed}, 0); err != nil {
		t.Fatal(err)
	}
	got = metadataRows(t, database, node.ID)
	want := map[string]string{
		"ffprobe|format_name": "mov,mp4,m4a", "ffprobe|duration_seconds": "12.5", "ffprobe|audio_codec": "aac",
	}
	if len(got) != len(want) {
		t.Fatalf("metadata rows = %+v, want %+v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("metadata[%q] = %q, want %q", key, got[key], value)
		}
	}
}

func metadataRows(t *testing.T, database *db.DB, nodeID int64) map[string]string {
	t.Helper()
	rows, err := database.Reader.ListNodeMetadata(context.Background(), nodeID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.Source+"|"+row.Key] = row.Value
	}
	return got
}

func TestCommitPersistsDJIColorProfile(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dlogm.mp4", FileName: "dlogm.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d1d1d1d1d1d1d1d1",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				ColorTransfer: "bt709", ColorProfile: probe.ColorProfileDLogM,
			},
		},
		{
			Path: "/exports/plain.mp4", FileName: "plain.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "e2e2e2e2e2e2e2e2",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "h264",
				ColorTransfer: "bt709", ColorProfile: "",
			},
		},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	dlogNode := mustGetLiveNode(t, database, "/exports/dlogm.mp4")
	got := metadataRows(t, database, dlogNode.ID)
	if got["internal|"+probe.ColorProfileMetadataKey] != probe.ColorProfileDLogM {
		t.Errorf("internal:color_profile = %q, want %q", got["internal|"+probe.ColorProfileMetadataKey], probe.ColorProfileDLogM)
	}
	if got["ffprobe|"+probe.FFProbeKeyHDR] != probe.HDRNone {
		t.Errorf("ffprobe:hdr = %q, want %q (container view unchanged)", got["ffprobe|"+probe.FFProbeKeyHDR], probe.HDRNone)
	}

	plainNode := mustGetLiveNode(t, database, "/exports/plain.mp4")
	plain := metadataRows(t, database, plainNode.ID)
	for key, value := range plain {
		if strings.HasSuffix(key, "|"+probe.ColorProfileMetadataKey) {
			t.Errorf("plain.mp4 unexpectedly persisted %s=%s", key, value)
		}
	}
}

func TestCommitPersistsDJIExposure(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dji.mp4", FileName: "dji.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d3d3d3d3d3d3d3d3",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				DJIExposure: &probe.DJIExposureSummary{
					ISO:              "130",
					ISORange:         "100-400",
					ShutterSpeed:     "1/50",
					ColorTemperature: "6475",
					FNumber:          "1.7",
				},
			},
		},
		{
			Path: "/exports/plain_exp.mp4", FileName: "plain_exp.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "e4e4e4e4e4e4e4e4",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "h264",
			},
		},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	djiNode := mustGetLiveNode(t, database, "/exports/dji.mp4")
	// Seed a DJISRT:* row to verify DJI:* sits beside it without replacing it.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: djiNode.ID, Source: "internal", Key: "DJISRT:ISO", Value: "200",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, database, locationID, []Result{
		{
			Path: "/exports/dji.mp4", FileName: "dji.mp4", FileExt: "mp4",
			Size: 100, ModTime: time.Now(), FastHash: "d3d3d3d3d3d3d3d3",
			FFProbe: &probe.FFProbeResult{
				FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc",
				DJIExposure: &probe.DJIExposureSummary{
					ISO:              "130",
					ShutterSpeed:     "1/50",
					ColorTemperature: "6475",
				},
			},
		},
	}, 0); err != nil {
		t.Fatalf("re-Commit: %v", err)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, djiNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"|"+r.Key] = r.Value
	}
	for k, want := range map[string]string{
		"internal|" + probe.DJIKeyISO:              "130",
		"internal|" + probe.DJIKeyISORange:         "100-400",
		"internal|" + probe.DJIKeyShutterSpeed:     "1/50",
		"internal|" + probe.DJIKeyColorTemperature: "6475",
		"internal|" + probe.DJIKeyFNumber:          "1.7",
		"internal|DJISRT:ISO":                      "200",
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}

	plainNode := mustGetLiveNode(t, database, "/exports/plain_exp.mp4")
	plainRows, err := database.Reader.ListNodeMetadata(ctx, plainNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range plainRows {
		if strings.HasPrefix(r.Key, "DJI:") {
			t.Errorf("plain_exp.mp4 unexpectedly persisted %s=%s", r.Key, r.Value)
		}
	}
}

// TestCommitPersistsVideoProductionFields backs #741: the ffprobe
// production fields land under their stable "ffprobe:" keys alongside the
// allowlisted exiftool production tags, and a node first indexed without
// them (a scan before #741) gains them on its next touched pass.
func TestCommitPersistsVideoProductionFields(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	old := Result{
		Path: "/exports/A001_C002.mov", FileName: "A001_C002.mov", FileExt: "mov",
		Size: 300, ModTime: time.Now(), FastHash: "1111111111111111",
		FFProbe: &probe.FFProbeResult{FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc", Width: 3840, Height: 2160},
	}
	if _, err := Commit(ctx, database, locationID, []Result{old}, 0); err != nil {
		t.Fatalf("Commit (pre-#741 shape): %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/A001_C002.mov")

	rotation := 90
	fresh := old
	fresh.FFProbe = &probe.FFProbeResult{
		FormatName: "mov,mp4,m4a,3gp,3g2,mj2", VideoCodec: "hevc", Width: 3840, Height: 2160,
		FrameRate: "30000/1001", AvgFrameRate: "30000/1001", FPS: floatPtr(30000.0 / 1001.0),
		StartTimecode: "01:02:03;04", Rotation: &rotation,
		ColorTransfer: "arib-std-b67", ColorPrimaries: "bt2020", ColorSpace: "bt2020nc",
		PixFmt: "yuv420p10le", BitDepth: 10, AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000,
	}
	fresh.ExifRaw = map[string]string{
		"QuickTime:StartTimecode":             "01:02:03:04",
		"XML:VideoFormatVideoFrameCaptureFps": "120p",
		"XMP:TapeName":                        "A001",
		"XMP:Scene":                           "12",
		"XMP:TakeNumber":                      "3",
		"XMP:ShotName":                        "12A",
		"XMP:CameraLabel":                     "A",
		"QuickTime:TimeCode":                  "3", // the tmcd track reference: never persisted
		"QuickTime:TimecodeTrack":             "3", // ExifTool 13.68 tmcd track reference: never persisted
	}
	fresh.ExifProbed = true
	stats, err := Commit(ctx, database, locationID, []Result{fresh}, 0)
	if err != nil {
		t.Fatalf("Commit (touched, with production fields): %v", err)
	}
	if stats.Touched != 1 {
		t.Fatalf("stats = %+v, want Touched=1", stats)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"|"+r.Key] = r.Value
	}
	want := map[string]string{
		"ffprobe|ffprobe:fps":                          "29.97",
		"ffprobe|ffprobe:frame_rate":                   "30000/1001",
		"ffprobe|ffprobe:avg_frame_rate":               "30000/1001",
		"ffprobe|ffprobe:start_timecode":               "01:02:03;04",
		"ffprobe|ffprobe:rotation":                     "90",
		"ffprobe|ffprobe:color_transfer":               "arib-std-b67",
		"ffprobe|ffprobe:color_primaries":              "bt2020",
		"ffprobe|ffprobe:color_space":                  "bt2020nc",
		"ffprobe|ffprobe:pix_fmt":                      "yuv420p10le",
		"ffprobe|ffprobe:bit_depth":                    "10",
		"ffprobe|ffprobe:hdr":                          "hlg",
		"ffprobe|ffprobe:audio_channels":               "2",
		"ffprobe|ffprobe:audio_sample_rate":            "48000",
		"ffprobe|audio_codec":                          "aac",
		"exiftool|QuickTime:StartTimecode":             "01:02:03:04",
		"exiftool|XML:VideoFormatVideoFrameCaptureFps": "120p",
		"exiftool|XMP:TapeName":                        "A001",
		"exiftool|XMP:Scene":                           "12",
		"exiftool|XMP:TakeNumber":                      "3",
		"exiftool|XMP:ShotName":                        "12A",
		"exiftool|XMP:CameraLabel":                     "A",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["exiftool|QuickTime:TimeCode"]; ok {
		t.Error("QuickTime:TimeCode persisted; it is not on the allowlist")
	}
	if _, ok := got["exiftool|QuickTime:TimecodeTrack"]; ok {
		t.Error("QuickTime:TimecodeTrack persisted; it is not on the allowlist")
	}

	// A later probe that reports a different value overwrites the row.
	fresh.FFProbe.ColorTransfer = "smpte2084"
	if _, err := Commit(ctx, database, locationID, []Result{fresh}, 0); err != nil {
		t.Fatalf("Commit (touched, changed transfer): %v", err)
	}
	rows, err = database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	for _, r := range rows {
		if r.Source == "ffprobe" && r.Key == probe.FFProbeKeyHDR && r.Value != probe.HDRPQ {
			t.Errorf("ffprobe:hdr after re-probe = %q, want pq", r.Value)
		}
	}
}

// TestCommitPersistsFFProbeMetadataForLRF backs issue #228: DJI's (and
// similar drones') .lrf low-res proxy is a real MOV-ish container under
// the hood, classified as video by mediatype, so resolveFileResult's ffprobe
// gate (scan.go) runs for it exactly like any other video and Commit
// persists the resulting node_metadata rows exactly like
// TestCommitPersistsFFProbeMetadata's .mp4 case -- an .lrf result is no
// longer a special case that silently drops its FFProbe field on the
// floor.
func TestCommitPersistsFFProbeMetadataForLRF(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	result := Result{
		Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
		Size: 100, ModTime: time.Now(), FastHash: "dddddddddddddddd",
		FFProbe: &probe.FFProbeResult{
			FormatName: "mov,mp4,m4a,3gp,3g2,mj2", DurationSeconds: floatPtr(2.0),
			VideoCodec: "h264", Width: 640, Height: 360,
		},
	}
	if _, err := Commit(ctx, database, locationID, []Result{result}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/dcim/DJI_0001.LRF")

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	want := map[string]string{
		"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration_seconds": "2",
		"video_codec": "h264", "width": "640", "height": "360",
		"ffprobe:hdr": "none",
	}
	if len(got) != len(want) {
		t.Fatalf("ffprobe rows = %d, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestPersistMetadataCapTruncates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/cap.jpg", FileName: "cap.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/cap.jpg")
	var scrubbed bytes.Buffer
	log := slog.New(slog.NewTextHandler(&scrubbed, &slog.HandlerOptions{Level: slog.LevelDebug}))

	kv := map[string]string{"k1": "v1", "k2": "v2", "k3": "v3", "k4": "v4", "k5": "v5"}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return persistMetadata(ctx, q, node.ID, "internal", kv, 3, log)
	}); err != nil {
		t.Fatalf("persistMetadata: %v", err)
	}
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 (cap)", len(rows))
	}
	if rows[0].Key != "k1" || rows[2].Key != "k3" {
		t.Errorf("sorted truncation wrong: keys = %q %q %q", rows[0].Key, rows[1].Key, rows[2].Key)
	}
	if !strings.Contains(scrubbed.String(), "overflow dropped") {
		t.Error("expected a DEBUG overflow log line")
	}
}

func TestSameContentTouchDoesNotDuplicateMetadata(t *testing.T) {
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
// node_metadata; without this fix a XMP-xmpMM:DerivedFrom written by
// inherit-metadata would never reach media_nodes.derived_from_id. This test
// models exactly that: pass 1 indexes the file probe-less, pass 2 touches it
// (same fast_hash -- the #188 refresh made the DB and file agree) carrying the
// inherited identity tags.
func TestTouchRefreshesPromotedColumnsWhenValueDiffers(t *testing.T) {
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
		t.Errorf("derived_from_id = %q, want %q (the inherited XMP-xmpMM:DerivedFrom must reach the promoted column)", got.DerivedFromID.String, "uuid-parent")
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

// TestRebasedNodeRefreshesPromotedColumns: the rebase/move branch uses the
// same reconcileAllMetadata backfill as the touched branch, so a node that
// was indexed probe-less and then moved (with the tools now available) gains
// its promoted columns on the rebase pass too -- not just its node_metadata
// rows (TestRebasedNodeBackfillsMetadata).
func TestRebasedNodeRefreshesPromotedColumns(t *testing.T) {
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

// TestCapTruncatedMetadataIsStableAcrossPasses: #105's diff runs on the
// already-sorted-and-capped key set, not the raw kv map -- otherwise a large,
// stable metadata set past metadataCap would spuriously "change" every pass
// as tail keys sort in and out of the capped window. Two identical passes
// with a source over the cap must write nothing on the second.
func TestCapTruncatedMetadataIsStableAcrossPasses(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	raw := make(map[string]string, metadataCap+10)
	for i := 0; i < metadataCap+10; i++ {
		raw[fmt.Sprintf("EXIF:ISO#%03d", i)] = "x" // not a real allowlisted key -- see below
	}
	// exifMetadata only persists the allowlisted tag set, so drive the cap
	// through the allowlist itself isn't practical from Result; exercise
	// reconcileMetadata/persistMetadata directly instead, exactly as
	// TestPersistMetadataCapTruncates does.
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/capstable.jpg", FileName: "capstable.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "aaaaaaaaaaaaaaaa"},
	}, 0); err != nil {
		t.Fatalf("Commit (insert): %v", err)
	}
	node := mustGetLiveNode(t, database, "/capstable.jpg")

	var log = slog.New(slog.DiscardHandler)
	written1 := 0
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		prior := map[metadataRowKey]string{}
		written1, err = reconcileMetadata(ctx, q, node.ID, "internal", raw, metadataCap, prior, log)
		return err
	}); err != nil {
		t.Fatalf("reconcileMetadata (pass 1): %v", err)
	}
	if written1 != metadataCap {
		t.Fatalf("pass 1 written = %d, want %d (capped)", written1, metadataCap)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	prior := make(map[metadataRowKey]string, len(rows))
	for _, r := range rows {
		prior[metadataRowKey{r.Source, r.Key}] = r.Value
	}

	written2 := 0
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		written2, err = reconcileMetadata(ctx, q, node.ID, "internal", raw, metadataCap, prior, log)
		return err
	}); err != nil {
		t.Fatalf("reconcileMetadata (pass 2): %v", err)
	}
	if written2 != 0 {
		t.Fatalf("pass 2 written = %d, want 0 (identical, capped set is stable)", written2)
	}
}

// TestCommit_PopulatesUploadedByUserID_ForNewNodes: the new
// media_nodes.uploaded_by_user_id column is stamped on insert when
// the caller (drainAndCommit / RunScan / etc.) supplies a non-zero
// user id. NULL otherwise -- scanner/sweeper paths that haven't
// wired attribution leave the column NULL by design.
func TestCommit_PopulatesUploadedByUserID_ForNewNodes(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")

	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/alice-upload.jpg", FileName: "alice-upload.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "1111111111111111"},
	}, aliceID)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/alice-upload.jpg")
	if !node.UploadedByUserID.Valid {
		t.Fatalf("uploaded_by_user_id is NULL; want %d", aliceID)
	}
	if node.UploadedByUserID.Int64 != aliceID {
		t.Errorf("uploaded_by_user_id = %d, want %d", node.UploadedByUserID.Int64, aliceID)
	}
}

// TestCommit_ZeroUserIDMeansNull: 0 is the sentinel for "no attribution";
// the inserted row gets NULL for uploaded_by_user_id. Background scans
// (SweeperSupervisor before EnsureSystemUser runs, for example) pass 0.
func TestCommit_ZeroUserIDMeansNull(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/system-scan.jpg", FileName: "system-scan.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "2222222222222222"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/system-scan.jpg")
	if node.UploadedByUserID.Valid {
		t.Errorf("uploaded_by_user_id = %d, want NULL (0 sentinel)", node.UploadedByUserID.Int64)
	}
}

// TestCommit_PreservesUploadedByUserID_AcrossRescan: a file seen on a
// later scan takes the touched branch (commitOne's same-fast_hash
// path). The column must NOT be rewritten -- the original uploader
// owns the row, not the rescan's actor.
func TestCommit_PreservesUploadedByUserID_AcrossRescan(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")

	// First scan: alice uploaded it.
	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/same.jpg", FileName: "same.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "3333333333333333"},
	}, aliceID)
	if err != nil {
		t.Fatalf("Commit (first): %v", err)
	}
	// Second scan: same content (same fast_hash) under no user (sweeper).
	_, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/same.jpg", FileName: "same.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "3333333333333333"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit (rescan): %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/same.jpg")
	if !node.UploadedByUserID.Valid || node.UploadedByUserID.Int64 != aliceID {
		t.Errorf("uploaded_by_user_id = %v, want %d (alice's, not overwritten by 0 rescan)", node.UploadedByUserID, aliceID)
	}
}

// TestCommit_VersionCollisionStampsNewUploader: when a file's
// content changes (different fast_hash at the same path), commitOne
// archives the old row and inserts a new one. The successor carries
// the *new* scan's actor -- the v2's content belongs to whoever
// produced it, not whoever produced v1. The v1 row's uploader
// stays on the archived predecessor (no UPDATE rewrites it). This
// pins the "uploader follows the content, not the scan" contract.
func TestCommit_VersionCollisionStampsNewUploader(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	aliceID := seedAttributionUser(t, database, "alice", "alice-uid")
	bobID := seedAttributionUser(t, database, "bob", "bob-uid")

	_, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/evolves.jpg", FileName: "evolves.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "4444444444444444"},
	}, aliceID)
	if err != nil {
		t.Fatalf("Commit (v1): %v", err)
	}
	_, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/evolves.jpg", FileName: "evolves.jpg", FileExt: "jpg", Size: 200, ModTime: time.Now(), FastHash: "5555555555555555"},
	}, bobID)
	if err != nil {
		t.Fatalf("Commit (v2): %v", err)
	}

	// The successor (active row at /exports/evolves.jpg) carries bob's
	// id -- the v2's actor.
	active := mustGetLiveNode(t, database, "/exports/evolves.jpg")
	if !active.UploadedByUserID.Valid {
		t.Fatal("active row has NULL uploaded_by_user_id")
	}
	if active.UploadedByUserID.Int64 != bobID {
		t.Errorf("active uploaded_by_user_id = %d, want %d (v2 author)", active.UploadedByUserID.Int64, bobID)
	}

	// Sanity: the active row is itself NOT superseded (it has no
	// successor yet). What got superseded is the v1 (alice) row --
	// SupersededBy is set on the v1 side, not v2. The key check
	// here is the v2's uploader follows the v2 scan's actor, which
	// we already verified above. Just confirm v2 doesn't have its
	// own SupersededBy set.
	if active.SupersededBy.Valid {
		t.Error("v2 active row has SupersededBy set; the version-collision chain is on the v1 row, not v2")
	}
}

// seedAttributionUser inserts a minimal attribution row directly via
// sqlcgen so the FK on media_nodes.uploaded_by_user_id is satisfied.
// Uses source='forward-link' + NULL password_hash to match the
// attribution upsert path (see PR #407's CHECK constraint).
func seedAttributionUser(t *testing.T, database *db.DB, username, externalUID string) int64 {
	t.Helper()
	ctx := context.Background()
	res, err := database.ExecInTx(ctx,
		"INSERT INTO users (username, email, password_hash, is_admin, source, created_at, created_by, auth_provider, external_uid, last_seen_at) VALUES (?, NULL, NULL, 0, 'forward-link', unixepoch(), 'test', 'authentik', ?, unixepoch())",
		username, externalUID)
	if err != nil {
		t.Fatalf("seed attribution user: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

// TestCommitArchivedNodeSticksAndSupersedesOnChange verifies that an archived node
// whose file on disk has not changed is NOT re-ingested as a duplicate node (soft-delete sticks).
// When the file content DOES change, a successor is inserted and linked via superseded_by.
func TestCommitArchivedNodeSticksAndSupersedesOnChange(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	// 1. Ingest initial file.
	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/deleted.jpg", FileName: "deleted.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "1111111111111111"},
	}, 0)
	if err != nil || stats.Inserted != 1 {
		t.Fatalf("initial Commit: stats=%+v err=%v", stats, err)
	}
	node1 := mustGetLiveNode(t, database, "/exports/deleted.jpg")

	// 2. Soft-delete (archive) the node.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(ctx, node1.ID)
	}); err != nil {
		t.Fatalf("ArchiveMediaNode: %v", err)
	}

	// 3. Confirm node is no longer live.
	if _, err := database.Reader.GetLiveNodeByPath(ctx, "/exports/deleted.jpg"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetLiveNodeByPath after archive: want ErrNoRows, got %v", err)
	}

	// 4. Re-scan with exact same file/hash -- soft-delete must stick, no new node inserted.
	stats, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/deleted.jpg", FileName: "deleted.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "1111111111111111"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit on unchanged archived node: %v", err)
	}
	if stats.Inserted != 0 {
		t.Errorf("stats.Inserted = %d, want 0 (soft-delete must stick on unchanged content)", stats.Inserted)
	}
	if _, err := database.Reader.GetLiveNodeByPath(ctx, "/exports/deleted.jpg"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetLiveNodeByPath: want ErrNoRows (still archived), got %v", err)
	}

	// 5. File content at path changes -- successor should be inserted and linked via superseded_by,
	// while preserving the ARCHIVED state (delete intent maintained).
	stats, err = Commit(ctx, database, locationID, []Result{
		{Path: "/exports/deleted.jpg", FileName: "deleted.jpg", FileExt: "jpg", Size: 200, ModTime: time.Now(), FastHash: "2222222222222222"},
	}, 0)
	if err != nil {
		t.Fatalf("Commit on changed archived node: %v", err)
	}
	if stats.Inserted != 1 {
		t.Errorf("stats.Inserted = %d, want 1 (new version of file at path)", stats.Inserted)
	}

	// Successor preserves archive delete intent (not live).
	if _, err := database.Reader.GetLiveNodeByPath(ctx, "/exports/deleted.jpg"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetLiveNodeByPath: want ErrNoRows (successor preserves delete intent), got %v", err)
	}

	newNode, err := database.Reader.GetLatestNodeByPath(ctx, "/exports/deleted.jpg")
	if err != nil {
		t.Fatalf("GetLatestNodeByPath: %v", err)
	}
	if newNode.ID == node1.ID {
		t.Fatalf("newNode.ID == node1.ID (%d)", node1.ID)
	}
	if newNode.LifecycleState != "ARCHIVED" {
		t.Errorf("newNode.LifecycleState = %q, want ARCHIVED", newNode.LifecycleState)
	}

	// Previous archived node has superseded_by set to newNode.ID.
	archivedNode, err := database.Reader.GetMediaNodeByID(ctx, node1.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if !archivedNode.SupersededBy.Valid || archivedNode.SupersededBy.Int64 != newNode.ID {
		t.Errorf("archivedNode.SupersededBy = %v, want %d", archivedNode.SupersededBy, newNode.ID)
	}
}

// A byte-identical copy at a second path violates the live full_hash unique
// index. That must cost only the duplicate -- not roll back the other files
// in the same 64-result commit batch (which then re-failed on every scan).
func TestCommitDuplicateFullHashSkipsOnlyTheDuplicate(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	full := strings.Repeat("d", 64)

	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/archive/a.raw", FileName: "a.raw", FileExt: "raw", Size: 1, ModTime: time.Now(), FastHash: "1111111111111111", FullHash: full},
		{Path: "/archive/unrelated.raw", FileName: "unrelated.raw", FileExt: "raw", Size: 2, ModTime: time.Now(), FastHash: "2222222222222222", FullHash: strings.Repeat("e", 64)},
		{Path: "/archive/copy_of_a.raw", FileName: "copy_of_a.raw", FileExt: "raw", Size: 1, ModTime: time.Now(), FastHash: "1111111111111111", FullHash: full},
		{Path: "/archive/also_unrelated.raw", FileName: "also_unrelated.raw", FileExt: "raw", Size: 3, ModTime: time.Now(), FastHash: "3333333333333333", FullHash: strings.Repeat("f", 64)},
	}, 0)
	if err != nil {
		t.Fatalf("Commit: a duplicate in the batch failed the whole batch: %v", err)
	}
	if stats.Inserted != 3 {
		t.Fatalf("stats = %+v, want Inserted=3 (everything except the duplicate)", stats)
	}
	if stats.Duplicates != 1 {
		t.Fatalf("stats = %+v, want Duplicates=1", stats)
	}
	for _, p := range []string{"/archive/a.raw", "/archive/unrelated.raw", "/archive/also_unrelated.raw"} {
		mustGetLiveNode(t, database, p)
	}
	if _, err := database.Reader.GetLiveNodeByPath(ctx, "/archive/copy_of_a.raw"); err == nil {
		t.Fatal("the duplicate was inserted as a second live node")
	}
}

// A node indexed without a full hash (e.g. a transient hash failure) must get
// it backfilled when a later pass computes one, instead of the touched branch
// throwing the freshly computed hash away and leaving the node permanently
// NULL -- which also keeps its Tier-1 caches un-prunable.
func TestCommitTouchedBackfillsMissingFullHash(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	now := time.Now()

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/archive/m.raw", FileName: "m.raw", FileExt: "raw", Size: 5, ModTime: now, FastHash: "9999999999999999"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	if n := mustGetLiveNode(t, database, "/archive/m.raw"); n.FullHash != nil {
		t.Fatalf("setup: node already has full_hash %q", *n.FullHash)
	}

	full := strings.Repeat("7", 64)
	stats, err := Commit(ctx, database, locationID, []Result{
		{Path: "/archive/m.raw", FileName: "m.raw", FileExt: "raw", Size: 5, ModTime: now, FastHash: "9999999999999999", FullHash: full},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Touched != 1 {
		t.Fatalf("stats = %+v, want Touched=1", stats)
	}
	n := mustGetLiveNode(t, database, "/archive/m.raw")
	if n.FullHash == nil || *n.FullHash != full {
		t.Fatalf("full_hash = %v, want %q backfilled", n.FullHash, full)
	}
	if n.IndexingStatus != "INDEXED_FULL" {
		t.Fatalf("indexing_status = %q, want INDEXED_FULL", n.IndexingStatus)
	}
}

func TestMovePlausible(t *testing.T) {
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

// MarkNodeMissing/RebaseMissingNodePath act on a possibly stale earlier read;
// they must never flip a node that has meanwhile been trashed or archived.
func TestLifecycleWritesRefuseRetiredStates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/x/a.jpg", FileName: "a.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "1212121212121212"},
		{Path: "/x/b.jpg", FileName: "b.jpg", FileExt: "jpg", Size: 1, ModTime: time.Now(), FastHash: "3434343434343434"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	trashed := mustGetLiveNode(t, database, "/x/a.jpg")
	archived := mustGetLiveNode(t, database, "/x/b.jpg")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.MarkNodeTrashed(ctx, trashed.ID); err != nil {
			return err
		}
		return q.ArchiveMediaNode(ctx, archived.ID)
	}); err != nil {
		t.Fatal(err)
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range []int64{trashed.ID, archived.ID} {
			if err := q.MarkNodeMissing(ctx, id); err != nil {
				return err
			}
			if err := q.RebaseMissingNodePath(ctx, sqlcgen.RebaseMissingNodePathParams{
				ID: id, FilePath: fmt.Sprintf("/rebased/%d.jpg", id), FileName: "r.jpg", StorageLocationID: locationID, MtimeUnix: 1,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{trashed.ID: "TRASHED", archived.ID: "ARCHIVED"} {
		n, err := database.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if n.LifecycleState != want {
			t.Errorf("node %d lifecycle_state = %q, want %q (stale write must not change a retired node)", id, n.LifecycleState, want)
		}
		if strings.HasPrefix(n.FilePath, "/rebased/") {
			t.Errorf("node %d was rebased despite being %s", id, want)
		}
	}
}

// Trashing a Tier-3 master is logical-only (the bytes stay on disk), so the
// next scan sees the file again. It must not create a fresh ACTIVE node next
// to the TRASHED row -- that undid the user's trash and made a later restore
// fail with a path collision.
func TestCommitDoesNotResurrectLogicallyTrashedFile(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	now := time.Now()
	res := Result{Path: "/archive/keep.raw", FileName: "keep.raw", FileExt: "raw", Size: 4, ModTime: now, FastHash: "5656565656565656"}

	if _, err := Commit(ctx, database, locationID, []Result{res}, 0); err != nil {
		t.Fatal(err)
	}
	node := mustGetLiveNode(t, database, res.Path)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, node.ID) }); err != nil {
		t.Fatal(err)
	}

	stats, err := Commit(ctx, database, locationID, []Result{res}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Inserted != 0 {
		t.Fatalf("stats = %+v: a trashed file's unchanged bytes were re-indexed as a new node", stats)
	}
	if _, err := database.Reader.GetLiveNodeByPath(ctx, res.Path); err == nil {
		t.Fatal("a live node now exists at the trashed path")
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LifecycleState != "TRASHED" {
		t.Fatalf("lifecycle_state = %q, want TRASHED", got.LifecycleState)
	}

	// Changed content at that path is a genuinely new version and IS indexed.
	changed := res
	changed.FastHash = "7878787878787878"
	if stats, err := Commit(ctx, database, locationID, []Result{changed}, 0); err != nil || stats.Inserted != 1 {
		t.Fatalf("changed content: stats=%+v err=%v, want Inserted=1", stats, err)
	}
}

// A permanently deleted (purged) node is no longer the user's trash: the
// same bytes put back at its path (e.g. from a backup) are indexed as a
// new ACTIVE node instead of being skipped for good.
func TestCommitIndexesFileBackAtPurgedPath(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	res := Result{Path: "/archive/back.raw", FileName: "back.raw", FileExt: "raw", Size: 4, ModTime: time.Now(), FastHash: "9191919191919191"}

	if _, err := Commit(ctx, database, locationID, []Result{res}, 0); err != nil {
		t.Fatal(err)
	}
	node := mustGetLiveNode(t, database, res.Path)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.MarkNodeTrashed(ctx, node.ID); err != nil {
			return err
		}
		return q.RecordNodePurged(ctx, sqlcgen.RecordNodePurgedParams{NodeID: node.ID})
	}); err != nil {
		t.Fatal(err)
	}

	stats, err := Commit(ctx, database, locationID, []Result{res}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Inserted != 1 {
		t.Fatalf("stats = %+v, want the file at the purged path indexed as a new node", stats)
	}
	if live := mustGetLiveNode(t, database, res.Path); live.ID == node.ID {
		t.Fatal("the purged node itself came back")
	}
}

func TestIndexingStatusFor(t *testing.T) {
	full := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if got := IndexingStatusFor(&full); got != "INDEXED_FULL" {
		t.Errorf("with full hash: %q, want INDEXED_FULL", got)
	}
	if got := IndexingStatusFor(nil); got != "INDEXED_SHALLOW" {
		t.Errorf("nil full hash: %q, want INDEXED_SHALLOW", got)
	}
	empty := ""
	if got := IndexingStatusFor(&empty); got != "INDEXED_SHALLOW" {
		t.Errorf("empty full hash: %q, want INDEXED_SHALLOW", got)
	}
}

// A probed altitude reaches node_metadata through the real commit path, under
// the keys the location API reads.
func TestPersistExifMetadataWritesAltitude(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)

	if _, err := Commit(ctx, database, locationID, []Result{
		{Path: "/exports/alt.jpg", FileName: "alt.jpg", FileExt: "jpg", Size: 100, ModTime: time.Now(), FastHash: "cccccccccccccccc"},
	}, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	node := mustGetLiveNode(t, database, "/exports/alt.jpg")

	alt, rel, abs := -12.5, 85.2, 2312.0
	exif := &probe.ExifResult{GPSAltitude: &alt, RelativeAltitude: &rel, AbsoluteAltitude: &abs}
	if err := PersistExifMetadata(ctx, database, node.ID, exif, nil); err != nil {
		t.Fatalf("PersistExifMetadata: %v", err)
	}
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Source+"\x00"+r.Key] = r.Value
	}
	for k, want := range map[string]string{
		"exiftool\x00Composite:GPSAltitude": "-12.5",
		"exiftool\x00DJI:RelativeAltitude":  "85.2",
		"exiftool\x00DJI:AbsoluteAltitude":  "2312",
	} {
		if got[k] != want {
			t.Errorf("metadata[%q] = %q, want %q", k, got[k], want)
		}
	}
}
