package graph

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

func TestGraphRoleExtensionsAreDisjoint(t *testing.T) {
	for ext := range exportExts {
		if normalized := strings.ToLower(strings.TrimPrefix(ext, ".")); ext != normalized {
			t.Errorf("export extension key %q must be normalized to %q", ext, normalized)
		}
		if mediatype.IsRaw(ext) {
			t.Errorf("%q is both a still RAW and an export", ext)
		}
	}
	for ext := range proxyExts {
		if normalized := strings.ToLower(strings.TrimPrefix(ext, ".")); ext != normalized {
			t.Errorf("proxy extension key %q must be normalized to %q", ext, normalized)
		}
		if mediatype.IsRaw(ext) {
			t.Errorf("%q is both a still RAW and a proxy", ext)
		}
		if exportExts[ext] {
			t.Errorf("%q is both an export and a proxy", ext)
		}
	}
}

func TestDJITelemetryVideoExtensions(t *testing.T) {
	for _, ext := range []string{"mp4", ".MP4", "mov", ".MOV"} {
		if !isDJITelemetryVideo(ext) {
			t.Errorf("%q should be eligible for DJI telemetry pairing", ext)
		}
	}
	for _, ext := range []string{"lrf", "mkv", ".MXF", "jpg"} {
		if isDJITelemetryVideo(ext) {
			t.Errorf("%q should be ineligible for DJI telemetry pairing", ext)
		}
	}
}

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "graph.db")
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

func seedLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     t.Name(),
			RootPath: t.TempDir(),
			Tier:     "TIER2_EXPORTS",
			ReadOnly: 0,
			Prunable: 0,
		})
		id = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return id
}

// nodeFixture is the subset of pipeline.Result's fields these tests need.
// internal/pipeline imports internal/graph (to run edge resolution after
// committing a node), so graph's tests can't import pipeline back --
// that's a real import cycle, not just a style preference. seedNode
// therefore inserts directly via sqlcgen rather than through
// pipeline.Commit.
type nodeFixture struct {
	Path               string
	FileName           string
	FileExt            string
	FastHash           string
	OriginalDocumentID string
	DocumentID         string
	CapturedAt         *time.Time
	CameraModel        string
	CameraSerial       string
	LensModel          string
	PHash              *int64
	Software           string // EXIF:Software node_metadata row
	CreatorTool        string // XMP:CreatorTool node_metadata row
}

func seedNode(t *testing.T, database *db.DB, locationID int64, f nodeFixture) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()

	if f.FastHash == "" {
		f.FastHash = strings.Repeat("a", 16) // unique-enough per call site's distinct path; not asserted on
	}
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("mint node_uuid: %v", err)
	}

	params := sqlcgen.InsertMediaNodeParams{
		NodeUuid:           id.String(),
		StorageLocationID:  locationID,
		FilePath:           f.Path,
		FileName:           f.FileName,
		FileExt:            f.FileExt,
		FastHash:           &f.FastHash,
		IndexingStatus:     "INDEXED_SHALLOW",
		GraphStatus:        "UNLINKED",
		LifecycleState:     "ACTIVE",
		OriginalDocumentID: nullString(f.OriginalDocumentID),
		DocumentID:         nullString(f.DocumentID),
		CameraModel:        nullString(f.CameraModel),
		FilenameStem:       nullString(naming.Stem(f.FileName)),
		CameraSerial:       nullString(f.CameraSerial),
		LensModel:          nullString(f.LensModel),
	}
	if f.CapturedAt != nil {
		params.CapturedAtUnix = sql.NullInt64{Int64: f.CapturedAt.Unix(), Valid: true}
	}
	if f.PHash != nil {
		params.Phash = sql.NullInt64{Int64: *f.PHash, Valid: true}
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.InsertMediaNode(ctx, params)
		if err != nil {
			return err
		}
		if f.Software != "" {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: row.ID, Source: "exiftool", Key: "EXIF:Software", Value: f.Software,
			}); err != nil {
				return err
			}
		}
		if f.CreatorTool != "" {
			return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: row.ID, Source: "exiftool", Key: "XMP:CreatorTool", Value: f.CreatorTool,
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed node %s: %v", f.Path, err)
	}
	node, err := database.Reader.GetLiveNodeByPath(ctx, f.Path)
	if err != nil {
		t.Fatalf("get seeded node %s: %v", f.Path, err)
	}
	return node
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func asGraphNode(row sqlcgen.MediaNode) Node {
	return toNodes([]sqlcgen.MediaNode{row})[0]
}

func newEngine(database *db.DB) *Engine {
	return NewEngine(database, nil, XMPOriginalDocumentIDResolver{}, FilenameStemResolver{})
}

