package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

// TestFaceNamingProposesFaceOfSameClip: naming a person proposes an existing
// unnamed face of the same clip that only the clip rule connects with them; a
// re-match changes nothing more, and a rejected proposal is not made again.
func TestFaceNamingProposesFaceOfSameClip(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	known := faceVec(40)
	weak := faceVecWithSim(known, faceVec(41), 0.4)
	var cKnown, cWeak, aWeak int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		require.NoError(t, err)
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198dddd-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/c.mov", FileName: "c.mov", FileExt: "mov",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		require.NoError(t, err)
		mk := func(emb faces.Vec, ms int64) (int64, int64) {
			c, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: emb.Encode(), N: 1})
			require.NoError(t, err)
			a, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: n.ID, ClusterID: sql.NullInt64{Int64: c, Valid: true}, Embedding: emb.Encode(),
				BestScore: 0.9, BestFrameMs: ms, FirstMs: ms, LastMs: ms, Frames: 1,
				State: faces.StateUnnamed, Model: "buffalo_l",
			})
			require.NoError(t, err)
			require.NoError(t, q.InsertFaceAppearanceFrame(ctx, sqlcgen.InsertFaceAppearanceFrameParams{AppearanceID: a, FrameMs: ms, Score: 0.9}))
			return c, a
		}
		cKnown, _ = mk(known, 1000)
		cWeak, aWeak = mk(weak, 5000)
		return nil
	}))

	do := func(method, url string, body []byte) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(method, url, admin, body))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr
	}
	rematch := func() faces.RematchResult {
		var out faces.RematchResult
		require.NoError(t, json.Unmarshal(do(http.MethodPost, "/api/v1/faces/rematch", nil).Body.Bytes(), &out))
		return out
	}
	// Every cluster's sum and count match its counted faces, and no empty
	// unnamed cluster is left.
	checkClusters := func() {
		clusters, err := database.Reader.ListFaceClusters(ctx)
		require.NoError(t, err)
		for _, c := range clusters {
			rows, err := database.Reader.ListFaceAppearanceIDsForCluster(ctx, sql.NullInt64{Int64: c.ID, Valid: true})
			require.NoError(t, err)
			want, n := faces.Zero(), int64(0)
			for _, r := range rows {
				if r.State == faces.StateNeedsReview {
					continue
				}
				v, err := faces.Decode(r.Embedding)
				require.NoError(t, err)
				want, n = want.Add(v), n+1
			}
			sum, err := faces.Decode(c.EmbeddingSum)
			require.NoError(t, err)
			assert.Equal(t, n, c.N, "cluster %d", c.ID)
			for i := range sum {
				require.Less(t, math.Abs(float64(sum[i]-want[i])), 1e-3, "cluster %d sum at %d", c.ID, i)
			}
			assert.True(t, c.PersonName.Valid || len(rows) > 0, "empty unnamed cluster %d", c.ID)
		}
	}

	do(http.MethodPut, "/api/v1/settings", []byte(`{"set":{"faces.autoAssignPercent":60}}`))
	do(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", cKnown), []byte(`{"name":"Anna"}`))
	a, err := database.Reader.GetFaceAppearance(ctx, aWeak)
	require.NoError(t, err)
	assert.Equal(t, faces.StateNeedsReview, a.State)
	assert.Equal(t, cKnown, a.ClusterID.Int64)
	assert.InDelta(t, 0.4, a.Similarity, 1e-5)
	_, err = database.Reader.GetFaceCluster(ctx, cWeak)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	checkClusters()

	assert.Equal(t, faces.RematchResult{}, rematch())
	assert.Equal(t, faces.RematchResult{}, rematch())
	checkClusters()

	do(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/reject", aWeak), nil)
	assert.Equal(t, faces.RematchResult{}, rematch())
	a, err = database.Reader.GetFaceAppearance(ctx, aWeak)
	require.NoError(t, err)
	assert.Equal(t, faces.StateUnnamed, a.State)
	assert.NotEqual(t, cKnown, a.ClusterID.Int64)
	checkClusters()
}
