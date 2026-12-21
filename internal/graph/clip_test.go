package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// fakeClipIndex scores a fixed cosine per (source, candidate); nodes absent
// from has have no vectors. set also stores a node_clip_frames row for each
// node it gives vectors, as the smart-search worker would, since
// ListClipLineageMasters only lists masters with stored frames.
type fakeClipIndex struct {
	t      *testing.T
	db     *db.DB
	has    map[int64]bool
	scores map[int64]map[int64]ClipMatch // source -> candidate -> match
	calls  int
}

func (f *fakeClipIndex) Has(id int64) bool { return f.has[id] }

func (f *fakeClipIndex) SimilarTo(source int64, candidates []int64, k int) ([]ClipMatch, error) {
	f.calls++
	var out []ClipMatch
	for _, id := range candidates {
		if m, ok := f.scores[source][id]; ok && f.has[id] {
			m.NodeID = id
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].NodeID < out[j].NodeID
	})
	if k > 0 && len(out) > k {
		out = out[:k]
	}
	return out, nil
}

func (f *fakeClipIndex) set(source, cand int64, score float64, frameMs, candMs int64) {
	f.t.Helper()
	for _, id := range []int64{source, cand} {
		if f.has[id] {
			continue
		}
		f.has[id] = true
		if err := f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.InsertClipFrame(context.Background(), sqlcgen.InsertClipFrameParams{
				NodeID: id, FrameMs: 0, Embedding: make([]byte, 4), Model: "fake-clip",
			})
		}); err != nil {
			f.t.Fatalf("seed clip frame for node %d: %v", id, err)
		}
	}
	if f.scores[source] == nil {
		f.scores[source] = map[int64]ClipMatch{}
	}
	f.scores[source][cand] = ClipMatch{Score: score, FrameMs: frameMs, CandFrameMs: candMs}
}

func newFakeClipIndex(t *testing.T, database *db.DB) *fakeClipIndex {
	return &fakeClipIndex{t: t, db: database, has: map[int64]bool{}, scores: map[int64]map[int64]ClipMatch{}}
}

func clipOn() ClipLineageConfig {
	return ClipLineageConfig{Enabled: true, SmartSearchUsable: true, MinScore: 0.90, MaxCandidates: 5}
}

func setDuration(t *testing.T, database *db.DB, nodeID int64, sec float64) {
	t.Helper()
	ctx := context.Background()
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID, Source: "ffprobe", Key: "duration_seconds", Value: strconv.FormatFloat(sec, 'f', -1, 64),
		})
	}); err != nil {
		t.Fatalf("set duration: %v", err)
	}
}

func clipEdgesTo(t *testing.T, database *db.DB, child int64) []sqlcgen.MediaEdge {
	t.Helper()
	var out []sqlcgen.MediaEdge
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		out, err = q.ListEdgesByTarget(context.Background(), child)
		return err
	}); err != nil {
		t.Fatalf("list edges: %v", err)
	}
	return out
}

type clipFixture struct {
	database                      *db.DB
	idx                           *fakeClipIndex
	child, inWindow, later, short sqlcgen.MediaNode
}

// seedClipLibrary seeds one re-encoded export (mp4, 60 s) and three RAW
// masters that all look like it: one inside the window, one captured after
// the export, and one too short to be its source.
func seedClipLibrary(t *testing.T) clipFixture {
	t.Helper()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	before, after := at.Add(-time.Hour), at.Add(time.Hour)

	f := clipFixture{database: database, idx: newFakeClipIndex(t, database)}
	f.child = seedNode(t, database, loc, nodeFixture{Path: "/exports/final cut v3.mp4", FileName: "final cut v3.mp4", FileExt: "mp4", CapturedAt: &at, CameraModel: "FX3"})
	f.inWindow = seedNode(t, database, loc, nodeFixture{Path: "/masters/A001.mxf", FileName: "A001.mxf", FileExt: "mxf", CapturedAt: &before, CameraModel: "FX3"})
	f.later = seedNode(t, database, loc, nodeFixture{Path: "/masters/A002.mxf", FileName: "A002.mxf", FileExt: "mxf", CapturedAt: &after, CameraModel: "FX3"})
	f.short = seedNode(t, database, loc, nodeFixture{Path: "/masters/A003.mxf", FileName: "A003.mxf", FileExt: "mxf", CapturedAt: &before, CameraModel: "FX3"})
	setDuration(t, database, f.child.ID, 60)
	setDuration(t, database, f.inWindow.ID, 62)
	setDuration(t, database, f.later.ID, 62)
	setDuration(t, database, f.short.ID, 30)

	f.idx.set(f.child.ID, f.inWindow.ID, 0.96, 4000, 9000)
	f.idx.set(f.child.ID, f.later.ID, 0.99, 0, 0)
	f.idx.set(f.child.ID, f.short.ID, 0.98, 0, 0)
	return f
}