func TestAudioCompanionEngine(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name          string
		reverseState  string
		resolveAudio  bool
		wantForward   bool
		alternatePath bool
	}{
		{"AAC arrives first", "", false, true, false},
		{"stale edge, resolve video", "NEEDS_REVIEW", false, true, false},
		{"stale edge, resolve audio", "NEEDS_REVIEW", true, true, false},
		{"confirmed reverse", "CONFIRMED", false, false, false},
		{"rejected reverse", "REJECTED", true, false, false},
		{"alternate path from AAC to video", "NEEDS_REVIEW", false, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			database := openTestDB(t)
			locationID := seedLocation(t, database)
			engine := newEngine(database)
			audio := seedNode(t, database, locationID, nodeFixture{
				Path: "/dcim/DJI_0001.AAC", FileName: "DJI_0001.AAC", FileExt: "AAC",
			})
			if edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(audio)); err != nil || len(edges) != 0 {
				t.Fatalf("resolve standalone AAC: edges=%+v, err=%v", edges, err)
			}
			video := seedNode(t, database, locationID, nodeFixture{
				Path: "/dcim/DJI_0001.MP4", FileName: "DJI_0001.MP4", FileExt: "mp4",
			})

			var bridgeID int64
			if tt.alternatePath {
				bridge := seedNode(t, database, locationID, nodeFixture{
					Path: "/dcim/bridge.mov", FileName: "bridge.mov", FileExt: "mov",
				})
				bridgeID = bridge.ID
			}
			var reverse sqlcgen.MediaEdge
			if tt.reverseState != "" {
				err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
					edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
						SourceNodeID: audio.ID, TargetNodeID: video.ID, RelationshipType: "DERIVED_FROM",
						Confidence: 0.85, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
					})
					if err != nil {
						return err
					}
					switch tt.reverseState {
					case "CONFIRMED":
						_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID})
					case "REJECTED":
						_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
					}
					if err != nil {
						return err
					}
					if tt.alternatePath {
						for _, pair := range [][2]int64{{audio.ID, bridgeID}, {bridgeID, video.ID}} {
							if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
								SourceNodeID: pair[0], TargetNodeID: pair[1], RelationshipType: "DERIVED_FROM",
								Confidence: 0.90, Tier: 2, Resolver: "other", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
							}); err != nil {
								return err
							}
						}
					}
					return RecomputeStatusFromPersistedEdges(ctx, q, video.ID)
				})
				if err != nil {
					t.Fatal(err)
				}
				reverse, err = database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
					SourceNodeID: audio.ID, TargetNodeID: video.ID, RelationshipType: "DERIVED_FROM",
				})
				if err != nil {
					t.Fatal(err)
				}
			}

			input := video
			if tt.resolveAudio {
				input = audio
			}
			if _, _, err := engine.ResolveAndCommit(ctx, asGraphNode(input)); err != nil {
				t.Fatal(err)
			}
			forward, err := database.Reader.ListEdgesByTarget(ctx, audio.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantForward {
				if len(forward) != 1 || forward[0].SourceNodeID != video.ID ||
					forward[0].RelationshipType != "DERIVED_FROM" || forward[0].ReviewState != "AUTO_ACCEPTED" {
					t.Fatalf("AAC edges = %+v, want one AUTO_ACCEPTED DERIVED_FROM video edge", forward)
				}
				got, err := database.Reader.GetMediaNodeByID(ctx, video.ID)
				if err != nil || got.GraphStatus != "UNLINKED" {
					t.Fatalf("video graph status = %s, err=%v, want UNLINKED", got.GraphStatus, err)
				}
			} else if len(forward) != 0 {
				t.Fatalf("AAC edges = %+v, want none while the reverse path blocks the replacement", forward)
			}
			if reverse.ID != 0 {
				got, err := database.Reader.GetMediaEdge(ctx, reverse.ID)
				if err != nil {
					t.Fatal(err)
				}
				if tt.wantForward {
					reverse.IsActive = 0
					reverse.UpdatedAt = got.UpdatedAt
				}
				if got != reverse {
					t.Errorf("reverse edge = %+v, want %+v", got, reverse)
				}
			}
		})
	}
}

// TestXMPOriginalDocumentIDMatch: matching XMP:OriginalDocumentID / document_id
// is a 0.95-confidence DERIVED_FROM edge, auto-accepted.
func TestXMPOriginalDocumentIDMatch(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	parent := seedNode(t, database, locationID, nodeFixture{
		Path: "/raw/MASTER.ARW", FileName: "MASTER.ARW", FileExt: "arw",
		DocumentID: "doc-xyz",
	})
	childRow := seedNode(t, database, locationID, nodeFixture{
		Path: "/exports/COMPLETELY_DIFFERENT_NAME.jpg", FileName: "COMPLETELY_DIFFERENT_NAME.jpg", FileExt: "jpg",
		OriginalDocumentID: "doc-xyz",
	})

	engine := newEngine(database)
	edges, created, err := engine.ResolveAndCommit(ctx, asGraphNode(childRow))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("got %d edges, want 1: %+v", len(edges), edges)
	}
	if created != 1 {
		t.Errorf("created = %d, want 1 (a brand new edge)", created)
	}
	edge := edges[0]
	if edge.SourceNodeID != parent.ID || edge.TargetNodeID != childRow.ID {
		t.Errorf("edge = %d->%d, want %d->%d", edge.SourceNodeID, edge.TargetNodeID, parent.ID, childRow.ID)
	}
	// parent ext is "arw" (raw), child is "jpg" -- inferRelationship says FINAL_EXPORT.
	if edge.RelationshipType != "FINAL_EXPORT" {
		t.Errorf("relationship_type = %q, want FINAL_EXPORT", edge.RelationshipType)
	}
	if edge.Confidence != 0.95 {
		t.Errorf("confidence = %v, want 0.95", edge.Confidence)
	}
	if edge.ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED", edge.ReviewState)
	}

	childAfter, err := database.Reader.GetMediaNodeByID(ctx, childRow.ID)
	if err != nil {
		t.Fatalf("get child after resolve: %v", err)
	}
	if childAfter.GraphStatus != "LINKED" {
		t.Errorf("child graph_status = %q, want LINKED", childAfter.GraphStatus)
	}
}

