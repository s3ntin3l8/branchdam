package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
