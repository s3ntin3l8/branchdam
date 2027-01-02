package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type stemLookup struct {
	Lookup
	nodes []Node
}

func (l stemLookup) ByFilenameStem(_ context.Context, stem string) ([]Node, error) {
	var matches []Node
	for _, node := range l.nodes {
		if node.FilenameStem == stem {
			matches = append(matches, node)
		}
	}
	return matches, nil
}

func TestFilenameStemAudioCompanion(t *testing.T) {
	const audioName = "DJI_20260814061618_0027_D.AAC"
	const videoName = "DJI_20260814061618_0027_D.MP4"
	for _, tt := range []struct {
		name        string
		audioPath   string
		siblingPath string
		companion   bool
		skip        bool
	}{
		{"same directory", "/dcim/" + audioName, "/dcim/" + videoName, true, false},
		{"different directories", "/dcim/" + audioName, "/other/" + videoName, false, false},
		{"two audio files", "/dcim/clip.aac", "/dcim/clip.mp3", false, false},
		{"index-suffixed video", "/dcim/clip.aac", "/dcim/clip-2.mp4", false, true},
		{"proxy suffix", "/dcim/clip_proxy.aac", "/dcim/clip_proxy.mp4", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := func(id int64, path string) Node {
				name := filepath.Base(path)
				return Node{ID: id, FilePath: path, FileName: name, FileExt: filepath.Ext(path),
					FilenameStem: naming.Stem(name), CameraModel: "shared model"}
			}
			audio, sibling := node(1, tt.audioPath), node(2, tt.siblingPath)
			l := stemLookup{nodes: []Node{audio, sibling}}
			for _, child := range l.nodes {
				got, err := (FilenameStemResolver{}).Resolve(context.Background(), child, l)
				if err != nil {
					t.Fatal(err)
				}
				if tt.skip {
					if len(got) != 0 {
						t.Fatalf("resolving %s: got %+v, want no candidate", child.FileName, got)
					}
					continue
				}
				if len(got) != 1 {
					t.Fatalf("resolving %s: got %+v, want one candidate", child.FileName, got)
				}
				c := got[0]
				if tt.companion {
					if c.ParentID != sibling.ID || c.ChildID != audio.ID || c.Rel != "DERIVED_FROM" ||
						c.Confidence != 0.90 || c.Evidence["audio_companion"] != true || c.Evidence["same_camera_model"] != nil {
						t.Errorf("resolving %s: got %+v, want video → AAC at 0.90 with audio-companion evidence", child.FileName, c)
					}
				} else if c.ChildID != child.ID || c.Rel != "DERIVED_FROM" || c.Evidence["audio_companion"] != nil {
					t.Errorf("resolving %s: got %+v, want ordinary filename-stem candidate", child.FileName, c)
				}
			}
		})
	}
}

// TestFilenameStemAllBoostsReachesAutoAccept: same stem + same capture day +
// same camera_model + same directory stacks to the 0.90 clamp, which meets
// (not exceeds) the auto-accept threshold.
func TestFilenameStemAllBoostsReachesAutoAccept(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/DSC01234.ARW", FileName: "DSC01234.ARW", FileExt: "arw",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/DSC01234.jpg", FileName: "DSC01234.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
	}
	if edges[0].Confidence != 0.90 {
		t.Errorf("confidence = %v, want 0.90 (clamped)", edges[0].Confidence)
	}
	if edges[0].RelationshipType != "CAMERA_PAIR" {
		t.Errorf("relationship_type = %q, want CAMERA_PAIR", edges[0].RelationshipType)
	}
	if edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED", edges[0].ReviewState)
	}
}

func TestFilenameStemTreatsPEFAndSRWAsRawParents(t *testing.T) {
	for _, ext := range []string{"pef", "srw"} {
		t.Run(ext, func(t *testing.T) {
			database := openTestDB(t)
			ctx := context.Background()
			locationID := seedLocation(t, database)
			raw := seedNode(t, database, locationID, nodeFixture{
				Path: "/photos/IMG_1234." + ext, FileName: "IMG_1234." + ext, FileExt: "." + ext,
			})
			export := seedNode(t, database, locationID, nodeFixture{
				Path: "/photos/IMG_1234.jpg", FileName: "IMG_1234.jpg", FileExt: ".jpg",
			})

			// Start at the RAW node to exercise the resolver's direction swap.
			edges, _, err := newEngine(database).ResolveAndCommit(ctx, asGraphNode(raw))
			if err != nil {
				t.Fatalf("ResolveAndCommit: %v", err)
			}
			if len(edges) != 1 {
				t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
			}
			edge := edges[0]
			if edge.SourceNodeID != raw.ID || edge.TargetNodeID != export.ID || edge.RelationshipType != "FINAL_EXPORT" {
				t.Errorf("edge = %+v, want FINAL_EXPORT from RAW %d to JPEG %d", edge, raw.ID, export.ID)
			}
		})
	}
}

// TestFilenameStemWeakMatchNeedsReview: stem match alone (no day/camera/dir
// corroboration) lands at the 0.60 base, well under auto-accept, and shows
// up in the audit queue.
func TestFilenameStemWeakMatchNeedsReview(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	oldDay := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	newDay := time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)
	seedNode(t, database, locationID, nodeFixture{
		Path: "/archive/DSC0999.ARW", FileName: "DSC0999.ARW", FileExt: "arw",
		CapturedAt: &oldDay, CameraModel: "OLD-CAMERA",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/exports/DSC0999.jpg", FileName: "DSC0999.jpg", FileExt: "jpg",
		CapturedAt: &newDay, CameraModel: "NEW-CAMERA",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
	}
	if edges[0].Confidence != 0.60 {
		t.Errorf("confidence = %v, want 0.60 (base only)", edges[0].Confidence)
	}
	if edges[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("review_state = %q, want NEEDS_REVIEW", edges[0].ReviewState)
	}

	rows, err := database.Reader.ListAuditQueue(ctx, sqlcgen.ListAuditQueueParams{Limit: 10, Offset: 0})
	if err != nil {
		t.Fatalf("ListAuditQueue: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.ID == edges[0].ID {
			found = true
		}
	}
	if !found {
		t.Error("the NEEDS_REVIEW edge does not appear in the audit queue")
	}
}

