package graph

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestHeuristicSpatialTemporalResolver(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(1 * time.Second)
	phashParent := int64(0x0000000000000000)
	phashClose := int64(0x000000000000000F) // Hamming distance 4 (<= 10)
	phashFar := int64(0x00000000FFFFFFFF)   // Hamming distance 32 (> 10)

	// Parent nodes
	parentFull := seedNode(t, database, locationID, nodeFixture{
		Path:         "/parent_full.arw",
		FileName:     "parent_full.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL_XYZ",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t0,
		PHash:        &phashParent,
	})

	parentNoPHash := seedNode(t, database, locationID, nodeFixture{
		Path:         "/parent_nophash.arw",
		FileName:     "parent_nophash.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL_XYZ2",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t0,
	})

	_ = seedNode(t, database, locationID, nodeFixture{
		Path:         "/parent_far.arw",
		FileName:     "parent_far.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL_XYZ3",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t0,
		PHash:        &phashParent,
	})

	// Children nodes
	childFull := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child_full.jpg",
		FileName:     "child_full.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL_XYZ",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t1,
		PHash:        &phashClose,
	})

	childNoPHash := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child_nophash.jpg",
		FileName:     "child_nophash.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL_XYZ2",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t1,
	})

	childFarPHash := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child_far.jpg",
		FileName:     "child_far.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL_XYZ3",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t1,
		PHash:        &phashFar,
	})

	r := HeuristicSpatialTemporalResolver{}
	engine := NewEngine(database, nil, r)

	// Case 1: Full match (Serial + Lens + Time + pHash <= 10) -> score 0.89 -> AUTO_ACCEPTED
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childFull))
	if err != nil {
		t.Fatalf("ResolveAndCommit full: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("full match edges = %d, want 1", len(edges))
	}
	if edges[0].SourceNodeID != parentFull.ID {
		t.Errorf("SourceNodeID = %d, want %d", edges[0].SourceNodeID, parentFull.ID)
	}
	if edges[0].Confidence != 0.89 {
		t.Errorf("Confidence = %v, want 0.89", edges[0].Confidence)
	}
	if edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("ReviewState = %q, want AUTO_ACCEPTED", edges[0].ReviewState)
	}

	// Case 2: Missing pHash (NULL phash) -> capped at 0.79 -> NEEDS_REVIEW
	edgesNoPHash, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childNoPHash))
	if err != nil {
		t.Fatalf("ResolveAndCommit no pHash: %v", err)
	}
	if len(edgesNoPHash) != 1 {
		t.Fatalf("no pHash edges = %d, want 1", len(edgesNoPHash))
	}
	if edgesNoPHash[0].SourceNodeID != parentNoPHash.ID {
		t.Errorf("SourceNodeID = %d, want %d", edgesNoPHash[0].SourceNodeID, parentNoPHash.ID)
	}
	if edgesNoPHash[0].Confidence != 0.79 {
		t.Errorf("Confidence = %v, want 0.79 (capped below 0.80)", edgesNoPHash[0].Confidence)
	}
	if edgesNoPHash[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("ReviewState = %q, want NEEDS_REVIEW", edgesNoPHash[0].ReviewState)
	}

	// Case 3: Far pHash (Hamming distance > 10) -> no candidate emitted
	edgesFar, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childFarPHash))
	if err != nil {
		t.Fatalf("ResolveAndCommit far pHash: %v", err)
	}
	if len(edgesFar) != 0 {
		t.Errorf("far pHash emitted %d candidates, want 0 (Hamming > 10 dropped)", len(edgesFar))
	}

	// Case 4: Base-only match (Serial + Time + pHash <= 10, but different lens) -> score 0.79 -> NEEDS_REVIEW
	parentDiffLens := seedNode(t, database, locationID, nodeFixture{
		Path:         "/parent_difflens.arw",
		FileName:     "parent_difflens.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL_XYZ4",
		LensModel:    "FE 24mm F1.4 GM",
		CapturedAt:   &t0,
		PHash:        &phashParent,
	})
	childDiffLens := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child_difflens.jpg",
		FileName:     "child_difflens.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL_XYZ4",
		LensModel:    "FE 50mm F1.2 GM",
		CapturedAt:   &t1,
		PHash:        &phashClose,
	})
	edgesDiffLens, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childDiffLens))
	if err != nil {
		t.Fatalf("ResolveAndCommit diff lens: %v", err)
	}
	if len(edgesDiffLens) != 1 {
		t.Fatalf("diff lens edges = %d, want 1", len(edgesDiffLens))
	}
	if edgesDiffLens[0].SourceNodeID != parentDiffLens.ID {
		t.Errorf("SourceNodeID = %d, want %d", edgesDiffLens[0].SourceNodeID, parentDiffLens.ID)
	}
	if edgesDiffLens[0].Confidence != 0.79 {
		t.Errorf("Confidence = %v, want 0.79 (0.70 base + 0.09 phash)", edgesDiffLens[0].Confidence)
	}
	if edgesDiffLens[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("ReviewState = %q, want NEEDS_REVIEW", edgesDiffLens[0].ReviewState)
	}

	// Case 5: Guard checks (empty serial / nil capture time)
	noSerialCandidates, err := r.Resolve(ctx, Node{ID: 99, CameraSerial: "", CapturedAt: &t0}, NewLookup(database.Reader))
	if err != nil || len(noSerialCandidates) != 0 {
		t.Errorf("empty serial returned %d candidates, want 0", len(noSerialCandidates))
	}
	noTimeCandidates, err := r.Resolve(ctx, Node{ID: 99, CameraSerial: "SERIAL_XYZ", CapturedAt: nil}, NewLookup(database.Reader))
	if err != nil || len(noTimeCandidates) != 0 {
		t.Errorf("nil CapturedAt returned %d candidates, want 0", len(noTimeCandidates))
	}
}

