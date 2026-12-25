package pipeline

import (
	"context"
	"encoding/json"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// TestMarkUnseenNodesMissingScopedToLocation: the set-based MISSING sweep is
// scoped by storage_location_id -- a scan of one mount must never touch
// another mount's nodes, even when both are stale.
func TestMarkUnseenNodesMissingScopedToLocation(t *testing.T) {
	t.Parallel()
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
		// KeepActive is this call's "exclude these paths" list; production
		// passes the pass's seen-but-uncertain set marshaled as a JSON array string
		// into json_each(sqlc.arg(keep_active_paths)).
		jsonKeepActive, _ := json.Marshal([]string{""})
		ids, err := q.MarkUnseenNodesMissing(ctx, sqlcgen.MarkUnseenNodesMissingParams{
			StorageLocationID: locA, LastSeenAt: 9, KeepActivePaths: string(jsonKeepActive), KeepIds: "[]",
		})
		n = int64(len(ids))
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

func floatPtr(f float64) *float64 { return &f }

func TestCommitDropsStaleAudioPictureRows(t *testing.T) {
	t.Parallel()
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

// TestCapTruncatedMetadataIsStableAcrossPasses: #105's diff runs on the
// already-sorted-and-capped key set, not the raw kv map -- otherwise a large,
// stable metadata set past metadataCap would spuriously "change" every pass
// as tail keys sort in and out of the capped window. Two identical passes
// with a source over the cap must write nothing on the second.
func TestCapTruncatedMetadataIsStableAcrossPasses(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// ARCHIVED means "superseded version": it never hides a file found at its path.
// The new node is ACTIVE and takes over an archived row that had no successor.
func TestCommitFileAtArchivedPathIsLiveAndSupersedes(t *testing.T) {
	t.Parallel()
	for name, fastHash := range map[string]string{
		"unchanged bytes": "1111111111111111",
		"changed bytes":   "2222222222222222",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := openTestDB(t)
			ctx := context.Background()
			locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
			commit := func(fastHash string) Stats {
				t.Helper()
				stats, err := Commit(ctx, database, locationID, []Result{
					{Path: "/exports/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 100, ModTime: time.Unix(1_700_000_000, 0), FastHash: fastHash},
				}, 0)
				if err != nil {
					t.Fatalf("Commit: %v", err)
				}
				return stats
			}
			commit("1111111111111111")
			old := mustGetLiveNode(t, database, "/exports/p.jpg")
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.ArchiveMediaNode(ctx, old.ID)
			}); err != nil {
				t.Fatalf("ArchiveMediaNode: %v", err)
			}

			if stats := commit(fastHash); stats.Inserted != 1 {
				t.Errorf("stats.Inserted = %d, want 1", stats.Inserted)
			}
			node := mustGetLiveNode(t, database, "/exports/p.jpg")
			if node.ID == old.ID || node.LifecycleState != "ACTIVE" {
				t.Errorf("node = id %d state %q, want a new ACTIVE node", node.ID, node.LifecycleState)
			}
			archived, err := database.Reader.GetMediaNodeByID(ctx, old.ID)
			if err != nil {
				t.Fatalf("GetMediaNodeByID: %v", err)
			}
			if archived.LifecycleState != "ARCHIVED" || archived.SupersededBy.Int64 != node.ID {
				t.Errorf("old = state %q superseded_by %v, want ARCHIVED superseded by %d", archived.LifecycleState, archived.SupersededBy, node.ID)
			}
		})
	}
}

func TestCommitNewFileAfterRenameOfVersionedPathIsLive(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	now := time.Unix(1_700_000_000, 0)
	commit := func(rs ...Result) {
		t.Helper()
		if _, err := Commit(ctx, database, loc, rs, 0); err != nil {
			t.Fatal(err)
		}
	}
	commit(Result{Path: "/e/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 10, ModTime: now, FastHash: "aaaaaaaaaaaaaaaa"})
	original := mustGetLiveNode(t, database, "/e/p.jpg")
	// in-place edit -> version collision, successor S at /e/p.jpg
	commit(Result{Path: "/e/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 11, ModTime: now.Add(time.Minute), FastHash: "bbbbbbbbbbbbbbbb"})
	s := mustGetLiveNode(t, database, "/e/p.jpg")
	// rename p.jpg -> q.jpg: the sweep marks S missing, the next commit rebases it
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, s.ID) }); err != nil {
		t.Fatal(err)
	}
	commit(Result{Path: "/e/q.jpg", FileName: "q.jpg", FileExt: "jpg", Size: 11, ModTime: now.Add(time.Minute), FastHash: "bbbbbbbbbbbbbbbb"})
	// brand-new file saved as p.jpg
	commit(Result{Path: "/e/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 12, ModTime: now.Add(2 * time.Minute), FastHash: "cccccccccccccccc"})

	if node := mustGetLiveNode(t, database, "/e/p.jpg"); node.LifecycleState != "ACTIVE" {
		t.Errorf("new file state = %q, want ACTIVE", node.LifecycleState)
	}
	// The original's successor moved to q.jpg; the new file must not claim it.
	archived, err := database.Reader.GetMediaNodeByID(ctx, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.SupersededBy.Int64 != s.ID {
		t.Errorf("original superseded_by = %v, want %d", archived.SupersededBy, s.ID)
	}
}

func TestCommitUniqueContentAfterDuplicateArchiveIsLive(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	loc := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	c1, c2, c3 := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	now := time.Unix(1_700_000_000, 0)
	commit := func(rs ...Result) {
		t.Helper()
		if _, err := Commit(ctx, database, loc, rs, 0); err != nil {
			t.Fatal(err)
		}
	}
	commit(
		Result{Path: "/archive/a.raw", FileName: "a.raw", FileExt: "raw", Size: 10, ModTime: now, FastHash: "1111111111111111", FullHash: c1},
		Result{Path: "/archive/b.raw", FileName: "b.raw", FileExt: "raw", Size: 20, ModTime: now, FastHash: "2222222222222222", FullHash: c2},
	)
	// cp b.raw a.raw: version collision onto content held elsewhere, no successor
	commit(Result{Path: "/archive/a.raw", FileName: "a.raw", FileExt: "raw", Size: 20, ModTime: now.Add(time.Minute), FastHash: "2222222222222222", FullHash: c2})
	// a.raw then overwritten with new unique content; the second pass checks a
	// rescan does not hide it again
	for range 2 {
		commit(Result{Path: "/archive/a.raw", FileName: "a.raw", FileExt: "raw", Size: 30, ModTime: now.Add(2 * time.Minute), FastHash: "3333333333333333", FullHash: c3})
	}
	if node := mustGetLiveNode(t, database, "/archive/a.raw"); node.LifecycleState != "ACTIVE" {
		t.Errorf("new content state = %q, want ACTIVE", node.LifecycleState)
	}
}

// An ARCHIVED row at the target path must not bypass move detection: a MISSING
// node with the same bytes is rebased there instead of a new node being inserted.
func TestCommitMoveOntoArchivedPathRebasesMissingNode(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	now := time.Unix(1_700_000_000, 0)
	commit := func(r Result) Stats {
		t.Helper()
		stats, err := Commit(ctx, database, loc, []Result{r}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	commit(Result{Path: "/e/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 10, ModTime: now, FastHash: "aaaaaaaaaaaaaaaa"})
	archived := mustGetLiveNode(t, database, "/e/p.jpg")
	commit(Result{Path: "/e/old.jpg", FileName: "old.jpg", FileExt: "jpg", Size: 11, ModTime: now, FastHash: "bbbbbbbbbbbbbbbb"})
	moved := mustGetLiveNode(t, database, "/e/old.jpg")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.ArchiveMediaNode(ctx, archived.ID); err != nil {
			return err
		}
		return q.MarkNodeMissing(ctx, moved.ID)
	}); err != nil {
		t.Fatal(err)
	}

	stats := commit(Result{Path: "/e/p.jpg", FileName: "p.jpg", FileExt: "jpg", Size: 11, ModTime: now, FastHash: "bbbbbbbbbbbbbbbb"})
	if stats.Moved != 1 || stats.Inserted != 0 {
		t.Errorf("stats = %+v, want Moved=1 Inserted=0", stats)
	}
	if node := mustGetLiveNode(t, database, "/e/p.jpg"); node.ID != moved.ID {
		t.Errorf("live node at /e/p.jpg = %d, want the rebased node %d", node.ID, moved.ID)
	}
}

// A byte-identical copy at a second path violates the live full_hash unique
// index. That must cost only the duplicate -- not roll back the other files
// in the same 64-result commit batch (which then re-failed on every scan).
func TestCommitDuplicateFullHashSkipsOnlyTheDuplicate(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// MarkNodeMissing/RebaseMissingNodePath act on a possibly stale earlier read;
// they must never flip a node that has meanwhile been trashed or archived.
func TestLifecycleWritesRefuseRetiredStates(t *testing.T) {
	t.Parallel()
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
			rows, err := q.RebaseMissingNodePath(ctx, sqlcgen.RebaseMissingNodePathParams{
				ID: id, FilePath: fmt.Sprintf("/rebased/%d.jpg", id), FileName: "r.jpg", StorageLocationID: locationID, MtimeUnix: 1,
			})
			if err != nil {
				return err
			}
			if rows != 0 {
				t.Errorf("node %d: rebase changed %d rows, want 0", id, rows)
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
