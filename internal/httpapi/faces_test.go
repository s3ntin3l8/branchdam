package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

func faceVec(p int) faces.Vec {
	r := rand.New(rand.NewPCG(uint64(p), 7))
	v := make(faces.Vec, faces.Dim)
	for i := range v {
		v[i] = float32(r.NormFloat64())
	}
	return v.Normalize()
}

func faceTrack(p int) faces.Track {
	return faces.Track{Sum: faceVec(p), Frames: 2, BestScore: 0.9, BestMs: 5000,
		BestBox: faces.NormBox{X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.4}, FirstMs: 0, LastMs: 10000}
}

func TestFaceRoutes(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	srv.faceCrops = faces.NewCrops(t.TempDir())
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	enrichToken, _, err := patSvc.Mint(ctx, adminID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	// Two clips with Anna (person 1), one with Bob (person 2).
	var clipA, clipB, clipC int64
	var appA []int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		ids := make([]int64, 3)
		for i := range ids {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198cccc-0000-7000-8000-00000000000%d", i+1), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/c%d.mov", i), FileName: fmt.Sprintf("c%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[i] = n.ID
		}
		clipA, clipB, clipC = ids[0], ids[1], ids[2]
		if _, appA, err = new(faces.Worker).RescanTx(ctx, q, clipA, []faces.Track{faceTrack(1)}, "buffalo_l", 0.6); err != nil {
			return err
		}
		if _, _, err = new(faces.Worker).RescanTx(ctx, q, clipB, []faces.Track{faceTrack(1)}, "buffalo_l", 0.6); err != nil {
			return err
		}
		_, _, err = new(faces.Worker).RescanTx(ctx, q, clipC, []faces.Track{faceTrack(2)}, "buffalo_l", 0.6)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, srv.faceCrops.Write(appA[0], []byte("\xff\xd8jpeg")))

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		// No face fingerprint ever leaves the server.
		assert.NotContains(t, strings.ToLower(rr.Body.String()), "embedding", "%s %s", req.Method, req.URL)
		return rr
	}

	type clustersOut struct {
		Clusters            []faceClusterDTO `json:"clusters"`
		BelowMinAppearances int64            `json:"belowMinAppearances"`
	}
	list := getJSON[clustersOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=1", bobCookie, nil))
	require.Len(t, list.Clusters, 2)
	anna := list.Clusters[0]
	assert.Equal(t, int64(2), anna.Count)
	assert.Equal(t, appA[0], anna.CoverID)
	// minAppearances=2 (the default) hides one-off strangers.
	byDefault := getJSON[clustersOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters", bobCookie, nil))
	require.Len(t, byDefault.Clusters, 1)
	// ...but says how many it left out, so the page is never silently empty.
	assert.Equal(t, int64(1), byDefault.BelowMinAppearances)
	assert.Equal(t, int64(0), list.BelowMinAppearances, "minAppearances=1 leaves nobody out")
	onlyNamed := getJSON[clustersOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?named=yes", bobCookie, nil))
	assert.Equal(t, int64(0), onlyNamed.BelowMinAppearances, "named=yes never counts unnamed people")

	// MCP read tokens read; assistants cannot write.
	rr := do(bearerJSON(http.MethodGet, "/api/v1/faces/clusters", readToken, ""))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	// Face crops are not for assistant tokens.
	rr = do(bearerJSON(http.MethodGet, fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appA[0]), readToken, ""))
	assert.NotEqual(t, http.StatusOK, rr.Code)
	rr = do(bearerJSON(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", anna.ID), enrichToken, `{"name":"Anna"}`))
	assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, rr.Body.String())

	// A non-admin person names Anna: both clips are tagged.
	rr = do(withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", anna.ID), bobCookie, []byte(`{"name":" Anna "}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	byPerson := getJSON[struct {
		Assets []assetDTO `json:"assets"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?person=Anna", bobCookie, nil))
	require.Len(t, byPerson.Assets, 2)

	assetFaces := getJSON[struct {
		Faces []assetFaceDTO `json:"faces"`
	}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/faces", clipA), bobCookie, nil))
	require.Len(t, assetFaces.Faces, 1)
	assert.Equal(t, "Anna", assetFaces.Faces[0].Name)
	assert.Equal(t, int64(5000), assetFaces.Faces[0].BestFrameMs)

	// The crop is served; an unknown one is a 404.
	rr = do(withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appA[0]), bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "image/jpeg", rr.Header().Get("Content-Type"))
	rr = do(withSessionCookie(http.MethodGet, "/api/v1/faces/appearances/999/crop", bobCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	// Naming Bob "anna" merges him into Anna (the same person).
	bobCluster := list.Clusters[1].ID
	rr = do(withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/faces/clusters/%d", bobCluster), adminCookie, []byte(`{"name":"anna"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var kept struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &kept))
	assert.Equal(t, anna.ID, kept.ID)

	// Reject on clip C: "not Anna".
	cFaces := getJSON[struct {
		Faces []assetFaceDTO `json:"faces"`
	}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/faces", clipC), bobCookie, nil))
	rr = do(withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/reject", cFaces.Faces[0].ID), bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = do(withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/confirm", cFaces.Faces[0].ID), bobCookie, nil))
	assert.Equal(t, http.StatusConflict, rr.Code, "confirm of a non-proposal")

	// A crop of a trashed asset is not served; it is again after restore.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, clipA) }))
	rr = do(withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appA[0]), bobCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code, "crop of a trashed asset")
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.UntrashNode(ctx, clipA) }))
	rr = do(withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appA[0]), bobCookie, nil))
	assert.Equal(t, http.StatusOK, rr.Code, "crop after restore")

	// Rescan and wipe are admin-only.
	rr = do(withSessionCookie(http.MethodPost, "/api/v1/faces/rescan", bobCookie, []byte(`{}`)))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	rr = do(withSessionCookie(http.MethodDelete, "/api/v1/faces", bobCookie, nil))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// Forget Anna: tags, appearances and crops go.
	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/faces/clusters/%d", anna.ID), bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	_, statErr := os.Stat(srv.faceCrops.Path(appA[0]))
	assert.True(t, os.IsNotExist(statErr), "crop survived forget")
	byPerson = getJSON[struct {
		Assets []assetDTO `json:"assets"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?person=Anna", bobCookie, nil))
	assert.Empty(t, byPerson.Assets)
	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/faces/clusters/%d", anna.ID), bobCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
	// A crop file that outlived its face (a race with forget) is not served.
	require.NoError(t, srv.faceCrops.Write(appA[0], []byte("\xff\xd8stale")))
	rr = do(withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appA[0]), bobCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	status := getJSON[struct {
		Enabled bool             `json:"enabled"`
		Scans   map[string]int64 `json:"scans"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/status", bobCookie, nil))
	assert.False(t, status.Enabled)

	rr = do(withSessionCookie(http.MethodDelete, "/api/v1/faces", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	list = getJSON[clustersOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?minAppearances=0", adminCookie, nil))
	assert.Empty(t, list.Clusters)

	events := map[string]bool{}
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 100})
	require.NoError(t, err)
	for _, r := range rows {
		events[r.Event] = true
	}
	for _, e := range []string{"face.named", "face.merged", "face.rejected", "face.forgotten", "face.wiped"} {
		assert.True(t, events[e], "audit event %s missing", e)
	}
	_ = clipB
}

// A person's reject that takes a named person's last face removes them and
// writes face.forgotten with the reason.
func TestRejectLastFaceAuditsRemoval(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	var appID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "r", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198dede-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/solo.mov", FileName: "solo.mov", FileExt: "mov",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, ids, err := new(faces.Worker).RescanTx(ctx, q, n.ID, []faces.Track{faceTrack(5)}, "buffalo_l", 0.6)
		if err != nil {
			return err
		}
		appID = ids[0]
		a, err := q.GetFaceAppearance(ctx, appID)
		if err != nil {
			return err
		}
		_, err = faces.NameClusterTx(ctx, q, a.ClusterID.Int64, "Solo")
		return err
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/reject", appID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 20})
	require.NoError(t, err)
	found := false
	for _, r := range rows {
		if r.Event == "face.forgotten" && strings.Contains(r.DetailsJson, "no faces left") && strings.Contains(r.DetailsJson, "Solo") {
			found = true
			assert.NotEmpty(t, r.ResourceID.String, "audit row names the removed cluster")
		}
	}
	assert.True(t, found, "face.forgotten audit for the emptied person")
}

// TestFaceClustersBelowMinAppearances: belowMinAppearances counts exactly the
// unnamed people the list leaves out: a named person seen once is listed, not
// counted, and a face on a trashed asset counts for nobody.
func TestFaceClustersBelowMinAppearances(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	// person 1 in clips 0 and 1; person 2 once (clip 2); person 3 once (clip 3),
	// then named; person 4 only on a trashed clip (4).
	people := []int{1, 1, 2, 3, 4}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, p := range people {
			state := "ACTIVE"
			if p == 4 {
				state = "TRASHED"
			}
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("00000000-0000-4000-8000-0000000001%02d", i), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/b%d.mov", i), FileName: fmt.Sprintf("b%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: state,
			})
			if err != nil {
				return err
			}
			_, apps, err := new(faces.Worker).RescanTx(ctx, q, n.ID, []faces.Track{faceTrack(p)}, "buffalo_l", 0.6)
			if err != nil {
				return err
			}
			if p == 3 {
				a, err := q.GetFaceAppearance(ctx, apps[0])
				if err != nil {
					return err
				}
				if err := q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{
					ID: a.ClusterID.Int64, PersonName: sql.NullString{String: "Cleo", Valid: true},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	require.NoError(t, err)

	type clustersOut struct {
		Clusters            []faceClusterDTO `json:"clusters"`
		BelowMinAppearances int64            `json:"belowMinAppearances"`
	}
	get := func(query string) clustersOut {
		return getJSON[clustersOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters"+query, cookie, nil))
	}
	byDefault := get("")
	require.Len(t, byDefault.Clusters, 2, "person 1 and the named Cleo")
	assert.Equal(t, int64(1), byDefault.BelowMinAppearances, "only person 2")
	assert.Equal(t, int64(1), get("?named=no").BelowMinAppearances)
	assert.Equal(t, int64(0), get("?hidden=true").BelowMinAppearances)
	// Listed plus left out is what the page shows once "seen once" is on.
	assert.Len(t, get("?minAppearances=1").Clusters, len(byDefault.Clusters)+int(byDefault.BelowMinAppearances))
}

func faceVecWithSim(base, other faces.Vec, sim float64) faces.Vec {
	dot := other.Dot(base)
	orth := make(faces.Vec, faces.Dim)
	for i := range orth {
		orth[i] = other[i] - float32(dot)*base[i]
	}
	orth = orth.Normalize()
	c := math.Sqrt(1 - sim*sim)
	out := make(faces.Vec, faces.Dim)
	for i := range out {
		out[i] = float32(sim)*base[i] + float32(c)*orth[i]
	}
	return out.Normalize()
}

func TestFaceMergeRematchesUnnamed(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	setRR := httptest.NewRecorder()
	handler.ServeHTTP(setRR, withSessionCookie(http.MethodPut, "/api/v1/settings", adminCookie,
		[]byte(`{"set":{"faces.autoAssignPercent":60}}`)))
	require.Equal(t, http.StatusOK, setRR.Code, setRR.Body.String())

	// e1 is Anna's initial face; e2 is orthogonal to e1 (< 0.45);
	// e3 is 0.90 similar to e2 and orthogonal to e1. Before merging e2 into
	// Anna, e3 is too far from Anna to match. Once e2 merges into Anna,
	// ClusterSimilarity uses e2 as an exemplar and the same request folds e3 in.
	e1 := faceVec(10)
	e2 := faceVecWithSim(e1, faceVec(11), 0.0)
	e3 := faceVecWithSim(e2, faceVec(12), 0.90)

	var cAnna, cB, cC, appC int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		mkNode := func(i int) int64 {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198dddd-0000-7000-8000-00000000000%d", i+1), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/m%d.mov", i), FileName: fmt.Sprintf("m%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			require.NoError(t, err)
			return n.ID
		}
		mkCluster := func(nodeID int64, emb faces.Vec, named string) (int64, int64) {
			var pname sql.NullString
			state := faces.StateUnnamed
			var by sql.NullString
			if named != "" {
				pname = sql.NullString{String: named, Valid: true}
				state = faces.StateAssigned
				by = sql.NullString{String: "user", Valid: true}
			}
			cid, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
				PersonName: pname, EmbeddingSum: emb.Encode(), N: 1,
			})
			require.NoError(t, err)
			aid, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: nodeID, ClusterID: sql.NullInt64{Int64: cid, Valid: true},
				Embedding: emb.Encode(), BestScore: 0.9, BestFrameMs: 1000,
				X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
				State: state, AssignedBy: by, Model: "buffalo_l",
			})
			require.NoError(t, err)
			return cid, aid
		}
		cAnna, _ = mkCluster(mkNode(0), e1, "Anna")
		cB, _ = mkCluster(mkNode(1), e2, "")
		cC, appC = mkCluster(mkNode(2), e3, "")
		return nil
	})
	require.NoError(t, err)

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	rr := do(withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/faces/clusters/%d/merge", cB), bobCookie,
		[]byte(fmt.Sprintf(`{"into":%d}`, cAnna))))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	got, err := database.Reader.GetFaceAppearance(ctx, appC)
	require.NoError(t, err)
	assert.Equal(t, faces.StateAssigned, got.State)
	assert.Equal(t, "auto", got.AssignedBy.String)
	assert.Equal(t, cAnna, got.ClusterID.Int64)

	_, err = database.Reader.GetFaceCluster(ctx, cC)
	assert.ErrorIs(t, err, sql.ErrNoRows, "emptied unnamed cluster cC should be removed")
}

func TestFaceRematchRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	bobCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	rr := do(withSessionCookie(http.MethodPut, "/api/v1/settings", adminCookie,
		[]byte(`{"set":{"faces.autoAssignPercent":60}}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Non-admin gets 403.
	rr = do(withSessionCookie(http.MethodPost, "/api/v1/faces/rematch", bobCookie, nil))
	assert.Equal(t, http.StatusForbidden, rr.Code)

	base := faceVec(20)
	reviewVec := faceVecWithSim(base, faceVec(22), 0.50) // >= ReviewSimilarity (0.45), < 0.60
	assignVec := faceVecWithSim(base, faceVec(21), 0.85) // >= 0.60

	var cAnna, aAssign, aReview, aAlreadyAssigned, aExistingReview int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		mkNode := func(i int) int64 {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-00000000000%d", i+1), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/r%d.mov", i), FileName: fmt.Sprintf("r%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			require.NoError(t, err)
			return n.ID
		}
		cAnna, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName: sql.NullString{String: "Anna", Valid: true}, EmbeddingSum: base.Encode(), N: 1,
		})
		require.NoError(t, err)
		aAlreadyAssigned, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: mkNode(0), ClusterID: sql.NullInt64{Int64: cAnna, Valid: true},
			Embedding: base.Encode(), BestScore: 0.9, BestFrameMs: 1000,
			X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
			State: faces.StateAssigned, AssignedBy: sql.NullString{String: "user", Valid: true}, Model: "buffalo_l",
		})
		require.NoError(t, err)

		mkUnnamed := func(nodeID int64, emb faces.Vec) int64 {
			cid, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
				EmbeddingSum: emb.Encode(), N: 1,
			})
			require.NoError(t, err)
			aid, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: nodeID, ClusterID: sql.NullInt64{Int64: cid, Valid: true},
				Embedding: emb.Encode(), BestScore: 0.9, BestFrameMs: 1000,
				X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
				State: faces.StateUnnamed, Model: "buffalo_l",
			})
			require.NoError(t, err)
			return aid
		}
		aAssign = mkUnnamed(mkNode(1), assignVec)
		aReview = mkUnnamed(mkNode(2), reviewVec)

		aExistingReview, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: mkNode(3), ClusterID: sql.NullInt64{Int64: cAnna, Valid: true},
			Embedding: assignVec.Encode(), BestScore: 0.9, BestFrameMs: 1000,
			X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
			State: faces.StateNeedsReview, Similarity: 0.48, Model: "buffalo_l",
		})
		return err
	})
	require.NoError(t, err)

	rr = do(withSessionCookie(http.MethodPost, "/api/v1/faces/rematch", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var out faces.RematchResult
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	assert.Equal(t, faces.RematchResult{Assigned: 1, Proposed: 1, RemovedClusters: 2}, out)

	gotAssign, err := database.Reader.GetFaceAppearance(ctx, aAssign)
	require.NoError(t, err)
	assert.Equal(t, faces.StateAssigned, gotAssign.State)
	assert.Equal(t, "auto", gotAssign.AssignedBy.String)
	assert.Equal(t, cAnna, gotAssign.ClusterID.Int64)

	gotReview, err := database.Reader.GetFaceAppearance(ctx, aReview)
	require.NoError(t, err)
	assert.Equal(t, faces.StateNeedsReview, gotReview.State)
	assert.Equal(t, cAnna, gotReview.ClusterID.Int64)
	assert.GreaterOrEqual(t, gotReview.Similarity, faces.ReviewSimilarity)
	assert.Less(t, gotReview.Similarity, 0.60)

	// Already-assigned and existing NEEDS_REVIEW proposal are unchanged.
	gotAlready, err := database.Reader.GetFaceAppearance(ctx, aAlreadyAssigned)
	require.NoError(t, err)
	assert.Equal(t, faces.StateAssigned, gotAlready.State)
	assert.Equal(t, "user", gotAlready.AssignedBy.String)

	gotExisting, err := database.Reader.GetFaceAppearance(ctx, aExistingReview)
	require.NoError(t, err)
	assert.Equal(t, faces.StateNeedsReview, gotExisting.State)
	assert.InDelta(t, 0.48, gotExisting.Similarity, 1e-6)

	// Audit row written.
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 20, Offset: 0})
	require.NoError(t, err)
	var found bool
	for _, r := range rows {
		if r.Event == "face.rematch" {
			found = true
			assert.Contains(t, r.DetailsJson, `"assigned":1`)
			assert.Contains(t, r.DetailsJson, `"proposed":1`)
			assert.Contains(t, r.DetailsJson, `"removedClusters":2`)
		}
	}
	assert.True(t, found, "face.rematch audit row")
}

func TestFaceClusterAppearancesProposalsFirst(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	var clusterID int64
	var assignedLow, assignedHigh, reviewLow, reviewHigh int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		emb := faceVec(1).Encode()
		clusterID, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName:   sql.NullString{String: "Anna", Valid: true},
			EmbeddingSum: emb, N: 2,
		})
		if err != nil {
			return err
		}
		mkApp := func(idx int, state string, bestScore, sim float64) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198dddd-0000-7000-8000-00000000000%d", idx),
				StorageLocationID: loc.ID,
				FilePath:          fmt.Sprintf("/archive/p%d.mov", idx),
				FileName:          fmt.Sprintf("p%d.mov", idx),
				FileExt:           "mov",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			var assignedBy sql.NullString
			if state == faces.StateAssigned {
				assignedBy = sql.NullString{String: "auto", Valid: true}
			}
			return q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: n.ID, ClusterID: sql.NullInt64{Int64: clusterID, Valid: true},
				Embedding: emb, BestScore: bestScore, BestFrameMs: 1000,
				X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
				State: state, AssignedBy: assignedBy, Similarity: sim, Model: "buffalo_l",
			})
		}
		// Insert assigned faces first (higher best_score) so id order alone would put them first.
		if assignedHigh, err = mkApp(1, faces.StateAssigned, 0.95, 0.85); err != nil {
			return err
		}
		if assignedLow, err = mkApp(2, faces.StateAssigned, 0.70, 0.80); err != nil {
			return err
		}
		if reviewLow, err = mkApp(3, faces.StateNeedsReview, 0.60, 0.48); err != nil {
			return err
		}
		reviewHigh, err = mkApp(4, faces.StateNeedsReview, 0.50, 0.55)
		return err
	})
	require.NoError(t, err)

	out := getJSON[struct {
		Cluster     faceClusterDTO      `json:"cluster"`
		Appearances []faceAppearanceDTO `json:"appearances"`
	}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/faces/clusters/%d", clusterID), cookie, nil))

	require.Len(t, out.Appearances, 4)
	assert.Equal(t, []int64{reviewHigh, reviewLow, assignedHigh, assignedLow}, []int64{
		out.Appearances[0].ID, out.Appearances[1].ID, out.Appearances[2].ID, out.Appearances[3].ID,
	})
}