// TestIndexMatchCapBelowTier2Threshold is a one-line guard that
// indexMatchConfidenceCap and AutoAcceptThresholdForTier(2) can never drift
// out of the relationship FilenameStemResolver's doc comment depends on.
func TestIndexMatchCapBelowTier2Threshold(t *testing.T) {
	if indexMatchConfidenceCap >= AutoAcceptThresholdForTier(2) {
		t.Errorf("indexMatchConfidenceCap (%v) must be strictly below AutoAcceptThresholdForTier(2) (%v)",
			indexMatchConfidenceCap, AutoAcceptThresholdForTier(2))
	}
}

// TestCycleRejected: A->B exists; proposing B->A must be refused, and must
// not write a row (fix #7).
func TestCycleRejected(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	a := seedNode(t, database, locationID, nodeFixture{Path: "/a.jpg", FileName: "a.jpg", FileExt: "jpg", FastHash: strings.Repeat("1", 16)})
	b := seedNode(t, database, locationID, nodeFixture{Path: "/b.jpg", FileName: "b.jpg", FileExt: "jpg", FastHash: strings.Repeat("2", 16)})

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: a.ID, TargetNodeID: b.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "test-fixture", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed A->B edge: %v", err)
	}

	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	engine := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: b.ID, ChildID: a.ID, Rel: "DERIVED_FROM", Confidence: 0.99, Tier: 1,
		Resolver: "cycle-fixture", Evidence: map[string]any{},
	}})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(a))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("cycle-closing candidate was committed: %+v", edges)
	}
	if !strings.Contains(logBuf.String(), "would close a cycle") {
		t.Errorf("expected cycle warning in log, got %q", logBuf.String())
	}

	rows, err := database.Reader.ListEdgesBySource(ctx, b.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("found %d edges from B, want 0 (B->A must never have been written)", len(rows))
	}
}

// fixedCandidateResolver is a test-only Resolver that always proposes the
// same candidate, regardless of the child passed in -- used to force a
// specific (parent, child) pair through Engine without needing a real
// filename/XMP match.
type fixedCandidateResolver struct{ c Candidate }

func (fixedCandidateResolver) Name() string { return "fixed" }
func (fixedCandidateResolver) Tier() int    { return 1 }
func (r fixedCandidateResolver) Resolve(_ context.Context, _ Node, _ Lookup) ([]Candidate, error) {
	return []Candidate{r.c}, nil
}

// TestSelfEdgeRejectedByEngineCheck: the DB's own CHECK (source_node_id <>
// target_node_id) fires independent of any application logic -- belt to
// the resolvers' own "skip if parent.ID == child.ID" braces.
func TestSelfEdgeRejectedByEngineCheck(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)
	node := seedNode(t, database, locationID, nodeFixture{Path: "/self.jpg", FileName: "self.jpg", FileExt: "jpg"})

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: node.ID, TargetNodeID: node.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.5, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err == nil {
		t.Fatal("self-edge insert succeeded, want a CHECK constraint failure")
	}
	if !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Errorf("error = %v, want a CHECK constraint failure", err)
	}
}

// TestParentMissingPropagatesForEveryRelationshipType is the regression
// guard for docs/schema.md fix #4: v_media_edges_resolved.parent_missing
// must be true when the parent is MISSING, for EVERY relationship_type --
// the spec's deleted trigger only ever did this for DERIVED_FROM.
func TestParentMissingPropagatesForEveryRelationshipType(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	parent := seedNode(t, database, locationID, nodeFixture{Path: "/p.arw", FileName: "p.arw", FileExt: "arw"})
	child := seedNode(t, database, locationID, nodeFixture{Path: "/p_proxy.mov", FileName: "p_proxy.mov", FileExt: "mov"})

	var edgeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.9, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		edgeID = edge.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed PROXY_OF edge: %v", err)
	}

	before, err := database.Reader.ResolvedEdgeParentMissing(ctx, edgeID)
	if err != nil {
		t.Fatalf("ResolvedEdgeParentMissing (before): %v", err)
	}
	if before {
		t.Fatal("parent_missing = true before the parent was ever marked MISSING")
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeMissing(ctx, parent.ID)
	}); err != nil {
		t.Fatalf("mark parent missing: %v", err)
	}

	after, err := database.Reader.ResolvedEdgeParentMissing(ctx, edgeID)
	if err != nil {
		t.Fatalf("ResolvedEdgeParentMissing (after): %v", err)
	}
	if !after {
		t.Error("parent_missing = false after the parent was marked MISSING, for a PROXY_OF edge -- fix #4 regressed")
	}
}

func TestMergeCandidatesKeepsMaxConfidenceAndUnionsEvidence(t *testing.T) {
	candidates := []Candidate{
		{ParentID: 1, ChildID: 2, Rel: "DERIVED_FROM", Confidence: 0.60, Resolver: "filename_stem", Evidence: map[string]any{"a": 1}},
		{ParentID: 1, ChildID: 2, Rel: "DERIVED_FROM", Confidence: 0.95, Resolver: "xmp_original_document_id", Evidence: map[string]any{"b": 2}},
	}
	merged := mergeCandidates(candidates)
	if len(merged) != 1 {
		t.Fatalf("got %d merged candidates, want 1", len(merged))
	}
	if merged[0].Confidence != 0.95 {
		t.Errorf("confidence = %v, want 0.95 (max)", merged[0].Confidence)
	}
	if merged[0].Resolver != "xmp_original_document_id" {
		t.Errorf("resolver = %q, want the winning resolver's name", merged[0].Resolver)
	}
	if _, ok := merged[0].Evidence["filename_stem"]; !ok {
		t.Error("evidence from the losing resolver was dropped, want it unioned in")
	}
	if _, ok := merged[0].Evidence["xmp_original_document_id"]; !ok {
		t.Error("evidence from the winning resolver is missing")
	}
}

