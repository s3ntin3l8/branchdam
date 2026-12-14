package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestFrameSetResolverUnprefixedFolder(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	root := filepath.Join(t.TempDir(), "timelapse")
	var locID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     t.Name(),
			RootPath: root,
			Tier:     "TIER3_MASTER_ARCHIVE",
		})
		locID = loc.ID
		return err
	}); err != nil {
		t.Fatalf("create storage location: %v", err)
	}

	engine := NewEngine(database, nil, FrameSetResolver{})
	at := time.Date(2026, time.August, 16, 12, 0, 0, 0, time.UTC)

	seedFrame := func(relDir, name string, offset time.Duration) sqlcgen.MediaNode {
		t.Helper()
		ts := at.Add(offset)
		return seedNode(t, database, locID, nodeFixture{
			Path:        filepath.Join(root, relDir, name),
			FileName:    name,
			FileExt:     "dng",
			CameraModel: "PP-101",
			CapturedAt:  &ts,
		})
	}

	// Unprefixed set folder under a "timelapse" ancestor within the storage location.
	f1 := seedFrame("2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0001.DNG", 0)
	f2 := seedFrame("2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0002.DNG", 2*time.Second)
	f3 := seedFrame("2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0003.DNG", 4*time.Second)

	// Unprefixed folder directly in the root of a location named "timelapse":
	// the "timelapse" folder is outside the storage location, so it is not a set folder.
	noAnc1 := seedFrame("PP-101_001_0276", "TIMELAPSE_0001.DNG", 0)
	noAnc2 := seedFrame("PP-101_001_0276", "TIMELAPSE_0002.DNG", 2*time.Second)

	for _, n := range []sqlcgen.MediaNode{f1, f2, f3, noAnc1, noAnc2} {
		if _, _, err := engine.ResolveAndCommit(ctx, asGraphNode(n)); err != nil {
			t.Fatalf("ResolveAndCommit(%s): %v", n.FilePath, err)
		}
	}

	for _, target := range []sqlcgen.MediaNode{f2, f3} {
		edge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID:     f1.ID,
			TargetNodeID:     target.ID,
			RelationshipType: "FRAME_OF",
		})
		if err != nil {
			t.Fatalf("expected FRAME_OF edge %s -> %s: %v", f1.FileName, target.FileName, err)
		}
		if edge.IsActive != 1 || edge.Resolver != frameSetResolver || edge.ReviewState != "AUTO_ACCEPTED" {
			t.Fatalf("unexpected FRAME_OF edge %s -> %s: %+v", f1.FileName, target.FileName, edge)
		}
	}

	if _, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID:     noAnc1.ID,
		TargetNodeID:     noAnc2.ID,
		RelationshipType: "FRAME_OF",
	}); err == nil {
		t.Fatalf("unexpected FRAME_OF edge for folder without timelapse ancestor inside storage location")
	}
}

func TestUnprefixedStemExclusionRespectsLocationRoot(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	root := filepath.Join(t.TempDir(), "timelapse")
	var locID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     t.Name(),
			RootPath: root,
			Tier:     "TIER3_MASTER_ARCHIVE",
		})
		locID = loc.ID
		return err
	}); err != nil {
		t.Fatalf("create storage location: %v", err)
	}

	at1 := time.Date(2026, time.August, 16, 12, 0, 0, 0, time.UTC)
	seed := func(relDir, name, ext string) sqlcgen.MediaNode {
		t.Helper()
		return seedNode(t, database, locID, nodeFixture{
			Path:        filepath.Join(root, relDir, name),
			FileName:    name,
			FileExt:     ext,
			CameraModel: "PP-101",
			CapturedAt:  &at1,
		})
	}

	// Both sets have a "timelapse" ancestor inside the storage location:
	// FilenameStemResolver must not link DNG -> JPG across different sets.
	inLoc1 := seed("2026/08/timelapse/PP-101_001_0275", "TIMELAPSE_0001.DNG", "dng")
	inLoc2 := seed("2026/08/timelapse/PP-101_001_0278", "TIMELAPSE_0001.JPG", "jpg")

	// Both folders sit directly under a storage root named "timelapse" (ancestor
	// is above the root): they are NOT set folders, so FilenameStemResolver
	// treats them as ordinary files rather than excluding them as cross-set.
	aboveRoot1 := seed("PP-101_001_0276", "TIMELAPSE_0001.DNG", "dng")
	aboveRoot2 := seed("PP-101_001_0277", "TIMELAPSE_0001.JPG", "jpg")

	engine := NewEngine(database, nil, FilenameStemResolver{})
	for _, n := range []sqlcgen.MediaNode{inLoc1, inLoc2, aboveRoot1, aboveRoot2} {
		if _, _, err := engine.ResolveAndCommit(ctx, asGraphNode(n)); err != nil {
			t.Fatalf("ResolveAndCommit(%s): %v", n.FilePath, err)
		}
	}

	for _, pair := range [][2]int64{{inLoc1.ID, inLoc2.ID}, {inLoc2.ID, inLoc1.ID}} {
		for _, rel := range []string{"DERIVED_FROM", "PROXY_OF", "FINAL_EXPORT"} {
			if _, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
				SourceNodeID:     pair[0],
				TargetNodeID:     pair[1],
				RelationshipType: rel,
			}); err == nil {
				t.Fatalf("unexpected cross-set %s edge between %d and %d", rel, pair[0], pair[1])
			}
		}
	}

	if _, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID:     aboveRoot1.ID,
		TargetNodeID:     aboveRoot2.ID,
		RelationshipType: "FINAL_EXPORT",
	}); err != nil {
		t.Fatalf("expected filename_stem edge when timelapse ancestor is above storage root: %v", err)
	}

	// RetireCrossSetStemEdges must also respect the storage root boundary:
	// an edge between in-location unprefixed sets is retired, while one whose
	// only "timelapse" ancestor is above the root stays active.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID:     inLoc1.ID,
			TargetNodeID:     inLoc2.ID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       0.75,
			Tier:             2,
			Resolver:         "filename_stem",
			ReviewState:      "NEEDS_REVIEW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed legacy cross-set stem edge: %v", err)
	}

	retired, err := RetireCrossSetStemEdges(ctx, database)
	if err != nil {
		t.Fatalf("RetireCrossSetStemEdges: %v", err)
	}
	if retired != 1 {
		t.Fatalf("RetireCrossSetStemEdges retired = %d, want 1", retired)
	}

	aboveEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID:     aboveRoot1.ID,
		TargetNodeID:     aboveRoot2.ID,
		RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("get above-root edge: %v", err)
	}
	if aboveEdge.IsActive != 1 {
		t.Fatalf("above-root edge is_active = %d, want 1", aboveEdge.IsActive)
	}
}