func clipEngine(database *db.DB, idx ClipIndex, cfg func() ClipLineageConfig) *Engine {
	e := newEngine(database)
	e.SetClipResolver(NewClipSimilarityResolver(idx, cfg))
	return e
}

// A high-cosine master inside the time and duration window is proposed,
// below auto-accept, as NEEDS_REVIEW with the score and both frames in the
// evidence; masters outside the window are not, however similar.
func TestClipLineageProposesInWindowBelowAutoAccept(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	engine := clipEngine(f.database, f.idx, clipOn)

	edges, created, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if len(edges) != 1 || created != 1 {
		t.Fatalf("got %d edges (%d created), want exactly the in-window master: %+v", len(edges), created, edges)
	}
	e := edges[0]
	if e.SourceNodeID != f.inWindow.ID || e.TargetNodeID != f.child.ID {
		t.Fatalf("edge %d->%d, want %d->%d", e.SourceNodeID, e.TargetNodeID, f.inWindow.ID, f.child.ID)
	}
	if e.ReviewState != "NEEDS_REVIEW" || e.Resolver != ClipSimilarityResolverName || e.Tier != 3 {
		t.Errorf("edge = %s/%s/tier %d, want NEEDS_REVIEW/clip_similarity/tier 3", e.ReviewState, e.Resolver, e.Tier)
	}
	if e.Confidence >= AutoAcceptThresholdForTier(3) || e.Confidence < NeedsReviewFloor {
		t.Errorf("confidence = %v, want in [%v, %v)", e.Confidence, NeedsReviewFloor, AutoAcceptThresholdForTier(3))
	}
	var ev map[string]map[string]any
	if err := json.Unmarshal([]byte(e.EvidenceJson), &ev); err != nil {
		t.Fatalf("evidence: %v", err)
	}
	clip := ev[ClipSimilarityResolverName]
	if clip["score"] != 0.96 || clip["frameMs"] != float64(4000) || clip["cand_frameMs"] != float64(9000) {
		t.Errorf("evidence = %v, want score 0.96, frameMs 4000, cand_frameMs 9000", clip)
	}
	child, err := f.database.Reader.GetMediaNodeByID(ctx, f.child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if child.GraphStatus != "NEEDS_REVIEW" {
		t.Errorf("child graph_status = %s, want NEEDS_REVIEW", child.GraphStatus)
	}

	// A second resolve (the next scan) re-proposes nothing: the child is no
	// longer UNLINKED.
	calls := f.idx.calls
	if _, created, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child)); err != nil || created != 0 {
		t.Fatalf("second resolve: created %d, err %v", created, err)
	}
	if f.idx.calls != calls {
		t.Error("a node no longer UNLINKED was scored again")
	}
}

// A match below minScore is not proposed.
func TestClipLineageBelowMinScore(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	f.idx.set(f.child.ID, f.inWindow.ID, 0.89, 0, 0)
	engine := clipEngine(f.database, f.idx, clipOn)
	if edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child)); err != nil || len(edges) != 0 {
		t.Fatalf("got %d edges (err %v), want none below minScore", len(edges), err)
	}
}