// TestFilenameStemDistinctCameraNumbersDoNotCollapse backs H3: a batch of
// camera-default-named files sharing capture day, camera model, and
// directory -- the common case for one memory-card import -- must not
// collapse to a single shared filename_stem and produce an O(n^2)
// auto-accepted DERIVED_FROM mesh. Before the fix (unbounded -\d+ in
// versionSuffixRe), every DSC-NNNN.JPG in this batch shared the bare stem
// "dsc"; with the -\d{1,2} bound, each keeps its own 4-digit suffix and
// FilenameStemResolver finds no candidates at all among siblings that share
// nothing but a camera-generated frame number.
func TestFilenameStemDistinctCameraNumbersDoNotCollapse(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	var last sqlcgen.MediaNode
	for i := 1; i <= 20; i++ {
		name := fmt.Sprintf("DSC-%04d.JPG", i)
		last = seedNode(t, database, locationID, nodeFixture{
			Path: "/2026-07-15/" + name, FileName: name, FileExt: "jpg",
			CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		})
	}

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(last))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("got %d edges among 20 distinct DSC-NNNN siblings, want 0 -- each keeps its own numeric suffix, not a shared stem: %+v", len(edges), edges)
	}
}

// TestFilenameStemUnpaddedIndexBatchDoesNotCollapse backs issue #132: unlike
// TestFilenameStemDistinctCameraNumbersDoNotCollapse's 4-digit DSC-NNNN
// siblings (which keep distinct stems by construction), an unpadded 1-2
// digit hyphen-numbering scheme -- an unpadded camera counter, or a human
// numbering a batch "trip-1.jpg".."trip-45.jpg" -- DOES collapse to one
// shared stem ("trip"). Without a "trip.jpg" anchor present, the resolver's
// anchor rule must still emit zero candidates among the batch.
func TestFilenameStemUnpaddedIndexBatchDoesNotCollapse(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	var last sqlcgen.MediaNode
	for i := 1; i <= 45; i++ {
		name := fmt.Sprintf("trip-%d.jpg", i)
		last = seedNode(t, database, locationID, nodeFixture{
			Path: "/2026-07-15/" + name, FileName: name, FileExt: "jpg",
			CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		})
	}

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(last))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("got %d edges among 45 unpadded trip-N siblings with no trip.jpg anchor, want 0: %+v", len(edges), edges)
	}
}

// TestFilenameStemIndexBatchWithAnchorFormsStarNotMesh: the same
// unpadded-index batch as TestFilenameStemUnpaddedIndexBatchDoesNotCollapse,
// but WITH a "trip.jpg" anchor present. Resolving one child against 45
// index-suffixed siblings plus the anchor must still find exactly ONE
// candidate parent -- the anchor itself -- not one per sibling: the
// direction rule (an index-suffixed node is never a parent) is what keeps
// an anchored batch a star (n-1 edges, one per child resolved) rather than
// degenerating back into the O(n^2) mesh issue #132 exists to close.
func TestFilenameStemIndexBatchWithAnchorFormsStarNotMesh(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	anchor := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/trip.jpg", FileName: "trip.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})
	var last sqlcgen.MediaNode
	for i := 1; i <= 45; i++ {
		name := fmt.Sprintf("trip-%d.jpg", i)
		last = seedNode(t, database, locationID, nodeFixture{
			Path: "/2026-07-15/" + name, FileName: name, FileExt: "jpg",
			CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		})
	}

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(last))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges resolving one child against 45 index-suffixed siblings + 1 anchor, want 1 (a star, not a mesh): %+v", len(edges), edges)
	}
	if edges[0].SourceNodeID != anchor.ID {
		t.Errorf("edge source = %d, want the anchor node %d -- only the bare anchor may be a parent", edges[0].SourceNodeID, anchor.ID)
	}
	if edges[0].Confidence != indexMatchConfidenceCap {
		t.Errorf("confidence = %v, want %v (index match cap)", edges[0].Confidence, indexMatchConfidenceCap)
	}
}

// TestFilenameStemParenIndexBatchDoesNotCollapse is
// TestFilenameStemUnpaddedIndexBatchDoesNotCollapse's counterpart for the
// "(N)" OS duplicate-index marker, which -- unlike "-N" -- was never
// digit-bounded at all (issue #132's scope call: both are index markers).
func TestFilenameStemParenIndexBatchDoesNotCollapse(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	var last sqlcgen.MediaNode
	for i := 1; i <= 45; i++ {
		name := fmt.Sprintf("trip (%d).jpg", i)
		last = seedNode(t, database, locationID, nodeFixture{
			Path: "/2026-07-15/" + name, FileName: name, FileExt: "jpg",
			CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		})
	}

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(last))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("got %d edges among 45 trip (N) siblings with no trip.jpg anchor, want 0: %+v", len(edges), edges)
	}
}

