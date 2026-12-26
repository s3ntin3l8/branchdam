package graph

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// panoLookup is a fake Lookup over an in-memory node list.
type panoLookup struct {
	nodes   []Node
	parents map[int64][]Node // child id -> DERIVED_FROM parents
}

func (l *panoLookup) ByOriginalDocumentID(context.Context, string) ([]Node, error) { return nil, nil }
func (l *panoLookup) ByPath(context.Context, string) (*Node, error)                { return nil, nil }
func (l *panoLookup) ByPreviousPath(context.Context, string) ([]Node, error)       { return nil, nil }
func (l *panoLookup) ByFileName(context.Context, string) ([]Node, error)           { return nil, nil }
func (l *panoLookup) IsPublishedCopy(context.Context, int64) (bool, error)         { return false, nil }
func (l *panoLookup) DerivedParents(_ context.Context, id int64) ([]Node, error) {
	return l.parents[id], nil
}
func (l *panoLookup) ByFilenameStem(_ context.Context, stem string) ([]Node, error) {
	var out []Node
	for _, n := range l.nodes {
		if n.FilenameStem == stem {
			out = append(out, n)
		}
	}
	return out, nil
}
func (l *panoLookup) BySpatialTemporal(_ context.Context, serial, model string, at time.Time, window time.Duration, exclude int64) ([]Node, error) {
	var out []Node
	for _, n := range l.nodes {
		if n.ID == exclude || n.CapturedAt == nil {
			continue
		}
		if d := n.CapturedAt.Sub(at); d < -window || d > window {
			continue
		}
		if (serial != "" && n.CameraSerial == serial) || (model != "" && n.CameraModel == model && (n.CameraSerial == "" || serial == "")) {
			out = append(out, n)
		}
	}
	return out, nil
}

var panoT0 = time.Date(2026, 8, 24, 17, 5, 3, 0, time.UTC)

func panoNode(id int64, dir, name string, offset time.Duration) Node {
	t := panoT0.Add(offset)
	stem := name[:len(name)-len(filepath.Ext(name))]
	return Node{
		ID: id, StorageLocationID: 1,
		FilePath: filepath.Join(dir, name), FileName: name, FileExt: filepath.Ext(name)[1:],
		FilenameStem: lowerASCII(stem), CameraSerial: "SN1", CameraModel: "FC3582", CapturedAt: &t,
	}
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func panoParentIDs(cands []Candidate) []int64 {
	var ids []int64
	for _, c := range cands {
		ids = append(ids, c.ParentID)
	}
	return ids
}

func TestPanoramaFrames_ByEdgeAnchor(t *testing.T) {
	f7 := panoNode(7, "/s", "DJI_0007_D.JPG", -4*time.Second)
	f8 := panoNode(8, "/s", "DJI_0008_D.JPG", 0)
	f9 := panoNode(9, "/s", "DJI_0009_D.JPG", 4*time.Second)
	pano := panoNode(20, "/s", "DJI_0008_D_PANORAMA.tiff", 0)
	l := &panoLookup{nodes: []Node{f7, f8, f9, pano}, parents: map[int64][]Node{20: {f8}}}

	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{7, 9}, panoParentIDs(cands))
	for _, c := range cands {
		assert.Equal(t, 0.80, c.Confidence)
		assert.Equal(t, "DERIVED_FROM", c.Rel)
		assert.Equal(t, 3, c.Tier)
		assert.Less(t, c.Confidence, AutoAcceptThresholdForTier(3))
		assert.Equal(t, "panorama_frames", c.Evidence["match"])
		assert.Equal(t, int64(8), c.Evidence["anchor_node_id"])
		assert.Equal(t, 4.0, c.Evidence["capture_delta_seconds"])
		assert.Equal(t, 3, c.Evidence["run_length"])
	}
	byParent := map[int64]int{}
	for _, c := range cands {
		byParent[c.ParentID] = c.Evidence["sequence_index"].(int)
	}
	assert.Equal(t, map[int64]int{7: 0, 9: 2}, byParent)
}

func TestPanoramaFrames_ByNameAnchor(t *testing.T) {
	f7 := panoNode(7, "/s", "DJI_0007_D.JPG", -4*time.Second)
	f8 := panoNode(8, "/s", "DJI_0008_D.JPG", 0)
	f9 := panoNode(9, "/s", "DJI_0009_D.JPG", 4*time.Second)
	pano := panoNode(20, "/s", "DJI_0008_D_PANORAMA.tiff", 0)
	l := &panoLookup{nodes: []Node{f7, f8, f9, pano}}

	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{7, 9}, panoParentIDs(cands))

	// An ambiguous stem (two live matches) gives no anchor.
	dup := panoNode(30, "/other", "DJI_0008_D.JPG", 0)
	l.nodes = append(l.nodes, dup)
	cands, err = PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Empty(t, cands)
}

