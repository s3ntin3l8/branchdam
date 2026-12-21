package graph

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// spatialLookup returns a fixed parent set for BySpatialTemporal.
type spatialLookup struct {
	stemLookup
	parents []Node
}

func (l spatialLookup) BySpatialTemporal(context.Context, string, string, time.Time, time.Duration, int64) ([]Node, error) {
	return l.parents, nil
}

func editorTestNodes() (child, parent Node) {
	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	ph := int64(0)
	near := int64(0x0F) // Hamming 4
	parent = Node{ID: 1, FileName: "IMG_0001.HEIC", FileExt: "heic", CameraModel: "iPhone 15 Pro", CapturedAt: &t0, PHash: &near}
	child = Node{ID: 2, FileName: "IMG_0001-edit.jpg", FileExt: "jpg", CameraModel: "iPhone 15 Pro", CapturedAt: &t0, PHash: &ph, Software: "Luminar Neo"}
	return child, parent
}

func resolveEditor(t *testing.T, child Node, parents ...Node) []Candidate {
	t.Helper()
	got, err := HeuristicSpatialTemporalResolver{}.Resolve(context.Background(), child, spatialLookup{parents: parents})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return got
}

func TestEditorExportStillMatchesPhoneOriginal(t *testing.T) {
	child, parent := editorTestNodes()
	got := resolveEditor(t, child, parent)
	if len(got) != 1 {
		t.Fatalf("candidates = %d, want 1", len(got))
	}
	c := got[0]
	if c.ParentID != parent.ID || c.ChildID != child.ID {
		t.Errorf("edge %d -> %d, want %d -> %d", c.ParentID, c.ChildID, parent.ID, child.ID)
	}
	if c.Confidence != 0.80 {
		t.Errorf("Confidence = %v, want 0.80", c.Confidence)
	}
	if c.Rel != "DERIVED_FROM" || c.Tier != 3 {
		t.Errorf("Rel/Tier = %s/%d", c.Rel, c.Tier)
	}
	if c.Evidence["match"] != "editor_export_still" || c.Evidence["editor"] != "Luminar Neo" ||
		c.Evidence["camera_model"] != "iPhone 15 Pro" || c.Evidence["hamming_distance"] != 4 ||
		c.Evidence["capture_delta_seconds"] != 0.0 {
		t.Errorf("Evidence = %v", c.Evidence)
	}
}

func TestEditorExportStillScoring(t *testing.T) {
	child, parent := editorTestNodes()
	child.LensModel, parent.LensModel = "iPhone 15 Pro back camera", "iPhone 15 Pro back camera"
	if got := resolveEditor(t, child, parent); len(got) != 1 || got[0].Confidence != 0.84 {
		t.Errorf("lens match + Hamming<=6 = %+v, want one at the 0.84 cap", got)
	}
	far := int64(0x1FF) // Hamming 9: no distance bonus
	parent.PHash = &far
	if got := resolveEditor(t, child, parent); len(got) != 1 || got[0].Confidence != 0.79 {
		t.Errorf("lens match, Hamming 9 = %+v, want 0.79", got)
	}
}

func TestEditorExportStillRejections(t *testing.T) {
	cases := map[string]func(child, parent *Node){
		"hamming above 12":               func(_, p *Node) { v := int64(0x7FFF); p.PHash = &v },
		"export not by an editor":        func(c, _ *Node) { c.Software = "Apple Photos" },
		"parent carries editor software": func(_, p *Node) { p.CreatorTool = "Adobe Lightroom" },
		"different model":                func(_, p *Node) { p.CameraModel = "Pixel 8" },
		"child model empty":              func(c, p *Node) { c.CameraModel, p.CameraModel = "", "" },
		"more than a second apart":       func(_, p *Node) { v := p.CapturedAt.Add(2 * time.Second); p.CapturedAt = &v },
		"parent pHash missing":           func(_, p *Node) { p.PHash = nil },
		"child pHash missing":            func(c, _ *Node) { c.PHash = nil },
		"different serials":              func(c, p *Node) { c.CameraSerial, p.CameraSerial = "A", "B" },
		"video parent":                   func(_, p *Node) { p.FileExt = "mov" },
		"XMP parent with stale file_ext": func(_, p *Node) { p.FileName = "IMG_0001.XMP" },
		"XMP child with stale file_ext":  func(c, _ *Node) { c.FileName = "IMG_0001-edit.xmp" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			child, parent := editorTestNodes()
			mutate(&child, &parent)
			if got := resolveEditor(t, child, parent); len(got) != 0 {
				t.Errorf("candidates = %+v, want none", got)
			}
		})
	}
}