// TestFilenameStemIndexAnchorNeedsReview: with a bare "photo.jpg" anchor
// present, a "photo-2.jpg" child DOES emit a candidate -- but capped at
// indexMatchConfidenceCap (0.89), strictly below AUTO_ACCEPTED, even with
// every boost. It still surfaces in the audit queue (mirrors
// TestFilenameStemWeakMatchNeedsReview's ListAuditQueue assertion).
func TestFilenameStemIndexAnchorNeedsReview(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo.jpg", FileName: "photo.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo-2.jpg", FileName: "photo-2.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
	}
	if edges[0].Confidence != indexMatchConfidenceCap {
		t.Errorf("confidence = %v, want %v (index match cap)", edges[0].Confidence, indexMatchConfidenceCap)
	}
	if edges[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("review_state = %q, want NEEDS_REVIEW", edges[0].ReviewState)
	}

	rows, err := database.Reader.ListAuditQueue(ctx, sqlcgen.ListAuditQueueParams{Limit: 10, Offset: 0})
	if err != nil {
		t.Fatalf("ListAuditQueue: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.ID == edges[0].ID {
			found = true
		}
	}
	if !found {
		t.Error("the index-anchored NEEDS_REVIEW edge does not appear in the audit queue")
	}
}

func TestFilenameStemNumberedDerivations(t *testing.T) {
	for _, names := range []struct{ source, derived, relationship string }{
		{"x.dng", "x_edit_1.jpg", "FINAL_EXPORT"},
		{"x 2.dng", "X 2.jpg", "FINAL_EXPORT"},
		{"x 2.dng", "x 2_edit.jpg", "FINAL_EXPORT"},
		{"x 2.dng", "x 2 copy.jpg", "FINAL_EXPORT"},
		{"x 2.mp4", "x 2_proxy.mp4", "PROXY_OF"},
		{"x 2.jpg", "x 2_edit_1.jpg", "DERIVED_FROM"},
	} {
		for _, sourceFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/sourceFirst=%t", names.derived, sourceFirst), func(t *testing.T) {
				database := openTestDB(t)
				locationID := seedLocation(t, database)
				capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
				seed := func(name string) sqlcgen.MediaNode {
					return seedNode(t, database, locationID, nodeFixture{
						Path: "/photos/" + name, FileName: name, FileExt: strings.TrimPrefix(filepath.Ext(name), "."),
						CapturedAt: &capturedAt, CameraModel: "camera",
					})
				}
				source, derived := seed(names.source), seed(names.derived)
				order := []sqlcgen.MediaNode{derived, source}
				if sourceFirst {
					order[0], order[1] = source, derived
				}
				engine := newEngine(database)
				for _, row := range order {
					edges, _, err := engine.ResolveAndCommit(t.Context(), asGraphNode(row))
					if err != nil {
						t.Fatalf("ResolveAndCommit(%s): %v", row.FileName, err)
					}
					if len(edges) != 1 || edges[0].SourceNodeID != source.ID || edges[0].TargetNodeID != derived.ID ||
						edges[0].RelationshipType != names.relationship || edges[0].Confidence != 0.90 || edges[0].ReviewState != "AUTO_ACCEPTED" {
						t.Fatalf("ResolveAndCommit(%s) = %+v, want one auto-accepted %s from %d to %d at 0.90", row.FileName, edges, names.relationship, source.ID, derived.ID)
					}
				}
			})
		}
	}
}

func TestFilenameStemFinderIndexRequiresBareAnchor(t *testing.T) {
	database := openTestDB(t)
	locationID := seedLocation(t, database)
	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	seed := func(name string) sqlcgen.MediaNode {
		return seedNode(t, database, locationID, nodeFixture{
			Path: "/photos/" + name, FileName: name, FileExt: "jpg",
			CapturedAt: &capturedAt, CameraModel: "camera",
		})
	}
	child := seed("x 2.jpg")
	seed("x 3.jpg")
	seed("x 3_edit.jpg")
	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(t.Context(), asGraphNode(child))
	if err != nil || len(edges) != 0 {
		t.Fatalf("ResolveAndCommit without anchor = %+v, %v, want no edges", edges, err)
	}
	anchor := seed("x.jpg")
	edges, _, err = engine.ResolveAndCommit(t.Context(), asGraphNode(anchor))
	if err != nil || len(edges) != 0 {
		t.Fatalf("ResolveAndCommit of anchor = %+v, %v, want no reverse edges", edges, err)
	}
	edges, _, err = engine.ResolveAndCommit(t.Context(), asGraphNode(child))
	if err != nil || len(edges) != 1 {
		t.Fatalf("ResolveAndCommit with anchor = %+v, %v, want one edge", edges, err)
	}
	edge := edges[0]
	if edge.SourceNodeID != anchor.ID || edge.TargetNodeID != child.ID ||
		edge.Confidence != indexMatchConfidenceCap || edge.ReviewState != "NEEDS_REVIEW" {
		t.Errorf("edge = %+v, want %d -> %d at %.2f and NEEDS_REVIEW", edge, anchor.ID, child.ID, indexMatchConfidenceCap)
	}
}

// TestFilenameStemIndexSuffixNeverParent: the direction rule -- an
// index-suffixed node is never treated as a candidate PARENT. Resolving
// the bare "photo.jpg" (not "photo-2.jpg") against a "photo-2.jpg" sibling
// must emit nothing.
func TestFilenameStemIndexSuffixNeverParent(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo.jpg", FileName: "photo.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})
	seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo-2.jpg", FileName: "photo-2.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("got %d edges resolving bare photo.jpg against photo-2.jpg, want 0 (index-suffixed node can't be a parent): %+v", len(edges), edges)
	}
}