func TestBelowFloorCandidatesNeverPersisted(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	a := seedNode(t, database, locationID, nodeFixture{Path: "/weak-a.jpg", FileName: "weak-a.jpg", FileExt: "jpg"})
	b := seedNode(t, database, locationID, nodeFixture{Path: "/weak-b.jpg", FileName: "weak-b.jpg", FileExt: "jpg"})

	engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: a.ID, ChildID: b.ID, Rel: "DERIVED_FROM", Confidence: 0.49, Tier: 3,
		Resolver: "weak-fixture", Evidence: map[string]any{},
	}})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(b))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("a confidence-0.49 candidate was committed: %+v", edges)
	}

	rows, err := database.Reader.ListEdgesBySource(ctx, a.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("found %d edges, want 0 (below-floor candidate must never be written)", len(rows))
	}
}

func TestPerTierAutoAcceptThreshold(t *testing.T) {
	tests := []struct {
		name            string
		tier            int
		confidence      float64
		wantReviewState string
	}{
		{
			name:            "Tier 3 candidate at 0.84 lands NEEDS_REVIEW",
			tier:            3,
			confidence:      0.84,
			wantReviewState: "NEEDS_REVIEW",
		},
		{
			name:            "Tier 3 candidate at exact boundary 0.85 lands AUTO_ACCEPTED",
			tier:            3,
			confidence:      0.85,
			wantReviewState: "AUTO_ACCEPTED",
		},
		{
			name:            "Tier 3 candidate at 0.86 lands AUTO_ACCEPTED",
			tier:            3,
			confidence:      0.86,
			wantReviewState: "AUTO_ACCEPTED",
		},
		{
			name:            "Tier 2 candidate at 0.86 lands NEEDS_REVIEW",
			tier:            2,
			confidence:      0.86,
			wantReviewState: "NEEDS_REVIEW",
		},
		{
			name:            "Tier 2 candidate at 0.90 lands AUTO_ACCEPTED",
			tier:            2,
			confidence:      0.90,
			wantReviewState: "AUTO_ACCEPTED",
		},
		{
			name:            "Tier 1 candidate at 0.90 lands AUTO_ACCEPTED",
			tier:            1,
			confidence:      0.90,
			wantReviewState: "AUTO_ACCEPTED",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := openTestDB(t)
			ctx := context.Background()
			locationID := seedLocation(t, database)

			p := seedNode(t, database, locationID, nodeFixture{Path: "/p-" + tt.name + ".jpg", FileName: "p.jpg", FileExt: "jpg"})
			c := seedNode(t, database, locationID, nodeFixture{Path: "/c-" + tt.name + ".jpg", FileName: "c.jpg", FileExt: "jpg"})

			engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
				ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: tt.confidence, Tier: tt.tier,
				Resolver: "test-resolver", Evidence: map[string]any{},
			}})

			edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
			if err != nil {
				t.Fatalf("ResolveAndCommit: %v", err)
			}
			if len(edges) != 1 {
				t.Fatalf("edges count = %d, want 1", len(edges))
			}
			if edges[0].ReviewState != tt.wantReviewState {
				t.Errorf("ReviewState = %q, want %q", edges[0].ReviewState, tt.wantReviewState)
			}
		})
	}
}

// TestResolveAndCommitCreatedCountOnlyCountsNewEdges backs scan_jobs.edges_created:
// resolving the same (parent, child) pair twice must only count the first
// call as a creation -- the second call's UpsertMediaEdge touches an
// existing row (refreshing confidence/evidence, per media_edges_resolve.sql's
// own doc comment), which is not a new edge even though it's still returned
// in committed.
func TestResolveAndCommitCreatedCountOnlyCountsNewEdges(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p := seedNode(t, database, locationID, nodeFixture{Path: "/p.jpg", FileName: "p.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c.jpg", FileName: "c.jpg", FileExt: "jpg"})

	engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
		Resolver: "fixed", Evidence: map[string]any{},
	}})

	edges, created, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (first): %v", err)
	}
	if len(edges) != 1 || created != 1 {
		t.Fatalf("first call: got %d edges, %d created, want 1, 1", len(edges), created)
	}

	edges, created, err = engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (second): %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("second call: got %d edges, want 1 (the same edge, refreshed)", len(edges))
	}
	if created != 0 {
		t.Errorf("second call: created = %d, want 0 (edge already existed)", created)
	}
}