func TestPanoramaFrames_Exclusions(t *testing.T) {
	f8 := panoNode(8, "/s", "DJI_0008_D.JPG", 0)
	f9 := panoNode(9, "/s", "DJI_0009_D.JPG", 4*time.Second)
	far := panoNode(10, "/s", "DJI_0010_D.JPG", 4*time.Second+40*time.Second)
	otherSerial := panoNode(11, "/s", "DJI_0011_D.JPG", 1*time.Second)
	otherSerial.CameraSerial = "SN2"
	otherDir := panoNode(12, "/elsewhere", "DJI_0012_D.JPG", 2*time.Second)
	otherPano := panoNode(13, "/s", "DJI_0013_D-Pano.jpg", 3*time.Second)
	video := panoNode(14, "/s", "DJI_0014_D.MP4", 2*time.Second)
	xmp := panoNode(15, "/s", "DJI_0015_D.XMP", 2*time.Second)
	xmp.FileExt = "jpg" // stale extension
	pano := panoNode(20, "/s", "DJI_0008_D_PANORAMA.tiff", 0)
	l := &panoLookup{
		nodes:   []Node{f8, f9, far, otherSerial, otherDir, otherPano, video, xmp, pano},
		parents: map[int64][]Node{20: {f8}},
	}
	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Equal(t, []int64{9}, panoParentIDs(cands))
}

func TestPanoramaFrames_ModelFallbackWhenASerialIsMissing(t *testing.T) {
	f8 := panoNode(8, "/s", "A_0008.JPG", 0)
	noSerial := panoNode(9, "/s", "A_0009.JPG", 3*time.Second)
	noSerial.CameraSerial = ""
	otherModel := panoNode(10, "/s", "A_0010.JPG", 3*time.Second)
	otherModel.CameraSerial = ""
	otherModel.CameraModel = "OTHER"
	pano := panoNode(20, "/s", "A_0008_panorama.tiff", 0)
	l := &panoLookup{nodes: []Node{f8, noSerial, otherModel, pano}, parents: map[int64][]Node{20: {f8}}}
	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Equal(t, []int64{9}, panoParentIDs(cands))
}

func TestPanoramaFrames_NoMarkerNoCandidates(t *testing.T) {
	f7 := panoNode(7, "/s", "DJI_0007_D.JPG", -4*time.Second)
	f8 := panoNode(8, "/s", "DJI_0008_D.JPG", 0)
	child := panoNode(20, "/s", "DJI_0008_D_edit.tiff", 0)
	l := &panoLookup{nodes: []Node{f7, f8, child}, parents: map[int64][]Node{20: {f8}}}
	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), child, l)
	require.NoError(t, err)
	assert.Empty(t, cands)
}

func TestPanoramaFrames_NoAnchorNoCandidates(t *testing.T) {
	f7 := panoNode(7, "/s", "DJI_0007_D.JPG", -4*time.Second)
	pano := panoNode(20, "/s", "Stitched_panorama.tiff", 0)
	l := &panoLookup{nodes: []Node{f7, pano}}
	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Empty(t, cands)
}

func TestPanoramaFrames_Markers(t *testing.T) {
	for name, want := range map[string]bool{
		"a_PANORAMA.tiff": true, "a-Pano.jpg": true, "a Panorama.jpg": true, "a_pano.png": true,
		"a_panorama_final.tiff": false, "panorama.jpg": false, "a.jpg": false,
		"a_panorama.arw": false, "a_panorama.mp4": false,
	} {
		ext := filepath.Ext(name)
		assert.Equal(t, want, IsPanoramaName(name, ext[1:]), name)
	}
}