// TestFilenameStemIndexAutoAcceptsWithCorroboration proves issue #132
// criterion 2 as worded: an index-derived filename_stem match alone never
// auto-accepts, but with a corroborating non-filename_stem signal (here,
// xmp_original_document_id at 0.95) for the SAME (parent, child, rel), the
// merged edge still reaches AUTO_ACCEPTED -- mergeCandidates' max-confidence
// merge needs no changes for this to work.
func TestFilenameStemIndexAutoAcceptsWithCorroboration(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo.jpg", FileName: "photo.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		OriginalDocumentID: "doc-1", DocumentID: "doc-1",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/photo-2.jpg", FileName: "photo-2.jpg", FileExt: "jpg",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
		OriginalDocumentID: "doc-1",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1 (filename_stem and xmp_original_document_id candidates merge to one edge): %+v", len(edges), edges)
	}
	if edges[0].Confidence != 0.95 {
		t.Errorf("confidence = %v, want 0.95 (xmp_original_document_id wins the merge)", edges[0].Confidence)
	}
	if edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED", edges[0].ReviewState)
	}
}

// TestFilenameStemRoleSuffixStillAutoAccepts proves the index gate does not
// leak into role-suffixed matches: role suffixes (_proxy here) are
// unaffected by issue #132, and a fully-boosted role-suffix match still
// reaches AUTO_ACCEPTED exactly as before.
func TestFilenameStemRoleSuffixStillAutoAccepts(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)
	seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/render.mov", FileName: "render.mov", FileExt: "mov",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/2026-07-15/render_proxy.mov", FileName: "render_proxy.mov", FileExt: "mov",
		CapturedAt: &capturedAt, CameraModel: "ILCE-7M4",
	})

	engine := newEngine(database)
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
	}
	if edges[0].Confidence != 0.90 {
		t.Errorf("confidence = %v, want 0.90 (clamped, role suffix unaffected by the index gate)", edges[0].Confidence)
	}
	if edges[0].RelationshipType != "PROXY_OF" {
		t.Errorf("relationship_type = %q, want PROXY_OF", edges[0].RelationshipType)
	}
	if edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED", edges[0].ReviewState)
	}
}

// TestFilenameStemProxyExtAlwaysChildRegardlessOfEvalOrder proves issue
// #228: DJI_0001.MP4 and DJI_0001.LRF share an identical bare stem
// (naming.Stem strips only the extension), so neither side carries an
// index suffix and #132's indexGated rule never fires for this pair --
// without the #228 fix, FilenameStemResolver would propose a candidate in
// whichever direction Engine happens to resolve first, since it runs once
// per node as "child" (Engine.ResolveAndCommit). Two subtests seed the
// exact same pair and only vary which node is passed as the resolver's
// "child" input, mirroring scan/resolve order being effectively random --
// both must land on the identical edge: the proxy (.lrf) as the target
// (child), the real video as the source (parent), relationship PROXY_OF.
func TestFilenameStemProxyExtAlwaysChildRegardlessOfEvalOrder(t *testing.T) {
	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)

	assertProxyEdge := func(t *testing.T, edges []sqlcgen.MediaEdge, video, proxy sqlcgen.MediaNode) {
		t.Helper()
		if len(edges) != 1 {
			t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
		}
		if edges[0].SourceNodeID != video.ID || edges[0].TargetNodeID != proxy.ID {
			t.Errorf("edge = %d->%d, want video(%d)->proxy(%d) (proxy must always be the child)",
				edges[0].SourceNodeID, edges[0].TargetNodeID, video.ID, proxy.ID)
		}
		if edges[0].RelationshipType != "PROXY_OF" {
			t.Errorf("relationship_type = %q, want PROXY_OF", edges[0].RelationshipType)
		}
	}

	t.Run("resolver evaluates the proxy as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.MP4", FileName: "DJI_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("3", 16),
		})
		proxy := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("4", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(proxy))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		assertProxyEdge(t, edges, video, proxy)
	})

	t.Run("resolver evaluates the real video as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.MP4", FileName: "DJI_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("5", 16),
		})
		proxy := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("6", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(video))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		assertProxyEdge(t, edges, video, proxy)
	})

	// A real scan resolves BOTH committed nodes against the same database,
	// one ResolveAndCommit call per node in the batch (pipeline.
	// drainAndCommit). Pre-#228, whichever node was resolved second would
	// propose the edge in the OPPOSITE direction from the first, and
	// Engine's cycle guard (WouldCreateCycle, fix #7) would silently
	// refuse it -- the "near-coin-flip" the issue describes, since which
	// direction wins depends on which node the engine happened to resolve
	// first. Post-fix, the second call's flip reproduces the SAME
	// (parent, child, rel) as the first, so UpsertMediaEdge treats it as
	// an idempotent upsert, not a rejected cycle: exactly one edge must
	// exist afterward, not zero.
	t.Run("resolving both nodes in sequence converges on one edge, not a rejected cycle", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.MP4", FileName: "DJI_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("7", 16),
		})
		proxy := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("8", 16),
		})

		engine := newEngine(database)

		// Resolve the proxy first (as a batch's first committed node
		// might be either file, in either order).
		firstEdges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(proxy))
		if err != nil {
			t.Fatalf("ResolveAndCommit(proxy): %v", err)
		}
		assertProxyEdge(t, firstEdges, video, proxy)

		// Then resolve the video -- pre-#228 this proposes the reverse
		// edge and gets silently refused as a cycle.
		secondEdges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(video))
		if err != nil {
			t.Fatalf("ResolveAndCommit(video): %v", err)
		}
		assertProxyEdge(t, secondEdges, video, proxy)

		edge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: video.ID, TargetNodeID: proxy.ID, RelationshipType: "PROXY_OF",
		})
		if err != nil {
			t.Fatalf("GetMediaEdgeBySourceTargetRel: %v", err)
		}
		if edge.ID != firstEdges[0].ID {
			t.Errorf("second resolve created a distinct edge (id %d) instead of upserting the first (id %d)", edge.ID, firstEdges[0].ID)
		}

		// And the reverse edge must NOT exist -- confirming the second
		// call converged on the same direction rather than being rejected
		// as a cycle after proposing the opposite one.
		if _, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: proxy.ID, TargetNodeID: video.ID, RelationshipType: "PROXY_OF",
		}); err == nil {
			t.Error("a reverse proxy->video edge exists; want only the forward video->proxy edge")
		}
	})
}

