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

// TestFaceRematchProposesExistingSameFramePairs: the admin re-match turns the
// less similar of two automatic faces of a frame into a proposal, leaves faces
// a person assigned alone, and changes nothing the second time.
func TestFaceRematchProposesExistingSameFramePairs(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	better, worse := faceVec(30), faceVecWithSim(faceVec(30), faceVec(31), 0.8)
	var anna, autoBetter, autoWorse, userA, userB int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		require.NoError(t, err)
		sum := faces.Zero()
		for _, v := range []faces.Vec{worse, better, worse, better} {
			sum = sum.Add(v)
		}
		anna, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName: sql.NullString{String: "Anna", Valid: true}, EmbeddingSum: sum.Encode(), N: 4,
		})
		require.NoError(t, err)
		mkNode := func(i int) int64 {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198ffff-0000-7000-8000-00000000000%d", i), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/s%d.jpg", i), FileName: fmt.Sprintf("s%d.jpg", i), FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			require.NoError(t, err)
			return n.ID
		}
		mkFace := func(node int64, emb faces.Vec, by string, sim float64) int64 {
			id, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: node, ClusterID: sql.NullInt64{Int64: anna, Valid: true}, Embedding: emb.Encode(),
				BestScore: 0.9, Frames: 1, State: faces.StateAssigned,
				AssignedBy: sql.NullString{String: by, Valid: true}, Similarity: sim, Model: "buffalo_l",
			})
			require.NoError(t, err)
			return id
		}
		auto, user := mkNode(1), mkNode(2)
		autoWorse, autoBetter = mkFace(auto, worse, "auto", 0.8), mkFace(auto, better, "auto", 0.99)
		userA, userB = mkFace(user, worse, "user", 0.8), mkFace(user, better, "user", 0.99)
		return nil
	}))

	rematch := func() faces.RematchResult {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/faces/rematch", admin, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out faces.RematchResult
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		return out
	}
	check := func() {
		for id, want := range map[int64]string{
			autoBetter: faces.StateAssigned, autoWorse: faces.StateNeedsReview,
			userA: faces.StateAssigned, userB: faces.StateAssigned,
		} {
			a, err := database.Reader.GetFaceAppearance(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, want, a.State, "face %d", id)
			assert.Equal(t, anna, a.ClusterID.Int64, "face %d", id)
		}
		c, err := database.Reader.GetFaceCluster(ctx, anna)
		require.NoError(t, err)
		assert.Equal(t, int64(3), c.N)
		sum, err := faces.Decode(c.EmbeddingSum)
		require.NoError(t, err)
		want := better.Add(worse).Add(better)
		for i := range sum {
			require.Less(t, math.Abs(float64(sum[i]-want[i])), 1e-3, "sum at %d", i)
		}
	}

	assert.Equal(t, faces.RematchResult{Proposed: 1}, rematch())
	check()
	assert.Equal(t, faces.RematchResult{}, rematch())
	check()
}