func TestEditorExportStillNeverMakesAnExportTheParent(t *testing.T) {
	export, original := editorTestNodes()
	// The "original" now carries editor software and the "export" does not:
	// the reverse direction must not produce a candidate.
	original.Software, export.Software = "Luminar Neo", ""
	original.ID, export.ID = 2, 1
	if got := resolveEditor(t, export, original); len(got) != 0 {
		t.Errorf("reverse direction candidates = %+v, want none", got)
	}
	// Both sides name an editor: neither is an untouched original.
	child, parent := editorTestNodes()
	parent.Software = "Adobe Photoshop"
	if got := resolveEditor(t, child, parent); len(got) != 0 {
		t.Errorf("edited parent candidates = %+v, want none", got)
	}
}

func TestEditorExportStillMatchesCreatorToolAndSerial(t *testing.T) {
	child, parent := editorTestNodes()
	child.Software, child.CreatorTool = "", "Adobe Photoshop Lightroom Classic"
	child.CameraSerial, parent.CameraSerial = "S1", "S1"
	if got := resolveEditor(t, child, parent); len(got) != 1 || got[0].Evidence["editor"] != "Adobe Photoshop Lightroom Classic" {
		t.Errorf("CreatorTool match = %+v", got)
	}
	parent.CameraSerial = ""
	if got := resolveEditor(t, child, parent); len(got) != 1 {
		t.Errorf("serial missing on one side = %+v, want a candidate", got)
	}
}

func TestEditorExportStillPicksSingleBestParent(t *testing.T) {
	child, parent := editorTestNodes()
	closer := int64(0x01) // Hamming 1
	other := parent
	other.ID, other.PHash = 7, &closer
	got := resolveEditor(t, child, parent, other)
	if len(got) != 1 || got[0].ParentID != 7 {
		t.Fatalf("got %+v, want one candidate to parent 7 (lower Hamming)", got)
	}
	// Same Hamming and delta: lowest parent id.
	tie := parent
	tie.ID = 5
	if got := resolveEditor(t, child, tie, parent); len(got) != 1 || got[0].ParentID != 1 {
		t.Fatalf("tie got %+v, want parent 1", got)
	}
}

func TestEditorExportStillCommitsAsNeedsReview(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	t0 := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	childHash, parentHash := int64(0), int64(0x0F)
	parent := seedNode(t, database, locationID, nodeFixture{
		Path: "/IMG_0001.heic", FileName: "IMG_0001.heic", FileExt: "heic",
		CameraModel: "iPhone 15 Pro", CapturedAt: &t0, PHash: &parentHash,
	})
	child := seedNode(t, database, locationID, nodeFixture{
		Path: "/export.jpg", FileName: "export.jpg", FileExt: "jpg",
		CameraModel: "iPhone 15 Pro", CapturedAt: &t0, PHash: &childHash, Software: "Luminar Neo",
	})

	engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(child))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges = %d, want 1", len(edges))
	}
	if edges[0].SourceNodeID != parent.ID || edges[0].TargetNodeID != child.ID {
		t.Errorf("edge %d -> %d, want %d -> %d", edges[0].SourceNodeID, edges[0].TargetNodeID, parent.ID, child.ID)
	}
	if edges[0].Confidence != 0.80 || edges[0].ReviewState != "NEEDS_REVIEW" {
		t.Errorf("Confidence/ReviewState = %v/%s, want 0.80/NEEDS_REVIEW", edges[0].Confidence, edges[0].ReviewState)
	}
}