// TestConfirmedEdgeSurvivesRescan backs H1: UpsertMediaEdge's WHERE-gated DO
// UPDATE returns sql.ErrNoRows (not the pre-existing row) for a
// CONFIRMED/REJECTED edge, and ResolveAndCommit must treat that as "this one
// candidate is locked, keep going" rather than aborting the whole batch --
// dropping every OTHER candidate edge for the same child node along with it.
func TestConfirmedEdgeSurvivesRescan(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p1 := seedNode(t, database, locationID, nodeFixture{Path: "/p1.jpg", FileName: "p1.jpg", FileExt: "jpg"})
	p2 := seedNode(t, database, locationID, nodeFixture{Path: "/p2.jpg", FileName: "p2.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c.jpg", FileName: "c.jpg", FileExt: "jpg"})

	engine := NewEngine(database, nil,
		fixedCandidateResolver{Candidate{
			ParentID: p1.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.60, Tier: 2,
			Resolver: "r1", Evidence: map[string]any{},
		}},
		fixedCandidateResolver{Candidate{
			ParentID: p2.ID, ChildID: c.ID, Rel: "PROXY_OF", Confidence: 0.95, Tier: 1,
			Resolver: "r2", Evidence: map[string]any{},
		}},
	)

	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (first): %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("first call: got %d edges, want 2", len(edges))
	}

	var p1EdgeID int64
	for _, e := range edges {
		if e.SourceNodeID == p1.ID {
			p1EdgeID = e.ID
		}
	}
	if p1EdgeID == 0 {
		t.Fatalf("no edge found from p1 (%d) in %+v", p1.ID, edges)
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: p1EdgeID, ReviewedBy: sql.NullString{String: "operator", Valid: true}})
		return err
	}); err != nil {
		t.Fatalf("ConfirmMediaEdge: %v", err)
	}

	// Re-resolving must NOT error and must NOT drop the p2 edge just
	// because the p1 edge is now human-locked.
	edges, created, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (second, after confirm): %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("second call: got %d edges, want 2 (confirm must not drop the other candidate)", len(edges))
	}
	if created != 0 {
		t.Errorf("second call: created = %d, want 0 (both edges already existed -- the human-locked one must not be miscounted as new)", created)
	}

	for _, e := range edges {
		if e.ID == p1EdgeID {
			if e.ReviewState != "CONFIRMED" {
				t.Errorf("confirmed edge review_state = %q, want CONFIRMED (must not be touched by a later resolve pass)", e.ReviewState)
			}
			if e.Confidence != 0.60 {
				t.Errorf("confirmed edge confidence = %v, want unchanged 0.60", e.Confidence)
			}
		}
	}

	childAfter, err := database.Reader.GetMediaNodeByID(ctx, c.ID)
	if err != nil {
		t.Fatalf("get child after rescan: %v", err)
	}
	if childAfter.GraphStatus != "LINKED" {
		t.Errorf("child graph_status = %q, want LINKED", childAfter.GraphStatus)
	}
}

// TestRejectedEdgeDoesNotForceGraphStatusToNeedsReview backs the
// human-locked-edge fix's own regression: a REJECTED edge is a decision
// about ONE candidate, not a statement that the node needs review. If the
// only edge committed in a resolve pass happens to be a previously-REJECTED
// one (e.g. every other candidate this pass was below needsReviewFloor or
// would have closed a cycle), graph_status must not be forced to
// NEEDS_REVIEW -- that would show the node as "needing review" in the asset
// list while nothing actually appears in the audit queue to resolve it,
// since the audit queue filters on edge-level review_state, not
// graph_status.
func TestRejectedEdgeDoesNotForceGraphStatusToNeedsReview(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p := seedNode(t, database, locationID, nodeFixture{Path: "/p-reject.jpg", FileName: "p.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c-reject.jpg", FileName: "c.jpg", FileExt: "jpg"})

	engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
		Resolver: "r1", Evidence: map[string]any{},
	}})

	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (first): %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("first call: got %d edges, want 1", len(edges))
	}
	edgeID := edges[0].ID

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edgeID, ReviewedBy: sql.NullString{String: "operator", Valid: true}})
		return err
	}); err != nil {
		t.Fatalf("RejectMediaEdge: %v", err)
	}

	childAfterReject, err := database.Reader.GetMediaNodeByID(ctx, c.ID)
	if err != nil {
		t.Fatalf("get child after reject: %v", err)
	}
	statusBeforeRescan := childAfterReject.GraphStatus

	// Re-resolving proposes the SAME candidate again (the resolver is
	// deterministic), which is now human-locked -- the only edge in
	// `committed` this pass is REJECTED.
	edges, created, err := engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (second, after reject): %v", err)
	}
	if len(edges) != 1 || edges[0].ReviewState != "REJECTED" {
		t.Fatalf("second call: got %+v, want one REJECTED edge", edges)
	}
	if created != 0 {
		t.Errorf("second call: created = %d, want 0", created)
	}

	childAfterRescan, err := database.Reader.GetMediaNodeByID(ctx, c.ID)
	if err != nil {
		t.Fatalf("get child after rescan: %v", err)
	}
	if childAfterRescan.GraphStatus != statusBeforeRescan {
		t.Errorf("graph_status changed from %q to %q after a REJECTED-only resolve pass, want unchanged", statusBeforeRescan, childAfterRescan.GraphStatus)
	}
	if childAfterRescan.GraphStatus == "NEEDS_REVIEW" {
		t.Error("graph_status = NEEDS_REVIEW, but the only edge is REJECTED -- nothing will ever appear in the audit queue to resolve this")
	}
}

// TestUpsertMediaEdgeKeepsStrongerPriorPass backs H2: a later resolve pass
// that only proposes a WEAKER candidate for an edge already committed at a
// higher confidence must not downgrade that edge's tier/resolver/
// evidence_json/review_state, even though confidence itself (MAX'd) never
// regresses. Simulates the concrete failure mode: a Tier-3 candidate at
// 0.89 lands AUTO_ACCEPTED on pass 1; pass 2's pHash extraction hiccups so
// only a Tier-2 filename_stem candidate at 0.60 fires for the same pair.
func TestUpsertMediaEdgeKeepsStrongerPriorPass(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p := seedNode(t, database, locationID, nodeFixture{Path: "/p-downgrade.jpg", FileName: "p.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c-downgrade.jpg", FileName: "c.jpg", FileExt: "jpg"})

	strongEngine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.89, Tier: 3,
		Resolver: "heuristic_spatial_temporal", Evidence: map[string]any{"pass": "1"},
	}})
	edges, _, err := strongEngine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (pass 1, strong): %v", err)
	}
	if len(edges) != 1 || edges[0].ReviewState != "AUTO_ACCEPTED" || edges[0].Confidence != 0.89 {
		t.Fatalf("pass 1: got %+v, want one AUTO_ACCEPTED edge at 0.89", edges)
	}

	weakEngine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.60, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{"pass": "2"},
	}})
	edges, _, err = weakEngine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (pass 2, weak): %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("pass 2: got %d edges, want 1", len(edges))
	}
	edge := edges[0]
	if edge.Confidence != 0.89 {
		t.Errorf("confidence = %v, want 0.89 (MAX must never regress)", edge.Confidence)
	}
	if edge.Tier != 3 {
		t.Errorf("tier = %d, want 3 (the winning pass's tier, not the losing pass's)", edge.Tier)
	}
	if edge.Resolver != "heuristic_spatial_temporal" {
		t.Errorf("resolver = %q, want heuristic_spatial_temporal (the winning pass's resolver)", edge.Resolver)
	}
	if edge.ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED (a weaker later pass must not downgrade it)", edge.ReviewState)
	}
}