func TestHeuristicSpatialTemporalResolverVideoPHash(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	t1 := t0.Add(1 * time.Second)

	phashParent := int64(0x0f0f0f0f0f0f0f0f)
	phashClose := int64(0x0f0f0f0f0f0f0f00) // Hamming distance = 4 (<= 10)
	phashFar := ^phashParent                // Hamming distance = 64 (> 10)

	parentFar := seedNode(t, database, locationID, nodeFixture{
		Path:         "/vid_parent_far.arw",
		FileName:     "vid_parent_far.arw",
		FileExt:      "arw",
		CameraSerial: "VID_SERIAL_1",
		LensModel:    "FE 24-70mm F2.8 GM II",
		CapturedAt:   &t0,
		PHash:        &phashParent,
	})
	childVideoFar := seedNode(t, database, locationID, nodeFixture{
		Path:         "/vid_child_far.mp4",
		FileName:     "vid_child_far.mp4",
		FileExt:      "mp4",
		CameraSerial: "VID_SERIAL_1",
		LensModel:    "FE 24-70mm F2.8 GM II",
		CapturedAt:   &t1,
		PHash:        &phashFar,
	})
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: childVideoFar.ID,
			Source: "internal",
			Key:    "internal:phash_source",
			Value:  "video_frame@1000",
		})
	}); err != nil {
		t.Fatalf("InsertNodeMetadata video far: %v", err)
	}

	parentClose := seedNode(t, database, locationID, nodeFixture{
		Path:         "/vid_parent_close.arw",
		FileName:     "vid_parent_close.arw",
		FileExt:      "arw",
		CameraSerial: "VID_SERIAL_2",
		LensModel:    "FE 24-70mm F2.8 GM II",
		CapturedAt:   &t0,
		PHash:        &phashParent,
	})
	childVideoClose := seedNode(t, database, locationID, nodeFixture{
		Path:         "/vid_child_close.mp4",
		FileName:     "vid_child_close.mp4",
		FileExt:      "mp4",
		CameraSerial: "VID_SERIAL_2",
		LensModel:    "FE 24-70mm F2.8 GM II",
		CapturedAt:   &t1,
		PHash:        &phashClose,
	})
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: childVideoClose.ID,
			Source: "internal",
			Key:    "internal:phash_source",
			Value:  "video_frame@500",
		})
	}); err != nil {
		t.Fatalf("InsertNodeMetadata video close: %v", err)
	}

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})

	// Distant video frame (dist > 10) must NOT be dropped; it keeps the 0.79 NEEDS_REVIEW candidate.
	edgesFar, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childVideoFar))
	if err != nil {
		t.Fatalf("ResolveAndCommit video far: %v", err)
	}
	if len(edgesFar) != 1 {
		t.Fatalf("video far edges = %d, want 1", len(edgesFar))
	}
	if edgesFar[0].SourceNodeID != parentFar.ID {
		t.Errorf("video far SourceNodeID = %d, want %d", edgesFar[0].SourceNodeID, parentFar.ID)
	}
	if edgesFar[0].Confidence != 0.79 {
		t.Errorf("video far Confidence = %v, want 0.79", edgesFar[0].Confidence)
	}
	if edgesFar[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("video far ReviewState = %q, want NEEDS_REVIEW", edgesFar[0].ReviewState)
	}

	// Matching video frame (dist <= 10) still awards +0.09 -> 0.89 -> AUTO_ACCEPTED.
	edgesClose, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childVideoClose))
	if err != nil {
		t.Fatalf("ResolveAndCommit video close: %v", err)
	}
	if len(edgesClose) != 1 {
		t.Fatalf("video close edges = %d, want 1", len(edgesClose))
	}
	if edgesClose[0].SourceNodeID != parentClose.ID {
		t.Errorf("video close SourceNodeID = %d, want %d", edgesClose[0].SourceNodeID, parentClose.ID)
	}
	if edgesClose[0].Confidence != 0.89 {
		t.Errorf("video close Confidence = %v, want 0.89", edgesClose[0].Confidence)
	}
	if edgesClose[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("video close ReviewState = %q, want AUTO_ACCEPTED", edgesClose[0].ReviewState)
	}
}

