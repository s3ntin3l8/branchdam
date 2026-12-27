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

func TestFaceHideCollectsFacesSeenOnce(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	// emb is similar to the group by sim.
	emb := func(sim float64, other int) faces.Vec {
		v := make(faces.Vec, faces.Dim)
		v[0], v[other] = float32(sim), float32(math.Sqrt(1-sim*sim))
		return v
	}
	var group, match, low, pair int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "h", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		n := 0
		cluster := func(vecs ...faces.Vec) (int64, error) {
			sum := faces.Zero()
			for _, v := range vecs {
				sum = sum.Add(v)
			}
			id, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: sum.Encode(), N: int64(len(vecs))})
			if err != nil {
				return 0, err
			}
			for _, v := range vecs {
				n++
				node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-%012d", n), StorageLocationID: loc.ID,
					FilePath: fmt.Sprintf("/archive/h%d.mov", n), FileName: fmt.Sprintf("h%d.mov", n), FileExt: "mov",
					IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				})
				if err != nil {
					return 0, err
				}
				if _, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
					NodeID: node.ID, ClusterID: sql.NullInt64{Int64: id, Valid: true}, Embedding: v.Encode(),
					BestScore: 0.9, X2: 0.3, Y2: 0.3, Frames: 1, State: faces.StateUnnamed, Model: "buffalo_l",
				}); err != nil {
					return 0, err
				}
			}
			return id, nil
		}
		if group, err = cluster(emb(1, 1), emb(1, 1), emb(1, 1)); err != nil {
			return err
		}
		if match, err = cluster(emb(0.8, 1)); err != nil {
			return err
		}
		if low, err = cluster(emb(0.45, 2)); err != nil {
			return err
		}
		pair, err = cluster(emb(0.7, 3), emb(0.7, 3))
		return err
	}))

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/faces/clusters/%d/hide", group), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res struct {
		OK        bool `json:"ok"`
		Collected int  `json:"collected"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.True(t, res.OK)
	assert.Equal(t, 1, res.Collected)

	list := func(query string) map[int64]int64 {
		out := getJSON[struct {
			Clusters []faceClusterDTO `json:"clusters"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=1"+query, cookie, nil))
		counts := map[int64]int64{}
		for _, c := range out.Clusters {
			counts[c.ID] = c.Count
		}
		return counts
	}
	assert.Equal(t, map[int64]int64{group: 4}, list("&hidden=true"))
	assert.Equal(t, map[int64]int64{low: 1, pair: 2}, list(""), "the collected face's cluster %d is gone", match)

	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 20})
	require.NoError(t, err)
	found := false
	for _, r := range rows {
		if r.Event == "face.hidden" {
			found = true
			assert.JSONEq(t, `{"collected":1}`, r.DetailsJson)
		}
	}
	assert.True(t, found, "face.hidden audit")
}
