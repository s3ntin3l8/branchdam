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

func sightedTrack(p int, ms ...int64) faces.Track {
	t := faceTrack(p)
	for _, m := range ms {
		t.Sightings = append(t.Sightings, faces.Sighting{Ms: m, Box: t.BestBox, Score: 0.9})
	}
	return t
}

// get_asset faces and search_assets personMatch carry the sampled times and
// the sample step for a scanned clip, and omit both for an appearance with no
// frame rows or a hidden person.
func TestMCPFaceSightings(t *testing.T) {
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	_, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var scanned, legacy int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		ids := make([]int64, 2)
		for i := range ids {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-00000000000%d", i+1), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/s%d.mov", i), FileName: fmt.Sprintf("s%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[i] = n.ID
		}
		scanned, legacy = ids[0], ids[1]
		// The same person twice in the scanned clip (5 s, 15 s and 15 s, 45 s):
		// the merged list has each time once. The legacy clip has no frame rows.
		if _, _, err := new(faces.Worker).RescanTx(ctx, q, scanned, []faces.Track{sightedTrack(1, 5000, 15000), sightedTrack(1, 15000, 45000)}, "buffalo_l", 0.6); err != nil {
			return err
		}
		if _, _, err := new(faces.Worker).RescanTx(ctx, q, legacy, []faces.Track{faceTrack(1)}, "buffalo_l", 0.6); err != nil {
			return err
		}
		return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
			NodeID: scanned, State: "DONE", Model: "buffalo_l", Stamp: "s", Sampling: "2:10:20", Frames: 6, SampleStepMs: 10000,
		})
	}))

	clusters := getJSON[struct {
		Clusters []faceClusterDTO `json:"clusters"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=1", bobCookie, nil))
	require.Len(t, clusters.Clusters, 1)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", clusters.Clusters[0].ID), bobCookie, []byte(`{"name":"Anna"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	session := dialMCP(t, handler, readToken)
	getFaces := func(id int64) []map[string]any {
		res := callMCP(t, session, "get_asset", map[string]any{"id": id})
		require.False(t, res.IsError, "get_asset: %s", mcpText(res))
		return structuredSlice(t, res, "faces")
	}

	got := getFaces(scanned)
	require.Len(t, got, 2)
	assert.Equal(t, []any{float64(5000), float64(15000)}, got[0]["seenMs"])
	assert.Equal(t, []any{float64(15000), float64(45000)}, got[1]["seenMs"])
	assert.Equal(t, float64(10000), got[0]["sampleStepMs"])
	legacyFaces := getFaces(legacy)
	require.Len(t, legacyFaces, 1)
	assert.NotContains(t, legacyFaces[0], "seenMs")
	assert.NotContains(t, legacyFaces[0], "sampleStepMs")

	res := callMCP(t, session, "search_assets", map[string]any{"person": "Anna"})
	require.False(t, res.IsError, "search_assets: %s", mcpText(res))
	byID := map[float64]map[string]any{}
	for _, a := range structuredSlice(t, res, "assets") {
		byID[a["id"].(float64)] = a["personMatch"].(map[string]any)
	}
	require.Len(t, byID, 2)
	assert.Equal(t, []any{float64(5000), float64(15000), float64(45000)}, byID[float64(scanned)]["seenMs"])
	assert.Equal(t, float64(10000), byID[float64(scanned)]["sampleStepMs"])
	assert.NotContains(t, byID[float64(legacy)], "seenMs")
	assert.NotContains(t, byID[float64(legacy)], "sampleStepMs")

	// A hidden person keeps no seenMs on the asset, and no personMatch.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: clusters.Clusters[0].ID, Hidden: 1})
		return err
	}))
	for _, f := range getFaces(scanned) {
		assert.NotContains(t, f, "seenMs")
		assert.NotContains(t, f, "sampleStepMs")
	}
	hidden := callMCP(t, session, "search_assets", map[string]any{"person": "Anna"})
	for _, a := range structuredSlice(t, hidden, "assets") {
		assert.NotContains(t, a, "personMatch")
	}
}