// TestUpsertMediaEdgeUpgradesOnStrongerPass is TestUpsertMediaEdgeKeepsStrongerPriorPass's
// mirror: a genuinely STRONGER later pass must still win and its
// tier/resolver/evidence/review_state must all be adopted together, not
// left half-updated.
func TestUpsertMediaEdgeUpgradesOnStrongerPass(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p := seedNode(t, database, locationID, nodeFixture{Path: "/p-upgrade.jpg", FileName: "p.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c-upgrade.jpg", FileName: "c.jpg", FileExt: "jpg"})

	weakEngine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.60, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{"pass": "1"},
	}})
	if _, _, err := weakEngine.ResolveAndCommit(ctx, asGraphNode(c)); err != nil {
		t.Fatalf("ResolveAndCommit (pass 1, weak): %v", err)
	}

	strongEngine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
		Resolver: "xmp_original_document_id", Evidence: map[string]any{"pass": "2"},
	}})
	edges, _, err := strongEngine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (pass 2, strong): %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("pass 2: got %d edges, want 1", len(edges))
	}
	edge := edges[0]
	if edge.Confidence != 0.95 {
		t.Errorf("confidence = %v, want 0.95", edge.Confidence)
	}
	if edge.Tier != 1 {
		t.Errorf("tier = %d, want 1 (the stronger pass's tier)", edge.Tier)
	}
	if edge.Resolver != "xmp_original_document_id" {
		t.Errorf("resolver = %q, want xmp_original_document_id", edge.Resolver)
	}
	if edge.ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED", edge.ReviewState)
	}
}

// TestUpsertMediaEdgeTieDoesNotDowngradeAutoAccept backs a Hermes review
// finding on PR #128: per-tier auto-accept thresholds differ (0.85 for
// Tier 3, 0.90 otherwise), so an EXACT confidence tie between a stored
// Tier-3 AUTO_ACCEPTED edge and a later Tier-2 candidate at that same
// confidence must not let the tie-break hand the row to the weaker-tier
// candidate -- confidence wouldn't regress (still 0.89), but review_state
// would, from AUTO_ACCEPTED to NEEDS_REVIEW, which is exactly the class of
// bug UpsertMediaEdge's WHERE-keyed CASE exists to prevent. And because
// tier/resolver/evidence_json/review_state are always adopted together
// (never independently), the blocked tie must leave the ORIGINAL Tier-3
// provenance fully intact, not a mix of new tier/resolver with stale
// review_state.
func TestUpsertMediaEdgeTieDoesNotDowngradeAutoAccept(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	p := seedNode(t, database, locationID, nodeFixture{Path: "/p-tie.jpg", FileName: "p.jpg", FileExt: "jpg"})
	c := seedNode(t, database, locationID, nodeFixture{Path: "/c-tie.jpg", FileName: "c.jpg", FileExt: "jpg"})

	tier3Engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.89, Tier: 3,
		Resolver: "heuristic_spatial_temporal", Evidence: map[string]any{"pass": "1"},
	}})
	edges, _, err := tier3Engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (pass 1, tier 3 @ 0.89): %v", err)
	}
	if len(edges) != 1 || edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Fatalf("pass 1: got %+v, want one AUTO_ACCEPTED edge", edges)
	}

	// Same confidence (0.89), lower tier: 0.89 clears Tier 3's 0.85
	// threshold but not Tier 2's 0.90, so Engine computes NEEDS_REVIEW for
	// THIS candidate even though its confidence ties the stored value.
	tier2Engine := NewEngine(database, nil, fixedCandidateResolver{Candidate{
		ParentID: p.ID, ChildID: c.ID, Rel: "DERIVED_FROM", Confidence: 0.89, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{"pass": "2"},
	}})
	edges, _, err = tier2Engine.ResolveAndCommit(ctx, asGraphNode(c))
	if err != nil {
		t.Fatalf("ResolveAndCommit (pass 2, tier 2 @ 0.89 tie): %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("pass 2: got %d edges, want 1", len(edges))
	}
	edge := edges[0]
	if edge.Confidence != 0.89 {
		t.Errorf("confidence = %v, want 0.89 (unchanged)", edge.Confidence)
	}
	if edge.ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("review_state = %q, want AUTO_ACCEPTED (a same-confidence, lower-tier candidate must not downgrade it)", edge.ReviewState)
	}
	if edge.Tier != 3 {
		t.Errorf("tier = %d, want 3 (original provenance must stay intact when the tie is blocked)", edge.Tier)
	}
	if edge.Resolver != "heuristic_spatial_temporal" {
		t.Errorf("resolver = %q, want heuristic_spatial_temporal (original provenance must stay intact when the tie is blocked)", edge.Resolver)
	}
}

