package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

func boxedTrack(sightings ...faces.Sighting) faces.Track {
	t := faceTrack(1)
	t.Sightings = sightings
	return t
}

// get_asset's faceBoxes adds seenBoxes, index-aligned with seenMs, and
// nothing else changes: not the default output, the REST route or a hidden
// person's entry.
func TestMCPFaceBoxes(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	_, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	low := faces.NormBox{X1: 0.6, Y1: 0.6, X2: 0.7, Y2: 0.8}
	var clip, legacy int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, id := range []*int64{&clip, &legacy} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-00000000001%d", i), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/b%d.mov", i), FileName: fmt.Sprintf("b%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			*id = n.ID
		}
		// One person twice in the clip; both appearances have a box at 15 s,
		// the second one's scoring higher.
		if _, _, err := new(faces.Worker).RescanTx(ctx, q, clip, []faces.Track{
			boxedTrack(
				faces.Sighting{Ms: 5000, Box: faces.NormBox{X1: 0.12345, Y1: 0.1, X2: 0.33333, Y2: 0.98765}, Score: 0.8},
				faces.Sighting{Ms: 15000, Box: low, Score: 0.75}),
			boxedTrack(
				faces.Sighting{Ms: 15000, Box: faces.NormBox{X1: 0.2, Y1: 0.2, X2: 0.4, Y2: 0.5}, Score: 0.95},
				faces.Sighting{Ms: 45000, Box: faces.NormBox{X1: 0, Y1: 0.3, X2: 0.25, Y2: 1}, Score: 0.7}),
		}, "buffalo_l", 0.6); err != nil {
			return err
		}
		_, _, err = new(faces.Worker).RescanTx(ctx, q, legacy, []faces.Track{faceTrack(1)}, "buffalo_l", 0.6)
		return err
	}))
	clusters := getJSON[struct {
		Clusters []faceClusterDTO `json:"clusters"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=1", bobCookie, nil))
	require.Len(t, clusters.Clusters, 1)
	cluster := clusters.Clusters[0].ID
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", cluster), bobCookie, []byte(`{"name":"Anna"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	session := dialMCP(t, handler, readToken)
	get := func(args map[string]any) map[string]any {
		t.Helper()
		res := callMCP(t, session, "get_asset", args)
		require.False(t, res.IsError, "get_asset: %s", mcpText(res))
		return structuredMap(t, res)
	}
	getFaces := func(id int64, boxes bool) []map[string]any {
		t.Helper()
		args := map[string]any{"id": id}
		if boxes {
			args["faceBoxes"] = true
		}
		var out []map[string]any
		for _, f := range get(args)["faces"].([]any) {
			out = append(out, f.(map[string]any))
		}
		return out
	}

	got := getFaces(clip, true)
	require.Len(t, got, 2)
	assert.Equal(t, "Anna", got[0]["name"])
	assert.Equal(t, []any{5000., 15000.}, got[0]["seenMs"])
	assert.Equal(t, []any{15000., 45000.}, got[1]["seenMs"])
	// At 15 s both entries carry the one higher-scoring box.
	shared := []any{0.2, 0.2, 0.4, 0.5}
	assert.Equal(t, []any{[]any{0.123, 0.1, 0.333, 0.988}, shared}, got[0]["seenBoxes"])
	assert.Equal(t, []any{shared, []any{0., 0.3, 0.25, 1.}}, got[1]["seenBoxes"])
	for _, f := range got {
		boxes := f["seenBoxes"].([]any)
		require.Len(t, boxes, len(f["seenMs"].([]any)))
		for _, raw := range boxes {
			b := raw.([]any)
			require.Len(t, b, 4)
			for _, v := range b {
				assert.GreaterOrEqual(t, v.(float64), 0.)
				assert.LessOrEqual(t, v.(float64), 1.)
			}
			assert.Less(t, b[0].(float64), b[2].(float64))
			assert.Less(t, b[1].(float64), b[3].(float64))
		}
	}

	// The default call differs only by seenBoxes.
	plain := getFaces(clip, false)
	for i := range got {
		assert.NotContains(t, plain[i], "seenBoxes")
		delete(got[i], "seenBoxes")
	}
	assert.Equal(t, plain, got)

	// Not yet rescanned: neither field.
	old := getFaces(legacy, true)
	require.Len(t, old, 1)
	assert.NotContains(t, old[0], "seenMs")
	assert.NotContains(t, old[0], "seenBoxes")

	assert.NotContains(t, get(map[string]any{"id": clip, "include": []string{"tags"}, "faceBoxes": true}), "faces")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/faces", clip), bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "seenMs")
	assert.NotContains(t, rr.Body.String(), "seenBoxes")

	// A hidden person keeps neither.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: cluster, Hidden: 1})
		return err
	}))
	hidden := getFaces(clip, true)
	require.Len(t, hidden, 2)
	for _, f := range hidden {
		assert.NotContains(t, f, "seenMs")
		assert.NotContains(t, f, "seenBoxes")
	}
}

// A proposal still in review may be someone else: it neither lends its box to
// the person nor takes theirs.
func TestMCPFacesReviewProposalKeepsItsBox(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	var ids []int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198eeee-0000-7000-8000-000000000020", StorageLocationID: loc.ID, FilePath: "/archive/r.mov",
			FileName: "r.mov", FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, ids, err = new(faces.Worker).RescanTx(ctx, q, n.ID, []faces.Track{
			boxedTrack(faces.Sighting{Ms: 1000, Box: faces.NormBox{X1: 0.1, Y1: 0.1, X2: 0.2, Y2: 0.2}, Score: 0.7}),
			boxedTrack(faces.Sighting{Ms: 1000, Box: faces.NormBox{X1: 0.5, Y1: 0.5, X2: 0.6, Y2: 0.6}, Score: 0.9}),
		}, "buffalo_l", 0.6)
		return err
	}))
	require.Len(t, ids, 2)
	out, err := srv.mcpFaces(ctx, []assetFaceDTO{
		{ID: ids[0], ClusterID: 7, State: "ASSIGNED", SeenMs: []int64{1000}},
		{ID: ids[1], ClusterID: 7, State: "NEEDS_REVIEW", SeenMs: []int64{1000}},
	}, true)
	require.NoError(t, err)
	assert.Equal(t, [][4]float64{{0.1, 0.1, 0.2, 0.2}}, out[0].SeenBoxes)
	assert.Equal(t, [][4]float64{{0.5, 0.5, 0.6, 0.6}}, out[1].SeenBoxes)
}