// TestFilenameStemRoleSuffixProxy proves issue #346: a role-suffixed proxy
// like DSC_0001_edit.LRF paired with DSC_0001.MP4 emits PROXY_OF with the
// real video as the parent and the proxy as the child, regardless of
// evaluation order.
func TestFilenameStemRoleSuffixProxy(t *testing.T) {
	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)

	assertProxyEdge := func(t *testing.T, edges []sqlcgen.MediaEdge, video, proxy sqlcgen.MediaNode) {
		t.Helper()
		if len(edges) != 1 {
			t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
		}
		if edges[0].SourceNodeID != video.ID || edges[0].TargetNodeID != proxy.ID {
			t.Errorf("edge = %d->%d, want video(%d)->proxy(%d) (proxy must always be the child)",
				edges[0].SourceNodeID, edges[0].TargetNodeID, video.ID, proxy.ID)
		}
		if edges[0].RelationshipType != "PROXY_OF" {
			t.Errorf("relationship_type = %q, want PROXY_OF", edges[0].RelationshipType)
		}
	}

	t.Run("resolver evaluates the role-suffixed proxy as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DSC_0001.MP4", FileName: "DSC_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("1", 16),
		})
		proxy := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DSC_0001_edit.LRF", FileName: "DSC_0001_edit.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("2", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(proxy))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		assertProxyEdge(t, edges, video, proxy)
	})

	t.Run("resolver evaluates the real video as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DSC_0001.MP4", FileName: "DSC_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("3", 16),
		})
		proxy := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DSC_0001_edit.LRF", FileName: "DSC_0001_edit.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("4", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(video))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		assertProxyEdge(t, edges, video, proxy)
	})
}

// TestFilenameStemProxyExtNeverOverridesIndexAnchorInvariant is a
// regression test for a bug in the original #228 fix: the proxy-ext
// direction swap ran unconditionally, even for a pair that had ALREADY
// satisfied #132's own anchor+direction rules pre-swap. For
// DJI_0001.LRF (bare anchor, proxy ext) paired with DJI_0001-2.MP4
// (index-suffixed, non-proxy real video), the swap would flip the
// already-valid (parent=LRF anchor, child=MP4-2 index-suffixed) pairing
// into (parent=MP4-2, child=LRF) -- seating the index-suffixed node as
// the PARENT, directly violating #132's direction rule ("only the child
// may carry the index suffix. A derived duplicate is never treated as a
// parent"). #228 must not silently win over #132: the fix is to skip
// emitting any candidate for this pair rather than picking a winner
// between the two invariants. Both evaluation orders are tested, exactly
// like TestFilenameStemProxyExtAlwaysChildRegardlessOfEvalOrder above.
func TestFilenameStemProxyExtNeverOverridesIndexAnchorInvariant(t *testing.T) {
	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)

	t.Run("resolver evaluates the bare proxy anchor as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		anchor := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("9", 16),
		})
		seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001-2.MP4", FileName: "DJI_0001-2.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("a", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(anchor))
		if err != nil {
			t.Fatalf("ResolveAndCommit(anchor): %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("got %d edges, want 0 (the index-suffixed sibling can never be a parent, proxy-ext or not): %+v", len(edges), edges)
		}
	})

	t.Run("resolver evaluates the index-suffixed real video as its child input", func(t *testing.T) {
		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001.LRF", FileName: "DJI_0001.LRF", FileExt: "lrf",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("b", 16),
		})
		indexedVideo := seedNode(t, database, locationID, nodeFixture{
			Path: "/dcim/DJI_0001-2.MP4", FileName: "DJI_0001-2.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("c", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(indexedVideo))
		if err != nil {
			t.Fatalf("ResolveAndCommit(indexedVideo): %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("got %d edges, want 0 -- without the fix, the proxy-ext swap seats the index-suffixed node (DJI_0001-2.MP4) as the parent, violating #132: %+v", len(edges), edges)
		}
	})
}

