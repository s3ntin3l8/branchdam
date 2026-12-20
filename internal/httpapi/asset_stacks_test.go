package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

type stackRows struct {
	// counts is file name -> stackCount of the listed rows.
	counts map[string]int64
	names  []string
	total  int64
}

func (e *companionHTTPTestEnv) rows(t *testing.T, path string) stackRows {
	t.Helper()
	rr := e.get(t, path)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	out := stackRows{counts: map[string]int64{}, total: body.Total}
	for _, a := range body.Assets {
		out.counts[a.FileName] = a.StackCount
		out.names = append(out.names, a.FileName)
	}
	return out
}

func (e *companionHTTPTestEnv) edge(t *testing.T, parentID, childID int64, rel, state string) {
	t.Helper()
	require.NoError(t, e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parentID, TargetNodeID: childID, RelationshipType: rel,
			Confidence: 0.95, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: state,
		})
		return err
	}))
}

func TestAssetStacks(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	original := e.seedNode(t, "clip.mp4")
	edit := e.seedNode(t, "clip_edit.mp4")
	export := e.seedNode(t, "clip_export.jpg")
	e.link(t, original.ID, edit.ID, "DERIVED_FROM")
	e.link(t, original.ID, export.ID, "DERIVED_FROM")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"clip.mp4": 2}, got.counts)
	assert.Equal(t, int64(1), got.total)

	// A search that matches only a child lists it: its parent is not in
	// the result set.
	got = e.rows(t, "/api/v1/assets?q=clip_edit")
	assert.Equal(t, map[string]int64{"clip_edit.mp4": 0}, got.counts)
	assert.Equal(t, int64(1), got.total)

	// A grandchild is folded into the root.
	grandchild := e.seedNode(t, "clip_export_small.mp4")
	e.link(t, export.ID, grandchild.ID, "FINAL_EXPORT")
	got = e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"clip.mp4": 3}, got.counts)

	// The walk stays inside the result set: without the export, the
	// grandchild is its own row and is not counted under the original.
	got = e.rows(t, "/api/v1/assets?mediaType=video")
	assert.Equal(t, map[string]int64{"clip.mp4": 1, "clip_export_small.mp4": 0}, got.counts)
	assert.Equal(t, int64(2), got.total)

	// A structured filter takes the other query path and folds the same way.
	got = e.rows(t, fmt.Sprintf("/api/v1/assets?storageLocationId=%d", e.locID))
	assert.Equal(t, map[string]int64{"clip.mp4": 3}, got.counts)
	assert.Equal(t, int64(1), got.total)

	got = e.rows(t, "/api/v1/assets?stack=false")
	assert.Len(t, got.names, 4)
	assert.Equal(t, int64(4), got.total)
	assert.Equal(t, int64(0), got.counts["clip.mp4"])

	stack := e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack", original.ID))
	assert.ElementsMatch(t, []string{"clip_edit.mp4", "clip_export.jpg", "clip_export_small.mp4"}, stack.names)
	stack = e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack?mediaType=video", original.ID))
	assert.Equal(t, []string{"clip_edit.mp4"}, stack.names)
	stack = e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack?storageLocationId=%d", export.ID, e.locID))
	assert.Equal(t, []string{"clip_export_small.mp4"}, stack.names)
	assert.Equal(t, http.StatusNotFound, e.get(t, "/api/v1/assets/999999/stack").Code)

	// Groups count the same rows the list shows.
	rr := e.get(t, "/api/v1/assets/groups?groupBy=camera")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"count":1`)

	// An export covers every file, stacked or not.
	rr = e.get(t, "/api/v1/export/metadata.csv")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "clip_export_small.mp4")
}

func TestAssetStacks_UnacceptedEdgesAndCompanionsDoNotFold(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	original := e.seedNode(t, "a.mp4")
	review := e.seedNode(t, "a_review.mp4")
	rejected := e.seedNode(t, "a_rejected.mp4")
	proxy := e.seedNode(t, "a.lrf")
	e.edge(t, original.ID, review.ID, "DERIVED_FROM", "NEEDS_REVIEW")
	e.edge(t, original.ID, rejected.ID, "DERIVED_FROM", "NEEDS_REVIEW")
	edges, err := e.db.Reader.ListEdgesByTarget(context.Background(), rejected.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	rr := e.post(t, fmt.Sprintf("/api/v1/edges/%d/reject", edges[0].ID), map[string]any{})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	e.edge(t, original.ID, proxy.ID, "PROXY_OF", "AUTO_ACCEPTED")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"a.mp4": 0, "a_review.mp4": 0, "a_rejected.mp4": 0}, got.counts)

	// A listed companion is not a version.
	got = e.rows(t, "/api/v1/assets?includeCompanions=true")
	assert.Equal(t, map[string]int64{"a.mp4": 0, "a_review.mp4": 0, "a_rejected.mp4": 0, "a.lrf": 0}, got.counts)

	for i, rel := range []string{"DUPLICATE_OF", "PROXY_OF"} {
		child := e.seedNode(t, fmt.Sprintf("v%d.mp4", i))
		e.edge(t, original.ID, child.ID, rel, "AUTO_ACCEPTED")
	}
	// A human-confirmed edge folds like an auto-accepted one.
	confirmed, err := e.db.Reader.ListEdgesByTarget(context.Background(), review.ID)
	require.NoError(t, err)
	rr = e.post(t, fmt.Sprintf("/api/v1/edges/%d/confirm", confirmed[0].ID), map[string]any{})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	got = e.rows(t, "/api/v1/assets")
	assert.Equal(t, int64(3), got.counts["a.mp4"])
	assert.Equal(t, int64(2), got.total)
}

func TestAssetStacks_CollectionsAndBulk(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	original := e.seedNode(t, "clip.mp4")
	child := e.seedNode(t, "clip_edit.mp4")
	e.link(t, original.ID, child.ID, "DERIVED_FROM")

	// stack is a view setting: a saved collection drops it either way.
	for i, stack := range []bool{false, true} {
		rr := e.post(t, "/api/v1/collections", map[string]any{
			"name": fmt.Sprintf("c%d", i), "query": map[string]any{"q": "clip", "stack": stack},
		})
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var body collectionDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		assert.Equal(t, map[string]any{"q": "clip"}, body.Query)
	}

	// A filter-targeted bulk action covers the folded versions too.
	rr := e.post(t, "/api/v1/assets/bulk", map[string]any{
		"filter":     map[string]any{"q": "clip"},
		"operations": map[string]any{"addTags": []string{"keeper"}},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	got := e.rows(t, "/api/v1/assets?tag=keeper&stack=false")
	assert.ElementsMatch(t, []string{"clip.mp4", "clip_edit.mp4"}, got.names)
}

func TestAssetStacks_UnstackedMatchesStackedWithoutEdges(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	ctx := context.Background()

	n1 := e.seedNode(t, "alpha.jpg")
	n2 := e.seedNode(t, "beta.mp4")
	n3 := e.seedNode(t, "gamma.mov")
	n4 := e.seedNode(t, "delta_archived.jpg")

	// Enrich nodes with metadata, tags, fields, locations, and a collection,
	// with zero version edges.
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             n1.ID,
			CameraMake:     sql.NullString{String: "Sony", Valid: true},
			CameraModel:    sql.NullString{String: "A7IV", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: 1700000100, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             n2.ID,
			CameraMake:     sql.NullString{String: "DJI", Valid: true},
			CameraModel:    sql.NullString{String: "Mavic 3", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: 1700000200, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.UpdateMediaNodePromotedColumns(ctx, sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             n3.ID,
			CameraMake:     sql.NullString{String: "Sony", Valid: true},
			CameraModel:    sql.NullString{String: "FX3", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: 1700000300, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.ArchiveMediaNode(ctx, n4.ID); err != nil {
			return err
		}
		if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n1.ID, Field: "rating", Value: "5"}); err != nil {
			return err
		}
		if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n2.ID, Field: "label", Value: "keeper"}); err != nil {
			return err
		}
		if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
			NodeID: n1.ID, Lat: 38.7, Lon: -9.1, CountryCode: "PT", Country: "Portugal", City: "Lisbon", Source: "exif",
		}); err != nil {
			return err
		}
		for _, m := range []sqlcgen.InsertNodeMetadataParams{
			{NodeID: n1.ID, Source: "internal", Key: "quality:score", Value: "88"},
			{NodeID: n1.ID, Source: "internal", Key: "internal:conflict:DateTimeOriginal", Value: "mismatch"},
			{NodeID: n2.ID, Source: "ffprobe", Key: "duration_seconds", Value: "42"},
			{NodeID: n2.ID, Source: "ffprobe", Key: "ffprobe:hdr", Value: "hlg"},
			{NodeID: n2.ID, Source: "ffprobe", Key: "ffprobe:fps", Value: "23.976"},
			{NodeID: n2.ID, Source: "internal", Key: "DJISRT:MaxAltRel", Value: "120"},
		} {
			if err := q.InsertNodeMetadata(ctx, m); err != nil {
				return err
			}
		}
		return nil
	}))
	rr := e.post(t, "/api/v1/assets/bulk", map[string]any{
		"filter":     map[string]any{"q": "alpha"},
		"operations": map[string]any{"addTags": []string{"landscape"}},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = e.post(t, "/api/v1/assets/bulk", map[string]any{
		"filter":     map[string]any{"q": "beta"},
		"operations": map[string]any{"addTags": []string{"aerial"}},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	rr = e.post(t, "/api/v1/collections", map[string]any{
		"name":  "aerials",
		"query": map[string]any{"tag": "aerial"},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var col struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &col))

	filterSets := []string{
		"",
		"q=alpha",
		"q=" + n3.NodeUuid,
		"tag=landscape",
		"location=Lisbon",
		"mediaType=video",
		"minRating=4",
		"label=keeper",
		"undescribed=true",
		"minQuality=80",
		"minDuration=10&maxDuration=60",
		"minAltitude=50&maxAltitude=200",
		"hdr=hlg&fps=23.98",
		"hasMetadataConflicts=true",
		"capturedFrom=2023-11-14T22:15:00Z&capturedTo=2023-11-14T22:20:00Z",
		fmt.Sprintf("collection=%d", col.ID),
		// Filtered-path queries:
		fmt.Sprintf("storageLocationId=%d", e.locID),
		"cameraMake=Sony",
		"cameraModel=FX3",
		"graphStatus=UNLINKED",
		"lifecycleState=ACTIVE",
		"lifecycleState=ARCHIVED",
		// Sorts and groupBy:
		"sort=newest",
		"sort=name_asc",
		"sort=captured_desc",
		"sort=size_asc",
		"sort=camera_asc",
		"sort=quality",
		"groupBy=day",
		"groupBy=place",
		"groupBy=camera",
	}

	for _, qs := range filterSets {
		sep := "?"
		if qs != "" {
			sep = "?" + qs + "&"
		}
		unstacked := e.rows(t, "/api/v1/assets"+sep+"stack=false")
		stacked := e.rows(t, "/api/v1/assets"+sep+"stack=true")
		assert.Equal(t, stacked.names, unstacked.names, "rows mismatch for %q", qs)
		assert.Equal(t, stacked.total, unstacked.total, "total mismatch for %q", qs)

		// Also verify /api/v1/assets/groups (which exercises listAssetIDs) matches.
		if !strings.Contains(qs, "groupBy=") {
			gu := e.get(t, "/api/v1/assets/groups"+sep+"groupBy=camera&stack=false")
			gs := e.get(t, "/api/v1/assets/groups"+sep+"groupBy=camera&stack=true")
			require.Equal(t, http.StatusOK, gu.Code, gu.Body.String())
			require.Equal(t, http.StatusOK, gs.Code, gs.Body.String())
			assert.Equal(t, gs.Body.String(), gu.Body.String(), "groups mismatch for %q", qs)
		}
	}
}

func (e *companionHTTPTestEnv) capturedAt(t *testing.T, id, unix int64) {
	t.Helper()
	_, err := e.db.ExecInTx(context.Background(),
		`UPDATE media_nodes SET captured_at_unix = ? WHERE id = ?`, unix, id)
	require.NoError(t, err)
}

const rawPairBase = int64(1_700_000_000)

func TestAssetStacks_RawJPEGPairCoverIsTheJPEG(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	dng := e.seedNode(t, "IMG_1.dng")
	jpg := e.seedNode(t, "IMG_1.jpg")
	e.capturedAt(t, dng.ID, rawPairBase)
	e.capturedAt(t, jpg.ID, rawPairBase+1)
	e.link(t, dng.ID, jpg.ID, "DERIVED_FROM")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"IMG_1.jpg": 1}, got.counts)
	assert.Equal(t, int64(1), got.total)
	stack := e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack", jpg.ID))
	assert.Equal(t, []string{"IMG_1.dng"}, stack.names)

	// A filter matching only the RAW lists the RAW alone.
	got = e.rows(t, "/api/v1/assets?q=IMG_1.dng")
	assert.Equal(t, map[string]int64{"IMG_1.dng": 0}, got.counts)

	got = e.rows(t, "/api/v1/assets?stack=false")
	assert.Len(t, got.names, 2)
}

func TestAssetStacks_RawJPEGPairTooFarApartKeepsRawAsRow(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	dng := e.seedNode(t, "IMG_2.dng")
	jpg := e.seedNode(t, "IMG_2.jpg")
	e.capturedAt(t, dng.ID, rawPairBase)
	e.capturedAt(t, jpg.ID, rawPairBase+10)
	e.link(t, dng.ID, jpg.ID, "DERIVED_FROM")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"IMG_2.dng": 1}, got.counts)
}

func TestAssetStacks_RawJPEGPairWithLaterExport(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	dng := e.seedNode(t, "IMG_3.dng")
	pair := e.seedNode(t, "IMG_3.jpg")
	export := e.seedNode(t, "IMG_3-edit.jpg")
	e.capturedAt(t, dng.ID, rawPairBase)
	e.capturedAt(t, pair.ID, rawPairBase)
	e.capturedAt(t, export.ID, rawPairBase)
	e.link(t, dng.ID, pair.ID, "DERIVED_FROM")
	e.link(t, dng.ID, export.ID, "FINAL_EXPORT")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"IMG_3.jpg": 2}, got.counts)
	stack := e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack", pair.ID))
	assert.ElementsMatch(t, []string{"IMG_3.dng", "IMG_3-edit.jpg"}, stack.names)
}

func TestAssetStacks_RawJPEGPairCycleTerminates(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	// The pair edge DNG -> JPEG flips to JPEG -> DNG in the view; the extra
	// JPEG -> DNG edge collapses into it, so this alone is no loop.
	dng := e.seedNode(t, "IMG_4.dng")
	jpg := e.seedNode(t, "IMG_4.jpg")
	e.capturedAt(t, dng.ID, rawPairBase)
	e.capturedAt(t, jpg.ID, rawPairBase)
	e.link(t, dng.ID, jpg.ID, "DERIVED_FROM")
	e.link(t, jpg.ID, dng.ID, "DERIVED_FROM")

	// A real loop that survives the view: root -> a -> b -> a.
	root := e.seedNode(t, "loop-root.png")
	a := e.seedNode(t, "loop-a.png")
	b := e.seedNode(t, "loop-b.png")
	e.link(t, root.ID, a.ID, "DERIVED_FROM")
	e.link(t, a.ID, b.ID, "DERIVED_FROM")
	e.link(t, b.ID, a.ID, "DERIVED_FROM")

	got := e.rows(t, "/api/v1/assets")
	assert.Equal(t, map[string]int64{"IMG_4.jpg": 1, "loop-root.png": 2}, got.counts)
	assert.Equal(t, int64(2), got.total)

	stack := e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack", jpg.ID))
	assert.Equal(t, []string{"IMG_4.dng"}, stack.names)
	stack = e.rows(t, fmt.Sprintf("/api/v1/assets/%d/stack", root.ID))
	assert.ElementsMatch(t, []string{"loop-a.png", "loop-b.png"}, stack.names)
}