func TestEditorExportStillLeavesSameSerialRawPairToExistingPath(t *testing.T) {
	child, parent := editorTestNodes()
	parent.FileName, parent.FileExt = "IMG_0001.CR3", "cr3"
	child.CameraSerial, parent.CameraSerial = "SERIAL1", "SERIAL1"

	// Baseline: the export without editor software, handled by the RAW path.
	plain := child
	plain.Software = ""
	want := resolveEditor(t, plain, parent)
	if len(want) != 1 || want[0].Evidence["camera_serial"] != "SERIAL1" {
		t.Fatalf("baseline = %+v, want one serial-based candidate", want)
	}

	got := resolveEditor(t, child, parent)
	if len(got) != 1 {
		t.Fatalf("candidates = %d, want 1", len(got))
	}
	if got[0].Confidence != want[0].Confidence {
		t.Errorf("Confidence = %v, want unchanged %v", got[0].Confidence, want[0].Confidence)
	}
	if _, ok := got[0].Evidence["match"]; ok {
		t.Errorf("Evidence = %v, editor path must not apply", got[0].Evidence)
	}
	if got[0].Evidence["camera_serial"] != "SERIAL1" {
		t.Errorf("Evidence = %v, want camera_serial kept", got[0].Evidence)
	}

	// Far pHash: the RAW path drops it, and the editor path must not revive it.
	far := int64(0x7FF) // Hamming 11
	parent.PHash = &far
	if got := resolveEditor(t, child, parent); len(got) != 0 {
		t.Errorf("Hamming 11 same-serial RAW pair = %+v, want none", got)
	}
}

// countingSpatialLookup counts BySpatialTemporal calls.
type countingSpatialLookup struct {
	spatialLookup
	calls *int
}

func (l countingSpatialLookup) BySpatialTemporal(ctx context.Context, a, b string, c time.Time, d time.Duration, e int64) ([]Node, error) {
	*l.calls++
	return l.spatialLookup.BySpatialTemporal(ctx, a, b, c, d, e)
}

func TestEditorExportResolveReadsSpatialTemporalOnce(t *testing.T) {
	child, parent := editorTestNodes()
	var calls int
	lk := countingSpatialLookup{spatialLookup: spatialLookup{parents: []Node{parent}}, calls: &calls}
	got, err := HeuristicSpatialTemporalResolver{}.Resolve(context.Background(), child, lk)
	if err != nil || len(got) != 1 {
		t.Fatalf("Resolve = %v, %v; want one candidate", got, err)
	}
	if calls != 1 {
		t.Errorf("BySpatialTemporal calls = %d, want 1", calls)
	}
}

// countingTagQuerier answers ListEditorTagsByNodes from rows and counts reads.
type countingTagQuerier struct {
	sqlcgen.Querier
	rows  []sqlcgen.ListEditorTagsByNodesRow
	calls int
}

func (q *countingTagQuerier) ListEditorTagsByNodes(_ context.Context, _ string) ([]sqlcgen.ListEditorTagsByNodesRow, error) {
	q.calls++
	return q.rows, nil
}

func TestLoadEditorTagsBatchesOneReadForAllNodes(t *testing.T) {
	q := &countingTagQuerier{rows: []sqlcgen.ListEditorTagsByNodesRow{
		{NodeID: 1, Key: "EXIF:Software", Value: "Luminar Neo"},
		{NodeID: 2, Key: "XMP:CreatorTool", Value: "Adobe Lightroom"},
		{NodeID: 2, Key: "EXIF:Software", Value: "Apple Photos"},
	}}
	nodes := []Node{{ID: 1}, {ID: 2}, {ID: 3}}
	loadEditorTags(context.Background(), q, &nodes[0], &nodes[1], &nodes[2])
	if q.calls != 1 {
		t.Errorf("reads = %d, want 1", q.calls)
	}
	if nodes[0].Software != "Luminar Neo" || nodes[0].CreatorTool != "" ||
		nodes[1].Software != "Apple Photos" || nodes[1].CreatorTool != "Adobe Lightroom" ||
		nodes[2].Software != "" || nodes[2].CreatorTool != "" {
		t.Errorf("tags = %+v", nodes)
	}

	// Nothing left to fill: no read at all.
	q.calls = 0
	full := Node{ID: 9, Software: "a", CreatorTool: "b"}
	loadEditorTags(context.Background(), q, &full)
	if q.calls != 0 {
		t.Errorf("reads for a fully tagged node = %d, want 0", q.calls)
	}
}