func TestLookupBySpatialTemporal(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	baseTime := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	timePlus1s := baseTime.Add(1 * time.Second)
	timePlus5s := baseTime.Add(5 * time.Second)
	phashVal := int64(123456789)

	matchParent := seedNode(t, database, locationID, nodeFixture{
		Path:         "/match_parent.arw",
		FileName:     "match_parent.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL123",
		LensModel:    "FE 24-70mm F2.8 GM",
		CapturedAt:   &baseTime,
		PHash:        &phashVal,
	})

	_ = seedNode(t, database, locationID, nodeFixture{
		Path:         "/outside_window.arw",
		FileName:     "outside_window.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL123",
		CapturedAt:   &timePlus5s,
	})

	_ = seedNode(t, database, locationID, nodeFixture{
		Path:         "/different_serial.arw",
		FileName:     "different_serial.arw",
		FileExt:      "arw",
		CameraSerial: "OTHER_SERIAL",
		CapturedAt:   &baseTime,
	})

	archivedParent := seedNode(t, database, locationID, nodeFixture{
		Path:         "/archived.arw",
		FileName:     "archived.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL123",
		CapturedAt:   &baseTime,
	})

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(ctx, archivedParent.ID)
	}); err != nil {
		t.Fatalf("ArchiveMediaNode: %v", err)
	}

	childNode := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child.jpg",
		FileName:     "child.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL123",
		LensModel:    "FE 24-70mm F2.8 GM",
		CapturedAt:   &timePlus1s,
	})

	lookup := NewLookup(database.Reader)

	// Guard checks: empty serial or zero time return empty slice
	noSerial, err := lookup.BySpatialTemporal(ctx, "", "", timePlus1s, 2*time.Second, childNode.ID)
	if err != nil || len(noSerial) != 0 {
		t.Errorf("empty cameraSerial returned %d candidates, err: %v, want 0", len(noSerial), err)
	}
	zeroTime, err := lookup.BySpatialTemporal(ctx, "SERIAL123", "", time.Time{}, 2*time.Second, childNode.ID)
	if err != nil || len(zeroTime) != 0 {
		t.Errorf("zero capturedAt returned %d candidates, err: %v, want 0", len(zeroTime), err)
	}

	candidates, err := lookup.BySpatialTemporal(ctx, "SERIAL123", "", timePlus1s, 2*time.Second, childNode.ID)
	if err != nil {
		t.Fatalf("BySpatialTemporal: %v", err)
	}

	if len(candidates) != 1 {
		t.Fatalf("candidates count = %d, want 1", len(candidates))
	}

	c := candidates[0]
	if c.ID != matchParent.ID {
		t.Errorf("candidate ID = %d, want %d", c.ID, matchParent.ID)
	}
	if c.CameraSerial != "SERIAL123" {
		t.Errorf("CameraSerial = %q, want SERIAL123", c.CameraSerial)
	}
	if c.LensModel != "FE 24-70mm F2.8 GM" {
		t.Errorf("LensModel = %q, want FE 24-70mm F2.8 GM", c.LensModel)
	}
	if c.PHash == nil || *c.PHash != phashVal {
		t.Errorf("PHash = %v, want %d", c.PHash, phashVal)
	}
}

// TestPromotedCapturedAtUnixEnablesTier3MatchAfterReconcile backs #204: a
// child indexed before it had a capture time (the inherit-metadata case --
// node_metadata can carry an inherited EXIF:DateTimeOriginal while
// captured_at_unix stays NULL until the pipeline's touched-branch reconcile,
// internal/pipeline.reconcilePromotedColumns, promotes it) is invisible to
// HeuristicSpatialTemporalResolver, since ListTier3Candidates matches on
// camera_serial + captured_at_unix via ix_media_nodes_camera_time and a NULL
// captured_at_unix can never fall inside anyone's ±2s window. Once that
// column is promoted -- exercised here via the same
// UpdateMediaNodePromotedColumns query the pipeline uses, not raw SQL -- a
// re-resolve of the same child finds the match. There is no test elsewhere
// that re-resolves after a node field changes underneath an already-seeded
// node; this is that case.
func TestPromotedCapturedAtUnixEnablesTier3MatchAfterReconcile(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	phash := int64(0x0000000000000000)

	parent := seedNode(t, database, locationID, nodeFixture{
		Path:         "/parent.arw",
		FileName:     "parent.arw",
		FileExt:      "arw",
		CameraSerial: "SERIAL_ABC",
		LensModel:    "FE 85mm F1.4 GM",
		CapturedAt:   &t0,
		PHash:        &phash,
	})

	// Child seeded with no CapturedAt at all -- captured_at_unix NULL, as if
	// indexed before exiftool derived a capture time (or before an
	// inherit-metadata call copied one in).
	child := seedNode(t, database, locationID, nodeFixture{
		Path:         "/child.jpg",
		FileName:     "child.jpg",
		FileExt:      "jpg",
		CameraSerial: "SERIAL_ABC",
		LensModel:    "FE 85mm F1.4 GM",
		PHash:        &phash,
	})
	if child.CapturedAtUnix.Valid {
		t.Fatalf("pre-condition broken: child already has captured_at_unix set (%+v)", child.CapturedAtUnix)
	}

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})

	edgesBefore, _, err := engine.ResolveAndCommit(ctx, asGraphNode(child))
	if err != nil {
		t.Fatalf("ResolveAndCommit (captured_at_unix NULL): %v", err)
	}
	if len(edgesBefore) != 0 {
		t.Fatalf("edges before promotion = %d, want 0 (NULL captured_at_unix can't fall in any ±2s window)", len(edgesBefore))
	}

	// Promote captured_at_unix the same way the pipeline's touched-branch
	// reconcile does -- via UpdateMediaNodePromotedColumns, not raw SQL --
	// landing the child within the parent's ±2s window.
	t1 := t0.Add(1 * time.Second)
	// Pass every column as an effective value, not just the one under test --
	// the query's contract (see its doc comment) is that the caller always
	// passes a full effective set, never a partial one; a partial call here
	// would otherwise model (and silently normalize) misuse of the query.
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:                 child.ID,
			OriginalDocumentID: child.OriginalDocumentID,
			DocumentID:         child.DocumentID,
			DerivedFromID:      child.DerivedFromID,
			CameraModel:        child.CameraModel,
			CameraSerial:       child.CameraSerial,
			LensModel:          child.LensModel,
			CapturedAtUnix:     sql.NullInt64{Int64: t1.Unix(), Valid: true},
		})
	}); err != nil {
		t.Fatalf("UpdateMediaNodePromotedColumns: %v", err)
	}

	reconciledChild, err := database.Reader.GetLiveNodeByPath(ctx, "/child.jpg")
	if err != nil {
		t.Fatalf("re-fetch child: %v", err)
	}
	if !reconciledChild.CapturedAtUnix.Valid || reconciledChild.CapturedAtUnix.Int64 != t1.Unix() {
		t.Fatalf("pre-condition broken: promotion didn't take (%+v)", reconciledChild.CapturedAtUnix)
	}

	edgesAfter, _, err := engine.ResolveAndCommit(ctx, asGraphNode(reconciledChild))
	if err != nil {
		t.Fatalf("ResolveAndCommit (captured_at_unix promoted): %v", err)
	}
	if len(edgesAfter) != 1 {
		t.Fatalf("edges after promotion = %d, want 1 (the match the resolver couldn't previously see)", len(edgesAfter))
	}
	if edgesAfter[0].SourceNodeID != parent.ID {
		t.Errorf("SourceNodeID = %d, want %d", edgesAfter[0].SourceNodeID, parent.ID)
	}
	if edgesAfter[0].ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("ReviewState = %q, want AUTO_ACCEPTED", edgesAfter[0].ReviewState)
	}
}

