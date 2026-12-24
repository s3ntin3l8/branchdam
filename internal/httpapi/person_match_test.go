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

func TestPersonMatchOnAssetList(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	_, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var clipA, clipB int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		ids := make([]int64, 2)
		for i := range ids {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198dddd-0000-7000-8000-00000000000%d", i+1), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/p%d.mov", i), FileName: fmt.Sprintf("p%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[i] = n.ID
		}
		clipA, clipB = ids[0], ids[1]
		for _, id := range ids {
			if _, _, err := new(faces.Worker).RescanTx(ctx, q, id, []faces.Track{faceTrack(1)}, "buffalo_l", 0.6); err != nil {
				return err
			}
		}
		return nil
	}))

	clusters := getJSON[struct {
		Clusters []faceClusterDTO `json:"clusters"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=1", bobCookie, nil))
	require.Len(t, clusters.Clusters, 1)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", clusters.Clusters[0].ID), bobCookie, []byte(`{"name":"Anna"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	type listOut struct {
		Assets []map[string]any `json:"assets"`
	}
	byID := func(l listOut) map[float64]map[string]any {
		m := map[float64]map[string]any{}
		for _, a := range l.Assets {
			m[a["id"].(float64)] = a
		}
		return m
	}

	filtered := byID(getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?person=Anna", bobCookie, nil)))
	require.Len(t, filtered, 2)
	for _, id := range []int64{clipA, clipB} {
		match, ok := filtered[float64(id)]["personMatch"].(map[string]any)
		require.True(t, ok, "personMatch: %v", filtered[float64(id)])
		assert.Equal(t, map[string]any{"firstMs": float64(0), "lastMs": float64(10000), "bestFrameMs": float64(5000), "frames": float64(2)}, match)
	}

	// Without the filter the field is absent.
	plain := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets", bobCookie, nil))
	require.NotEmpty(t, plain.Assets)
	for _, a := range plain.Assets {
		assert.NotContains(t, a, "personMatch")
	}

	// MCP passthrough.
	session := dialMCP(t, handler, readToken)
	res := callMCP(t, session, "search_assets", map[string]any{"person": "Anna"})
	require.False(t, res.IsError, "search_assets: %s", mcpText(res))
	assets := structuredSlice(t, res, "assets")
	require.Len(t, assets, 2)
	for _, a := range assets {
		match, ok := a["personMatch"].(map[string]any)
		require.True(t, ok, "personMatch: %v", a)
		assert.Equal(t, float64(5000), match["bestFrameMs"])
		assert.Equal(t, float64(10000), match["lastMs"])
	}

	// A hidden person yields no personMatch.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: clusters.Clusters[0].ID, Hidden: 1})
		return err
	}))
	hidden := byID(getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?person=Anna", bobCookie, nil)))
	for _, a := range hidden {
		assert.NotContains(t, a, "personMatch")
	}
}