// TestFilenameStemDJISRTLinking tests issue #251 and #986: .srt flight-telemetry
// sidecars are content-sniffed using djisrt.IsTelemetry before proposing
// PROXY_OF edges (preventing ordinary movie subtitles from generating spurious
// graph links), while djisrt.ParseFirstPoint supplies optional GPS evidence.
func TestFilenameStemDJISRTLinking(t *testing.T) {
	capturedAt := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)

	assertTelemetryPair := func(t *testing.T, videoName, srtName string) {
		t.Helper()
		dir := t.TempDir()
		srtPath := filepath.Join(dir, srtName)
		srtContent := "1\n00:00:00,000 --> 00:00:01,000\n[iso: 100] [latitude: 30.123456] [longitude: -81.123456]\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}

		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir, videoName), FileName: videoName, FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("1", 16), CameraModel: "DJI",
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: srtName, FileExt: "srt",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("2", 16), CameraModel: "DJI",
		})

		engine := NewEngine(database, nil, XMPOriginalDocumentIDResolver{}, FilenameStemResolver{
			Guard: storage.NewGuard([]storage.Location{{ID: locationID, Name: "test", RootPath: dir, Tier: "TIER2_EXPORTS"}}),
		})

		// Resolving srt as child: video must be parent, srt must be child.
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit(srt): %v", err)
		}
		if len(edges) != 1 {
			t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
		}
		if edges[0].SourceNodeID != video.ID || edges[0].TargetNodeID != srtNode.ID {
			t.Errorf("edge = %d->%d, want video(%d)->srt(%d)", edges[0].SourceNodeID, edges[0].TargetNodeID, video.ID, srtNode.ID)
		}
		if edges[0].RelationshipType != "PROXY_OF" {
			t.Errorf("relationship_type = %q, want PROXY_OF", edges[0].RelationshipType)
		}
		if edges[0].Confidence != 0.90 || edges[0].ReviewState != "AUTO_ACCEPTED" {
			t.Errorf("telemetry match got confidence %v and state %q, want 0.90 and AUTO_ACCEPTED", edges[0].Confidence, edges[0].ReviewState)
		}

		var ev map[string]map[string]any
		if err := json.Unmarshal([]byte(edges[0].EvidenceJson), &ev); err != nil {
			t.Fatalf("unmarshal evidence_json: %v", err)
		}
		stemEv, ok := ev["filename_stem"]
		if !ok {
			t.Fatalf("evidence_json missing filename_stem key: %s", edges[0].EvidenceJson)
		}
		if stemEv["dji_telemetry"] != true {
			t.Errorf("dji_telemetry = %v, want true", stemEv["dji_telemetry"])
		}
		if stemEv["gps_latitude"] != 30.123456 || stemEv["gps_longitude"] != -81.123456 {
			t.Errorf("gps = (%v, %v), want (30.123456, -81.123456)", stemEv["gps_latitude"], stemEv["gps_longitude"])
		}

		// Resolving video in sequence converges on the same edge without cycle error.
		secondEdges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(video))
		if err != nil {
			t.Fatalf("ResolveAndCommit(video): %v", err)
		}
		if len(secondEdges) != 1 || secondEdges[0].ID != edges[0].ID {
			t.Errorf("second resolve failed to converge on same edge: %+v", secondEdges)
		}
	}
	t.Run("valid DJI telemetry srt links to video as PROXY_OF", func(t *testing.T) {
		assertTelemetryPair(t, "DJI_0001.MP4", "DJI_0001.SRT")
	})
	t.Run("srt without camera model or capture time still auto-accepts", func(t *testing.T) {
		dir := t.TempDir()
		srtPath := filepath.Join(dir, "DJI_0002.SRT")
		srtContent := "1\n00:00:00,000 --> 00:00:01,000\n[latitude: 22.2696] [longitude: 114.1540]\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}
		database := openTestDB(t)
		locationID := seedLocation(t, database)
		seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir, "DJI_0002.MP4"), FileName: "DJI_0002.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("7", 16), CameraModel: "DJI Neo 2",
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: "DJI_0002.SRT", FileExt: "srt",
			FastHash: strings.Repeat("8", 16),
		})
		edges, _, err := NewEngine(database, nil, XMPOriginalDocumentIDResolver{}, FilenameStemResolver{
			Guard: storage.NewGuard([]storage.Location{{ID: locationID, Name: "test", RootPath: dir, Tier: "TIER2_EXPORTS"}}),
		}).ResolveAndCommit(context.Background(), asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		if len(edges) != 1 || edges[0].ReviewState != "AUTO_ACCEPTED" {
			t.Fatalf("want one AUTO_ACCEPTED edge, got %+v", edges)
		}
	})
	t.Run("identical numbered basenames pair without an anchor", func(t *testing.T) {
		assertTelemetryPair(t, "x 2.MP4", "X 2.SRT")
	})

	t.Run("standard movie subtitle srt emits zero edges", func(t *testing.T) {
		dir := t.TempDir()
		srtPath := filepath.Join(dir, "movie.srt")
		srtContent := "1\n00:00:01,000 --> 00:00:04,000\nHello, world!\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}

		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir, "movie.mp4"), FileName: "movie.mp4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("3", 16),
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: "movie.srt", FileExt: "srt",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("4", 16),
		})

		engine := newEngine(database)

		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit(srt): %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("got %d edges, want 0 for non-telemetry subtitle: %+v", len(edges), edges)
		}

		edges2, _, err := engine.ResolveAndCommit(ctx, asGraphNode(video))
		if err != nil {
			t.Fatalf("ResolveAndCommit(video): %v", err)
		}
		if len(edges2) != 0 {
			t.Fatalf("got %d edges, want 0 for non-telemetry subtitle: %+v", len(edges2), edges2)
		}
	})

	t.Run("valid DJI telemetry srt in different directory emits zero edges", func(t *testing.T) {
		dir1 := t.TempDir()
		dir2 := t.TempDir()
		srtPath := filepath.Join(dir1, "DJI_0001.SRT")
		srtContent := "1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.123456] [longitude: -81.123456]\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}

		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir2, "DJI_0001.MP4"), FileName: "DJI_0001.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("5", 16),
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: "DJI_0001.SRT", FileExt: "srt",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("6", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("got %d edges, want 0 for different directory: %+v", len(edges), edges)
		}
	})

	t.Run("valid DJI telemetry srt next to non-video emits zero edges", func(t *testing.T) {
		dir := t.TempDir()
		srtPath := filepath.Join(dir, "DJI_0001.SRT")
		srtContent := "1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.123456] [longitude: -81.123456]\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}

		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir, "DJI_0001.JPG"), FileName: "DJI_0001.JPG", FileExt: "jpg",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("7", 16),
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: "DJI_0001.SRT", FileExt: "srt",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("8", 16),
		})

		engine := newEngine(database)
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		if len(edges) != 0 {
			t.Fatalf("got %d edges, want 0 when paired with non-video: %+v", len(edges), edges)
		}
	})

	t.Run("no-fix DJI telemetry srt links to video as PROXY_OF without gps keys", func(t *testing.T) {
		dir := t.TempDir()
		srtPath := filepath.Join(dir, "DJI_20260813094432_0001_D.SRT")
		srtContent := "1\n00:00:00,000 --> 00:00:00,033\n" +
			"<font size=\"28\">FrameCnt: 1, DiffTime: 33ms\n" +
			"2026-08-13 09:44:32.651\n" +
			"[iso: 9530] [shutter: 1/50.0] [fnum: 2.2] [latitude: 0.000000] [longitude: 0.000000] [rel_alt: 0.000 abs_alt: 278.593]</font>\n"
		if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
			t.Fatalf("write srt: %v", err)
		}

		database := openTestDB(t)
		ctx := context.Background()
		locationID := seedLocation(t, database)

		video := seedNode(t, database, locationID, nodeFixture{
			Path: filepath.Join(dir, "DJI_20260813094432_0001_D.MP4"), FileName: "DJI_20260813094432_0001_D.MP4", FileExt: "mp4",
			CapturedAt: &capturedAt, FastHash: strings.Repeat("9", 16), CameraModel: "DJI Neo 2",
		})
		srtNode := seedNode(t, database, locationID, nodeFixture{
			Path: srtPath, FileName: "DJI_20260813094432_0001_D.SRT", FileExt: "srt",
			FastHash: strings.Repeat("a", 16),
		})

		engine := NewEngine(database, nil, XMPOriginalDocumentIDResolver{}, FilenameStemResolver{
			Guard: storage.NewGuard([]storage.Location{{ID: locationID, Name: "test", RootPath: dir, Tier: "TIER2_EXPORTS"}}),
		})
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(srtNode))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		if len(edges) != 1 {
			t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
		}
		if edges[0].SourceNodeID != video.ID || edges[0].TargetNodeID != srtNode.ID {
			t.Errorf("edge = %d->%d, want video(%d)->srt(%d)", edges[0].SourceNodeID, edges[0].TargetNodeID, video.ID, srtNode.ID)
		}
		if edges[0].RelationshipType != "PROXY_OF" || edges[0].ReviewState != "AUTO_ACCEPTED" || edges[0].Confidence != 0.90 {
			t.Errorf("got rel=%q state=%q conf=%v, want PROXY_OF AUTO_ACCEPTED 0.90", edges[0].RelationshipType, edges[0].ReviewState, edges[0].Confidence)
		}

		var ev map[string]map[string]any
		if err := json.Unmarshal([]byte(edges[0].EvidenceJson), &ev); err != nil {
			t.Fatalf("unmarshal evidence_json: %v", err)
		}
		stemEv, ok := ev["filename_stem"]
		if !ok {
			t.Fatalf("evidence_json missing filename_stem key: %s", edges[0].EvidenceJson)
		}
		if stemEv["dji_telemetry"] != true {
			t.Errorf("dji_telemetry = %v, want true", stemEv["dji_telemetry"])
		}
		if _, hasLat := stemEv["gps_latitude"]; hasLat {
			t.Errorf("unexpected gps_latitude in no-fix evidence: %v", stemEv)
		}
		if _, hasLon := stemEv["gps_longitude"]; hasLon {
			t.Errorf("unexpected gps_longitude in no-fix evidence: %v", stemEv)
		}
	})
}