// A REJECTED pair is never proposed again: not on the next resolve, not
// from the worker's hook, and not under another relationship type.
func TestClipLineageRejectedPairNotReproposed(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	engine := clipEngine(f.database, f.idx, clipOn)

	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child))
	if err != nil || len(edges) != 1 {
		t.Fatalf("first resolve: %d edges, err %v", len(edges), err)
	}
	if err := f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edges[0].ID, ReviewedBy: sql.NullString{String: "operator", Valid: true}}); err != nil {
			return err
		}
		return RecomputeStatusFromPersistedEdges(ctx, q, f.child.ID)
	}); err != nil {
		t.Fatalf("reject: %v", err)
	}

	if _, created, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child)); err != nil || created != 0 {
		t.Fatalf("resolve after reject: created %d, err %v", created, err)
	}
	if n, err := engine.ProposeClipLineage(ctx, f.child.ID); err != nil || n != 0 {
		t.Fatalf("ProposeClipLineage after reject: created %d, err %v", n, err)
	}
	got := clipEdgesTo(t, f.database, f.child.ID)
	if len(got) != 1 || got[0].ReviewState != "REJECTED" {
		t.Fatalf("edges to child = %+v, want only the REJECTED one", got)
	}

	// A pair rejected under another relationship type (here a DERIVED_FROM
	// the CLIP resolver would propose as FINAL_EXPORT for a still) is not
	// proposed either.
	loc := seedLocation(t, f.database)
	at := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	before := at.Add(-time.Minute)
	still := seedNode(t, f.database, loc, nodeFixture{Path: "/exports/poster.jpg", FileName: "poster.jpg", FileExt: "jpg", CapturedAt: &at})
	raw := seedNode(t, f.database, loc, nodeFixture{Path: "/masters/DSC0001.ARW", FileName: "DSC0001.ARW", FileExt: "ARW", CapturedAt: &before})
	f.idx.set(still.ID, raw.ID, 0.99, 0, 0)
	if err := f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw.ID, TargetNodeID: still.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.6, Tier: 3, Resolver: "manual", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{String: "operator", Valid: true}}); err != nil {
			return err
		}
		return RecomputeStatusFromPersistedEdges(ctx, q, still.ID)
	}); err != nil {
		t.Fatalf("seed rejected edge: %v", err)
	}
	if n, err := engine.ProposeClipLineage(ctx, still.ID); err != nil || n != 0 {
		t.Fatalf("ProposeClipLineage for a pair rejected as DERIVED_FROM: created %d, err %v", n, err)
	}
	if got := clipEdgesTo(t, f.database, still.ID); len(got) != 1 || got[0].RelationshipType != "DERIVED_FROM" {
		t.Fatalf("edges to still = %+v, want only the rejected DERIVED_FROM", got)
	}
}

// With graph.clipLineage off, or smart search not usable, nothing is
// proposed and the index is never scored.
func TestClipLineageOffMakesNoProposals(t *testing.T) {
	ctx := context.Background()
	for name, cfg := range map[string]ClipLineageConfig{
		"setting off":      {Enabled: false, SmartSearchUsable: true, MinScore: 0.9, MaxCandidates: 5},
		"smart search off": {Enabled: true, SmartSearchUsable: false, MinScore: 0.9, MaxCandidates: 5},
	} {
		t.Run(name, func(t *testing.T) {
			f := seedClipLibrary(t)
			engine := clipEngine(f.database, f.idx, func() ClipLineageConfig { return cfg })
			if edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child)); err != nil || len(edges) != 0 {
				t.Fatalf("ResolveAndCommit: %d edges, err %v; want none", len(edges), err)
			}
			if n, err := engine.ProposeClipLineage(ctx, f.child.ID); err != nil || n != 0 {
				t.Fatalf("ProposeClipLineage: %d, err %v; want none", n, err)
			}
			if f.idx.calls != 0 {
				t.Errorf("index scored %d times with the feature off", f.idx.calls)
			}
		})
	}
}

// A node another resolver already linked is never scored: the CLIP pass
// runs only for nodes still UNLINKED after Tiers 1-3.
func TestClipLineageSkipsLinkedNodes(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	engine := NewEngine(f.database, nil, fixedCandidateResolver{Candidate{
		ParentID: f.later.ID, ChildID: f.child.ID, Rel: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
		Resolver: "r1", Evidence: map[string]any{},
	}})
	engine.SetClipResolver(NewClipSimilarityResolver(f.idx, clipOn))
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.Resolver == ClipSimilarityResolverName {
			t.Fatalf("CLIP proposed %+v for a node Tier 1 already linked", e)
		}
	}
	if f.idx.calls != 0 {
		t.Errorf("index scored %d times for a linked node", f.idx.calls)
	}
}