// TestHeuristicSpatialTemporalResolverSameFormatBurstProducesNoEdges backs
// #162: a continuous-drive burst of same-format frames (all raw, here) must
// produce zero candidates -- with no raw->export role asymmetry, there is
// no principled way to pick a direction, so the resolver must decline
// rather than link them arbitrarily.
func TestHeuristicSpatialTemporalResolverSameFormatBurstProducesNoEdges(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	phash := int64(0x0000000000000000)

	var last sqlcgen.MediaNode
	for i := 0; i < 6; i++ {
		capturedAt := t0.Add(time.Duration(i) * 200 * time.Millisecond)
		last = seedNode(t, database, locationID, nodeFixture{
			Path: fmt.Sprintf("/burst_%d.arw", i), FileName: fmt.Sprintf("burst_%d.arw", i), FileExt: "arw",
			CameraSerial: "SERIAL_BURST", LensModel: "FE 85mm F1.4 GM", CapturedAt: &capturedAt, PHash: &phash,
		})
	}

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(last))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("got %d edges among 6 same-format (.arw) burst siblings, want 0: %+v", len(edges), edges)
	}
}

// TestHeuristicSpatialTemporalResolverPicksSingleBestRawMatch backs #162: a
// mixed-format burst (several raw candidates in-window for one export
// child) must not still produce a small cross-linked mesh -- the resolver
// picks exactly one match, the lowest Hamming distance.
func TestHeuristicSpatialTemporalResolverPicksSingleBestRawMatch(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(1 * time.Second)
	phashChild := int64(0x0000000000000000)
	phashClosest := int64(0x0000000000000003)  // Hamming distance 2
	phashMiddle := int64(0x000000000000000F)   // Hamming distance 4
	phashFarthest := int64(0x00000000000000FF) // Hamming distance 8

	seedNode(t, database, locationID, nodeFixture{
		Path: "/parent_middle.arw", FileName: "parent_middle.arw", FileExt: "arw",
		CameraSerial: "SERIAL_MULTI", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t0, PHash: &phashMiddle,
	})
	parentClosest := seedNode(t, database, locationID, nodeFixture{
		Path: "/parent_closest.arw", FileName: "parent_closest.arw", FileExt: "arw",
		CameraSerial: "SERIAL_MULTI", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t0, PHash: &phashClosest,
	})
	seedNode(t, database, locationID, nodeFixture{
		Path: "/parent_farthest.arw", FileName: "parent_farthest.arw", FileExt: "arw",
		CameraSerial: "SERIAL_MULTI", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t0, PHash: &phashFarthest,
	})

	child := seedNode(t, database, locationID, nodeFixture{
		Path: "/child.jpg", FileName: "child.jpg", FileExt: "jpg",
		CameraSerial: "SERIAL_MULTI", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t1, PHash: &phashChild,
	})

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(child))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges among 3 in-window raw candidates, want 1 (single best match): %+v", len(edges), edges)
	}
	if edges[0].SourceNodeID != parentClosest.ID {
		t.Errorf("SourceNodeID = %d, want %d (lowest Hamming distance)", edges[0].SourceNodeID, parentClosest.ID)
	}
}

// TestHeuristicSpatialTemporalResolverFullTieBreaksOnLowestParentID backs
// #162: two RAW parents that tie on confidence, Hamming distance, AND time
// delta -- a real scenario for burst siblings sharing lens/pHash/timestamp,
// not a hypothetical -- must resolve to a stable winner rather than falling
// back to whatever order the underlying SQL scan happens to return rows in
// (ListTier3Candidates has no ORDER BY). Run with -count=1 so this can't
// pass by coincidentally matching a cached, order-dependent result.
func TestHeuristicSpatialTemporalResolverFullTieBreaksOnLowestParentID(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(1 * time.Second)
	phash := int64(0x0000000000000000)

	parentA := seedNode(t, database, locationID, nodeFixture{
		Path: "/parent_a.arw", FileName: "parent_a.arw", FileExt: "arw",
		CameraSerial: "SERIAL_TIE", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t0, PHash: &phash,
	})
	parentB := seedNode(t, database, locationID, nodeFixture{
		Path: "/parent_b.arw", FileName: "parent_b.arw", FileExt: "arw",
		CameraSerial: "SERIAL_TIE", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t0, PHash: &phash,
	})
	child := seedNode(t, database, locationID, nodeFixture{
		Path: "/child.jpg", FileName: "child.jpg", FileExt: "jpg",
		CameraSerial: "SERIAL_TIE", LensModel: "FE 85mm F1.4 GM", CapturedAt: &t1, PHash: &phash,
	})

	wantWinner := parentA.ID
	if parentB.ID < wantWinner {
		wantWinner = parentB.ID
	}

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(child))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges among 2 fully-tied raw candidates, want 1: %+v", len(edges), edges)
	}
	if edges[0].SourceNodeID != wantWinner {
		t.Errorf("SourceNodeID = %d, want %d (lowest parent node ID, the final tie-break)", edges[0].SourceNodeID, wantWinner)
	}
}