func seedPixelPair(t *testing.T, database *db.DB) (dng, jpg sqlcgen.MediaNode) {
	t.Helper()
	locationID := seedLocation(t, database)
	capturedAt := time.Date(2026, time.August, 24, 17, 6, 17, 0, time.UTC)
	dng = seedNode(t, database, locationID, nodeFixture{
		Path: "/pixel/PXL_20260824_170617340.RAW-02.ORIGINAL.dng", FileName: "PXL_20260824_170617340.RAW-02.ORIGINAL.dng",
		FileExt: ".dng", CapturedAt: &capturedAt, CameraModel: "Pixel 9",
	})
	jpg = seedNode(t, database, locationID, nodeFixture{
		Path: "/pixel/PXL_20260824_170617340.RAW-01.COVER.jpg", FileName: "PXL_20260824_170617340.RAW-01.COVER.jpg",
		FileExt: ".jpg", CapturedAt: &capturedAt, CameraModel: "Pixel 9",
	})
	return dng, jpg
}

// TestFilenameStemPairsPixelRawWithJPEG: a Pixel's .RAW-01 JPEG and
// .RAW-02.ORIGINAL.dng share a stem; the DNG is the parent as CAMERA_PAIR
// (not FINAL_EXPORT), whichever node is resolved.
func TestFilenameStemPairsPixelRawWithJPEG(t *testing.T) {
	for _, resolveDNG := range []bool{false, true} {
		database := openTestDB(t)
		ctx := context.Background()
		dng, jpg := seedPixelPair(t, database)
		start := jpg
		if resolveDNG {
			start = dng
		}
		edges, _, err := newEngine(database).ResolveAndCommit(ctx, asGraphNode(start))
		if err != nil {
			t.Fatalf("ResolveAndCommit: %v", err)
		}
		if len(edges) != 1 {
			t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
		}
		e := edges[0]
		if e.SourceNodeID != dng.ID || e.TargetNodeID != jpg.ID || e.RelationshipType != "CAMERA_PAIR" || e.ReviewState != "AUTO_ACCEPTED" {
			t.Errorf("edge = %+v, want AUTO_ACCEPTED CAMERA_PAIR from DNG %d to JPEG %d", e, dng.ID, jpg.ID)
		}
	}
}

// TestFilenameStemPixelPairKeepsPhoneEdge: an android_camera_pair edge the
// phone already sent is not duplicated by the filename resolver.
func TestFilenameStemPixelPairKeepsPhoneEdge(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	dng, jpg := seedPixelPair(t, database)
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: dng.ID, TargetNodeID: jpg.ID, RelationshipType: "CAMERA_PAIR",
			Confidence: 1.0, Tier: 1, Resolver: "android_camera_pair", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed phone edge: %v", err)
	}
	if _, _, err := newEngine(database).ResolveAndCommit(ctx, asGraphNode(jpg)); err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	rows, err := database.Reader.ListEdgesBySource(ctx, dng.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}
	if len(rows) != 1 || rows[0].Resolver != "android_camera_pair" {
		t.Errorf("edges = %+v, want only the android_camera_pair edge", rows)
	}
}