// maxCandidates caps the proposals at the best k.
func TestClipLineageMaxCandidates(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	loc := seedLocation(t, f.database)
	before := time.Date(2026, 5, 1, 11, 0, 0, 0, time.UTC)
	for i, score := range []float64{0.91, 0.93, 0.95} {
		m := seedNode(t, f.database, loc, nodeFixture{Path: "/masters/extra" + strconv.Itoa(i) + ".ARW", FileName: "extra.ARW", FileExt: "ARW", CapturedAt: &before})
		f.idx.set(f.child.ID, m.ID, score, 0, 0)
	}
	engine := clipEngine(f.database, f.idx, func() ClipLineageConfig {
		c := clipOn()
		c.MaxCandidates = 2
		return c
	})
	edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(f.child))
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 2 {
		t.Fatalf("got %d edges, want maxCandidates = 2", len(edges))
	}
	for _, e := range edges {
		if e.ReviewState != "NEEDS_REVIEW" {
			t.Errorf("edge %d is %s, want NEEDS_REVIEW", e.ID, e.ReviewState)
		}
	}
}

// Even a perfect score with every bonus stays below auto-accept.
func TestClipConfidenceCappedBelowAutoAccept(t *testing.T) {
	ph := int64(0x0f0f)
	child := Node{CameraModel: "FX3", PHash: &ph}
	parent := ClipCandidate{CameraModel: "FX3", PHash: &ph, DurationSec: 60}
	conf, ev := clipConfidence(ClipMatch{Score: 1}, child, ClipChild{DurationSec: 60}, parent, 0.5)
	if conf != ClipLineageMaxConfidence || conf >= AutoAcceptThresholdForTier(3) {
		t.Errorf("confidence = %v, want the cap %v", conf, ClipLineageMaxConfidence)
	}
	for _, k := range []string{"score", "frameMs", "cand_frameMs", "camera_model", "hamming_distance", "duration_ratio"} {
		if _, ok := ev[k]; !ok {
			t.Errorf("evidence lacks %q: %v", k, ev)
		}
	}
	if conf, _ := clipConfidence(ClipMatch{Score: 0.9}, Node{}, ClipChild{}, ClipCandidate{}, 0.9); conf != NeedsReviewFloor {
		t.Errorf("score at minScore with no bonus = %v, want %v", conf, NeedsReviewFloor)
	}
}

// TestClipLineageSyntheticEvaluation runs the resolver over a small
// synthetic library -- cosines typical of CLIP ViT-B-32 image-to-image
// scores -- and logs what it proposes at the default minScore (go test -v).
func TestClipLineageSyntheticEvaluation(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	idx := newFakeClipIndex(t, database)
	day := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	at := func(h int) *time.Time { v := day.Add(time.Duration(h) * time.Hour); return &v }

	masters := map[string]sqlcgen.MediaNode{}
	for i, name := range []string{"C0001.MXF", "C0002.MXF", "C0003.MXF", "DSC0100.ARW", "DSC0101.ARW"} {
		masters[name] = seedNode(t, database, loc, nodeFixture{Path: "/masters/" + name, FileName: name, FileExt: name[len(name)-3:], CapturedAt: at(i), CameraModel: "FX3"})
	}
	setDuration(t, database, masters["C0001.MXF"].ID, 120)
	setDuration(t, database, masters["C0002.MXF"].ID, 45)
	setDuration(t, database, masters["C0003.MXF"].ID, 300)

	type export struct {
		name   string
		dur    float64
		scores map[string]float64
	}
	exports := []export{
		// Re-encoded and renamed whole clip: near-identical frames.
		{"wedding_final.mp4", 118, map[string]float64{"C0001.MXF": 0.97, "C0002.MXF": 0.81, "C0003.MXF": 0.84}},
		// Graded cut-down of C0003.
		{"teaser 4k.mov", 40, map[string]float64{"C0003.MXF": 0.93, "C0001.MXF": 0.86, "C0002.MXF": 0.88}},
		// Social still from a RAW, heavily cropped.
		{"insta_post.jpg", 0, map[string]float64{"DSC0101.ARW": 0.91, "DSC0100.ARW": 0.89}},
		// Unrelated stock footage: nothing reaches minScore.
		{"stock_ocean.mp4", 20, map[string]float64{"C0001.MXF": 0.62, "C0003.MXF": 0.58}},
	}
	engine := clipEngine(database, idx, func() ClipLineageConfig {
		return ClipLineageConfig{Enabled: true, SmartSearchUsable: true, MinScore: float64(DefaultClipLineageMinScorePercent) / 100, MaxCandidates: DefaultClipLineageMaxCandidates}
	})
	proposed := map[string][]string{}
	for _, ex := range exports {
		n := seedNode(t, database, loc, nodeFixture{Path: "/exports/" + ex.name, FileName: ex.name, FileExt: ex.name[len(ex.name)-3:], CapturedAt: at(8)})
		if ex.dur > 0 {
			setDuration(t, database, n.ID, ex.dur)
		}
		for m, s := range ex.scores {
			idx.set(n.ID, masters[m].ID, s, 1000, 2000)
		}
		edges, _, err := engine.ResolveAndCommit(ctx, asGraphNode(n))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range edges {
			for name, m := range masters {
				if m.ID == e.SourceNodeID {
					proposed[ex.name] = append(proposed[ex.name], name)
					t.Logf("%s <- %s %s conf %.2f %s", ex.name, name, e.RelationshipType, e.Confidence, e.ReviewState)
				}
			}
			if e.ReviewState != "NEEDS_REVIEW" {
				t.Errorf("%s: edge is %s", ex.name, e.ReviewState)
			}
		}
	}
	want := map[string][]string{
		"wedding_final.mp4": {"C0001.MXF"},
		"teaser 4k.mov":     {"C0003.MXF"}, // C0002 (0.88) is below minScore and too short anyway
		"insta_post.jpg":    {"DSC0101.ARW"},
	}
	for name, w := range want {
		if got := proposed[name]; len(got) != len(w) || got[0] != w[0] {
			t.Errorf("%s: proposed %v, want %v", name, got, w)
		}
	}
	if got := proposed["stock_ocean.mp4"]; len(got) != 0 {
		t.Errorf("stock_ocean.mp4: proposed %v, want none", got)
	}
}