func TestPanoramaFrames_RunBounds(t *testing.T) {
	// Twelve frames 15 s apart (a 165 s run) are all collected; the same
	// frames 16 s apart stop at the anchor.
	build := func(step time.Duration, n int) (*panoLookup, Node) {
		var nodes []Node
		for i := 0; i < n; i++ {
			nodes = append(nodes, panoNode(int64(100+i), "/s", fmt.Sprintf("S_%04d.JPG", i), time.Duration(i)*step))
		}
		anchor := nodes[0]
		pano := panoNode(20, "/s", "S_0000_pano.tiff", 0)
		return &panoLookup{nodes: append(nodes, pano), parents: map[int64][]Node{20: {anchor}}}, pano
	}
	l, pano := build(15*time.Second, 12)
	cands, err := PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Len(t, cands, 11)

	l, pano = build(16*time.Second, 12)
	cands, err = PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Empty(t, cands)

	// The span stops at 3 minutes: with 15 s steps that is the anchor and 12 more.
	l, pano = build(15*time.Second, 30)
	cands, err = PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Len(t, cands, 12)

	// The frame cap holds when the span would allow more (1 s steps, 60 frames).
	l, pano = build(time.Second, 60)
	cands, err = PanoramaFramesResolver{}.Resolve(context.Background(), pano, l)
	require.NoError(t, err)
	assert.Len(t, cands, panoramaFrameMaxRun-1)
}

func TestPanoramaFrames_EngineProposesForReviewAndKeepsRejected(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	base := panoT0
	at := func(d time.Duration) *time.Time { v := base.Add(d); return &v }
	mk := func(name, ext string, d time.Duration) sqlcgen.MediaNode {
		return seedNode(t, database, loc, nodeFixture{
			Path: "/shoot/" + name, FileName: name, FileExt: ext,
			CameraSerial: "SN1", CameraModel: "FC3582", CapturedAt: at(d),
		})
	}
	f7 := mk("DJI_0007_D.JPG", "JPG", -4*time.Second)
	f8 := mk("DJI_0008_D.JPG", "JPG", 0)
	f9 := mk("DJI_0009_D.JPG", "JPG", 4*time.Second)
	pano := mk("DJI_0008_D_PANORAMA.tiff", "tiff", 0)

	// The user already rejected the _0009 frame.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: f9.ID, TargetNodeID: pano.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.8, Tier: 3, Resolver: panoramaFramesResolver, EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{String: "u", Valid: true}, ReviewSource: sql.NullString{String: "human", Valid: true}})
		return err
	}))

	engine := NewEngine(database, nil, PanoramaFramesResolver{})
	_, _, err := engine.ResolveAndCommit(ctx, ToNode(pano))
	require.NoError(t, err)

	get := func(parent int64) sqlcgen.MediaEdge {
		e, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: parent, TargetNodeID: pano.ID, RelationshipType: "DERIVED_FROM",
		})
		require.NoError(t, err)
		return e
	}
	e7 := get(f7.ID)
	assert.Equal(t, "NEEDS_REVIEW", e7.ReviewState, "frame edges always wait for review")
	assert.Equal(t, 0.80, e7.Confidence)
	assert.Equal(t, panoramaFramesResolver, e7.Resolver)
	assert.EqualValues(t, 3, e7.Tier)
	assert.Equal(t, "REJECTED", get(f9.ID).ReviewState, "a rejected frame is never proposed again")

	// The named anchor is not this resolver's to propose.
	_, err = database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: f8.ID, TargetNodeID: pano.ID, RelationshipType: "DERIVED_FROM",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestPanoramaFrames_EngineRepeatedResolutionDoesNotGrow(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	mk := func(name, ext string, d time.Duration) sqlcgen.MediaNode {
		v := panoT0.Add(d)
		return seedNode(t, database, loc, nodeFixture{
			Path: "/shoot/" + name, FileName: name, FileExt: ext,
			CameraSerial: "SN1", CameraModel: "FC3582", CapturedAt: &v,
		})
	}
	// A 10 s stepped burst running 6 minutes back from the anchor.
	var anchor sqlcgen.MediaNode
	for i := 36; i >= 0; i-- {
		n := mk(fmt.Sprintf("DJI_%04d_D.JPG", 100-i), "JPG", -time.Duration(i)*10*time.Second)
		if i == 0 {
			anchor = n
		}
	}
	pano := mk("DJI_0100_D_PANORAMA.tiff", "tiff", 0)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID: anchor.ID, TargetNodeID: pano.ID, RelationshipType: "DERIVED_FROM",
			ReviewedBy: sql.NullString{String: "u", Valid: true}, ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))

	engine := NewEngine(database, nil, PanoramaFramesResolver{})
	count := func() int {
		edges, err := database.Reader.ListEdgesByTarget(ctx, pano.ID)
		require.NoError(t, err)
		return len(edges)
	}
	_, _, err := engine.ResolveAndCommit(ctx, ToNode(pano))
	require.NoError(t, err)
	first := count()
	require.Greater(t, first, 1)
	_, _, err = engine.ResolveAndCommit(ctx, ToNode(pano))
	require.NoError(t, err)
	assert.Equal(t, first, count(), "frame edges must not become anchors of the next resolution")
}