// TestFilenameStemEditorSuffixPanorama: an editor-suffixed file is the child
// of the bare file whichever of the two is resolved, with the usual scoring
// (0.60, +0.15 same day, +0.10 same camera model, +0.10 same directory, 0.90 cap).
func TestFilenameStemEditorSuffixPanorama(t *testing.T) {
	day := time.Date(2026, time.August, 24, 17, 5, 3, 0, time.UTC)
	otherDay := day.AddDate(0, 0, 3)
	for _, tc := range []struct {
		name       string
		parentDir  string
		childDay   *time.Time
		childModel string
		want       float64
	}{
		{"all corroborated", "/shoot", &day, "M3", 0.90},
		{"name only", "/other", &otherDay, "", 0.60},
	} {
		for _, parentFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/parentFirst=%t", tc.name, parentFirst), func(t *testing.T) {
				database := openTestDB(t)
				locationID := seedLocation(t, database)
				parent := seedNode(t, database, locationID, nodeFixture{
					Path: tc.parentDir + "/X_0008_D.JPG", FileName: "X_0008_D.JPG", FileExt: "JPG",
					CapturedAt: &day, CameraModel: "M3",
				})
				child := seedNode(t, database, locationID, nodeFixture{
					Path: "/shoot/X_0008_D_PANORAMA.tiff", FileName: "X_0008_D_PANORAMA.tiff", FileExt: "tiff",
					CapturedAt: tc.childDay, CameraModel: tc.childModel,
				})
				order := []sqlcgen.MediaNode{child, parent}
				if parentFirst {
					order = []sqlcgen.MediaNode{parent, child}
				}
				engine := newEngine(database)
				for _, row := range order {
					cands, err := FilenameStemResolver{}.Resolve(t.Context(), asGraphNode(row), engine.lookup)
					if err != nil {
						t.Fatal(err)
					}
					if len(cands) != 1 {
						t.Fatalf("Resolve(%s) = %d candidates, want 1: %+v", row.FileName, len(cands), cands)
					}
					c := cands[0]
					if c.Resolver != "filename_stem" || c.ParentID != parent.ID || c.ChildID != child.ID ||
						c.Rel != "DERIVED_FROM" || math.Abs(c.Confidence-tc.want) > 1e-9 {
						t.Errorf("Resolve(%s) = %+v, want filename_stem DERIVED_FROM %d -> %d at %.2f", row.FileName, c, parent.ID, child.ID, tc.want)
					}
				}
			})
		}
	}
}

// TestFilenameStemEditorSuffixDirection: every new marker makes its file the
// child, and a RAW parent with an export child is FINAL_EXPORT as for _edit.
func TestFilenameStemEditorSuffixDirection(t *testing.T) {
	for _, tc := range []struct{ source, derived, rel string }{
		{"IMG_1.jpg", "IMG_1_pano.jpg", "DERIVED_FROM"},
		{"IMG_1.jpg", "IMG_1-Pano.jpg", "DERIVED_FROM"},
		{"IMG_1.jpg", "IMG_1_upscale.tiff", "DERIVED_FROM"},
		{"IMG_1.jpg", "IMG_1_Upscaled.png", "DERIVED_FROM"},
		{"IMG_1.dng", "IMG_1-HDR.dng", "DERIVED_FROM"},
		{"IMG_1.dng", "IMG_1_hdr.jpg", "FINAL_EXPORT"},
		{"IMG_1.dng", "IMG_1-HDR-Pano.jpg", "FINAL_EXPORT"},
		{"IMG_1.dng", "IMG_1-Enhanced-NR.dng", "DERIVED_FROM"},
		{"IMG_1.dng", "IMG_1-Enhanced-SR.dng", "DERIVED_FROM"},
		{"IMG_1.dng", "IMG_1-Edit.jpg", "FINAL_EXPORT"},
		{"IMG_2.jpg", "IMG_2-HDR.dng", "DERIVED_FROM"},
		{"IMG_3.jpg", "IMG_3-Enhanced-NR.dng", "DERIVED_FROM"},
		// Both sides role-marked: raw stays the parent in either resolve order.
		{"IMG_1-HDR.dng", "IMG_1-Edit.jpg", "FINAL_EXPORT"},
		{"IMG_1-HDR.dng", "IMG_1_edit.jpg", "FINAL_EXPORT"},
	} {
		t.Run(tc.source+"_"+tc.derived, func(t *testing.T) {
			database := openTestDB(t)
			locationID := seedLocation(t, database)
			day := time.Date(2026, time.August, 24, 10, 0, 0, 0, time.UTC)
			seed := func(name string) sqlcgen.MediaNode {
				return seedNode(t, database, locationID, nodeFixture{
					Path: "/p/" + name, FileName: name, FileExt: strings.TrimPrefix(filepath.Ext(name), "."),
					CapturedAt: &day, CameraModel: "cam",
				})
			}
			source, derived := seed(tc.source), seed(tc.derived)
			engine := newEngine(database)
			for _, row := range []sqlcgen.MediaNode{derived, source} {
				cands, err := FilenameStemResolver{}.Resolve(t.Context(), asGraphNode(row), engine.lookup)
				if err != nil {
					t.Fatal(err)
				}
				if len(cands) != 1 || cands[0].ParentID != source.ID || cands[0].ChildID != derived.ID || cands[0].Rel != tc.rel {
					t.Errorf("Resolve(%s) = %+v, want %s %d -> %d", row.FileName, cands, tc.rel, source.ID, derived.ID)
				}
			}
		})
	}
}