// A CLIP proposal in review must not hide its export from the reverse
// pass: when the real master arrives later, its deterministic match still
// links the export.
func TestClipProposalDoesNotBlockReverseLineage(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	idx := newFakeClipIndex(t, database)
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	before := at.Add(-time.Hour)
	child := seedNode(t, database, loc, nodeFixture{Path: "/exports/graded.mp4", FileName: "graded.mp4", FileExt: "mp4", CapturedAt: &at, OriginalDocumentID: "xmp.did:real"})
	lookalike := seedNode(t, database, loc, nodeFixture{Path: "/masters/B001.mxf", FileName: "B001.mxf", FileExt: "mxf", CapturedAt: &before})
	idx.set(child.ID, lookalike.ID, 0.95, 0, 0)
	engine := clipEngine(database, idx, clipOn)
	if _, created, err := engine.ResolveAndCommit(ctx, asGraphNode(child)); err != nil || created != 1 {
		t.Fatalf("CLIP proposal: created %d, err %v", created, err)
	}

	master := seedNode(t, database, loc, nodeFixture{Path: "/masters/real.mxf", FileName: "real.mxf", FileExt: "mxf", CapturedAt: &before, DocumentID: "xmp.did:real"})
	n, err := engine.ResolveDependents(ctx, asGraphNode(master), nil)
	if err != nil || n != 1 {
		t.Fatalf("ResolveDependents: created %d, err %v; want the XMP match", n, err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GraphStatus != "LINKED" {
		t.Errorf("child graph_status = %s, want LINKED by the real master", got.GraphStatus)
	}
}

// The reference-based reverse lookup (ListUnlinkedNodesByReferenceBaseName)
// treats a NEEDS_REVIEW node whose only open edges are CLIP proposals as
// unlinked, like its original_document_id twin above; once the node carries
// any other open edge it drops out.
func TestClipProposalDoesNotHideNodeFromReferenceLookup(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	idx := newFakeClipIndex(t, database)
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	before := at.Add(-time.Hour)
	child := seedNode(t, database, loc, nodeFixture{Path: "/exports/graded.mp4", FileName: "graded.mp4", FileExt: "mp4", CapturedAt: &at})
	lookalike := seedNode(t, database, loc, nodeFixture{Path: "/masters/B001.mxf", FileName: "B001.mxf", FileExt: "mxf", CapturedAt: &before})
	idx.set(child.ID, lookalike.ID, 0.95, 0, 0)
	engine := clipEngine(database, idx, clipOn)
	if _, created, err := engine.ResolveAndCommit(ctx, asGraphNode(child)); err != nil || created != 1 {
		t.Fatalf("CLIP proposal: created %d, err %v", created, err)
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeReference(ctx, sqlcgen.InsertNodeReferenceParams{
			NodeID: child.ID, RefBaseName: "real.mxf", RawReference: "/masters/real.mxf", Role: "media",
		})
	}); err != nil {
		t.Fatalf("seed reference: %v", err)
	}
	lookup := func() []int64 {
		t.Helper()
		rows, err := database.Reader.ListUnlinkedNodesByReferenceBaseName(ctx, sqlcgen.ListUnlinkedNodesByReferenceBaseNameParams{
			RefBaseName: "real.mxf", Limit: ReferenceCandidateCap,
		})
		if err != nil {
			t.Fatalf("ListUnlinkedNodesByReferenceBaseName: %v", err)
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		return ids
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GraphStatus != "NEEDS_REVIEW" {
		t.Fatalf("child graph_status = %s, want NEEDS_REVIEW after the CLIP proposal", got.GraphStatus)
	}
	if ids := lookup(); len(ids) != 1 || ids[0] != child.ID {
		t.Fatalf("reference lookup = %v, want [%d]: a CLIP-only NEEDS_REVIEW node must stay visible", ids, child.ID)
	}

	// A deterministic match (here a filename-stem edge from another master)
	// is not a CLIP proposal: the node is no longer open to the reverse pass.
	other := seedNode(t, database, loc, nodeFixture{Path: "/masters/graded.mxf", FileName: "graded.mxf", FileExt: "mxf", CapturedAt: &before})
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID: other.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.7, ReviewState: "NEEDS_REVIEW", Resolver: "filename_stem", Tier: 2, EvidenceJson: "{}",
		})
		return err
	}); err != nil {
		t.Fatalf("seed non-CLIP edge: %v", err)
	}
	if ids := lookup(); len(ids) != 0 {
		t.Fatalf("reference lookup = %v, want none once a non-CLIP edge is open", ids)
	}
}