// A node already LINKED through a strong edge must not be knocked back to
// NEEDS_REVIEW because a later pass also proposes an additional WEAK
// candidate: status derives from ALL of the node's persisted edges, not just
// the ones this pass happened to emit. (Every full scan re-resolves every
// node, so the downgrade used to repeat constantly.)
func TestWeakExtraCandidateDoesNotDowngradeLinkedNode(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	strongParent := seedNode(t, database, locationID, nodeFixture{Path: "/sp.jpg", FileName: "sp.jpg", FileExt: "jpg"})
	weakParent := seedNode(t, database, locationID, nodeFixture{Path: "/wp.jpg", FileName: "wp.jpg", FileExt: "jpg"})
	child := seedNode(t, database, locationID, nodeFixture{Path: "/child.jpg", FileName: "child.jpg", FileExt: "jpg"})

	strong := Candidate{ParentID: strongParent.ID, ChildID: child.ID, Rel: "DERIVED_FROM", Confidence: 0.95, Tier: 1, Resolver: "strong", Evidence: map[string]any{}}
	if _, _, err := NewEngine(database, nil, fixedCandidateResolver{strong}).ResolveAndCommit(ctx, asGraphNode(child)); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GraphStatus != "LINKED" {
		t.Fatalf("setup: graph_status = %q, want LINKED", got.GraphStatus)
	}

	// Second pass: ONLY a weak candidate from a different parent is proposed.
	weak := Candidate{ParentID: weakParent.ID, ChildID: child.ID, Rel: "DERIVED_FROM", Confidence: 0.55, Tier: 2, Resolver: "weak", Evidence: map[string]any{}}
	edges, _, err := NewEngine(database, nil, fixedCandidateResolver{weak}).ResolveAndCommit(ctx, asGraphNode(child))
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if len(edges) != 1 || edges[0].ReviewState != "NEEDS_REVIEW" {
		t.Fatalf("setup: second pass edges = %+v, want one NEEDS_REVIEW edge", edges)
	}
	got, err = database.Reader.GetMediaNodeByID(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GraphStatus != "LINKED" {
		t.Fatalf("graph_status = %q after a weak extra candidate; a node with a strong edge must stay LINKED", got.GraphStatus)
	}
}

type noCandidateResolver struct{}

func (noCandidateResolver) Name() string { return "none" }
func (noCandidateResolver) Tier() int    { return 3 }
func (noCandidateResolver) Resolve(context.Context, Node, Lookup) ([]Candidate, error) {
	return nil, nil
}

// A pass that produces no above-floor candidates writes nothing, so it must
// not take the single writer connection (every full scan re-resolves every
// node and most resolve to nothing).
func TestResolveAndCommitWithoutCandidatesSkipsWriter(t *testing.T) {
	database := openTestDB(t)
	loc := seedLocation(t, database)
	node := seedNode(t, database, loc, nodeFixture{Path: "/x/solo.jpg", FileName: "solo.jpg", FileExt: ".jpg"})
	eng := NewEngine(database, nil, noCandidateResolver{})

	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = database.InTx(context.Background(), func(*sqlcgen.Queries) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer func() { close(release); <-done }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	edges, created, err := eng.ResolveAndCommit(ctx, asGraphNode(node))
	if err != nil || len(edges) != 0 || created != 0 {
		t.Fatalf("ResolveAndCommit = (%v, %d, %v), want empty result without waiting for the writer", edges, created, err)
	}
}