// ListClipLineageMasters only lists masters with stored CLIP frames, so an
// unembedded master never crosses the wire just to be dropped in Go.
func TestClipLineageMastersNeedStoredFrames(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	bare := seedNode(t, f.database, seedLocation(t, f.database), nodeFixture{Path: "/masters/A009.mxf", FileName: "A009.mxf", FileExt: "mxf"})
	rows, err := f.database.Reader.ListClipLineageMasters(ctx, sqlcgen.ListClipLineageMastersParams{
		ChildID: f.child.ID, ChildUnix: sql.NullInt64{Int64: f.child.CapturedAtUnix.Int64, Valid: true},
		ChildDuration: 60, Limit: ClipMasterCandidateCap,
	})
	if err != nil {
		t.Fatalf("ListClipLineageMasters: %v", err)
	}
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.ID == bare.ID {
			t.Errorf("master %d without stored frames was listed", bare.ID)
		}
	}
	if len(ids) != 1 || ids[0] != f.inWindow.ID {
		t.Errorf("masters = %v, want only the in-window master %d", ids, f.inWindow.ID)
	}
}

func TestClipLineageSkipsXMPInMasterArchive(t *testing.T) {
	ctx := context.Background()
	f := seedClipLibrary(t)
	dir := t.TempDir()
	tier3, err := f.database.InTxResult(ctx, func(q *sqlcgen.Queries) (int64, error) {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: dir, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return loc.ID, err
	})
	if err != nil {
		t.Fatal(err)
	}
	xmp := seedNode(t, f.database, tier3, nodeFixture{Path: filepath.Join(dir, "A001.XMP"), FileName: "A001.XMP", FileExt: "mxf"})
	f.idx.set(f.child.ID, xmp.ID, 0.99, 0, 0)

	engine := clipEngine(f.database, f.idx, clipOn)
	edges, _, err := engine.ResolveAndCommit(ctx, ToNode(f.child))
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].SourceNodeID != f.inWindow.ID {
		t.Fatalf("edges = %+v, want only a proposal from media node %d", edges, f.inWindow.ID)
	}
}
