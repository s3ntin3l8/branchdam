package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

type samePersonList struct {
	Pairs []samePersonPairDTO `json:"pairs"`
	Total int64               `json:"total"`
}

type samePersonFixture struct {
	t        *testing.T
	srv      *Server
	database *db.DB
	handler  http.Handler
	cookie   string
	userID   int64
	location int64
	nodes    int
}

func newSamePersonFixture(t *testing.T) *samePersonFixture {
	t.Helper()
	srv, database, _, _ := newMCPReviewServer(t)
	f := &samePersonFixture{t: t, srv: srv, database: database, handler: srv.Handler()}
	f.cookie, f.userID = mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{Name: "s", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		f.location = loc.ID
		return err
	}))
	return f
}

func (f *samePersonFixture) tx(fn func(ctx context.Context, q *sqlcgen.Queries) error) {
	f.t.Helper()
	ctx := context.Background()
	require.NoError(f.t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error { return fn(ctx, q) }))
}

func (f *samePersonFixture) node(ctx context.Context, q *sqlcgen.Queries) (int64, error) {
	f.nodes++
	name := fmt.Sprintf("s%d.mov", f.nodes)
	n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-%012d", f.nodes), StorageLocationID: f.location,
		FilePath: "/archive/" + name, FileName: name, FileExt: "mov",
		IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
	})
	return n.ID, err
}

// face stores one face of fingerprint emb in cluster, on node at frame ms.
// It writes the rows directly, so the matcher does not decide the grouping.
func (f *samePersonFixture) face(ctx context.Context, q *sqlcgen.Queries, cluster, node, ms int64, emb faces.Vec) error {
	id, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
		NodeID: node, ClusterID: nullInt(cluster), Embedding: emb.Encode(), BestScore: 0.9, BestFrameMs: ms,
		FirstMs: ms, LastMs: ms, Frames: 1, State: faces.StateUnnamed, Model: "buffalo_l",
	})
	if err != nil {
		return err
	}
	return q.InsertFaceAppearanceFrame(ctx, sqlcgen.InsertFaceAppearanceFrameParams{AppearanceID: id, FrameMs: ms, Score: 0.9})
}

// group makes an unnamed cluster of count faces with fingerprint emb, each on
// its own asset.
func (f *samePersonFixture) group(emb faces.Vec, count int) int64 {
	f.t.Helper()
	var cluster int64
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) (err error) {
		sum := faces.Zero()
		for range count {
			sum = sum.Add(emb)
		}
		cluster, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: sum.Encode(), N: int64(count)})
		if err != nil {
			return err
		}
		for range count {
			node, err := f.node(ctx, q)
			if err != nil {
				return err
			}
			if err := f.face(ctx, q, cluster, node, 1000, emb); err != nil {
				return err
			}
		}
		return nil
	})
	return cluster
}

func (f *samePersonFixture) hide(id int64) {
	f.t.Helper()
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		_, err := faces.SetHiddenTx(ctx, q, id, true)
		return err
	})
}

func (f *samePersonFixture) do(method, path, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(method, path, f.cookie, []byte(body)))
	assert.NotContains(f.t, strings.ToLower(rr.Body.String()), "embedding")
	return rr
}

func (f *samePersonFixture) list(query string) samePersonList {
	f.t.Helper()
	return getJSON[samePersonList](f.t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/faces/same-person"+query, f.cookie, nil))
}

func (f *samePersonFixture) ids(l samePersonList) [][2]int64 {
	out := make([][2]int64, len(l.Pairs))
	for i, p := range l.Pairs {
		out[i] = [2]int64{p.First.ID, p.Second.ID}
	}
	return out
}

func (f *samePersonFixture) dismiss(a, b int64) {
	f.t.Helper()
	rr := f.do(http.MethodPost, "/api/v1/faces/same-person/dismiss", fmt.Sprintf(`{"clusterId":%d,"otherClusterId":%d}`, a, b))
	require.Equal(f.t, http.StatusOK, rr.Code, rr.Body.String())
}

func (f *samePersonFixture) merge(from, into int64) int64 {
	f.t.Helper()
	rr := f.do(http.MethodPost, fmt.Sprintf("/api/v1/faces/clusters/%d/merge", from), fmt.Sprintf(`{"into":%d}`, into))
	require.Equal(f.t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct {
		ID int64 `json:"id"`
	}
	require.NoError(f.t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out.ID
}

func (f *samePersonFixture) dismissals() int {
	f.t.Helper()
	rows, err := f.database.Reader.ListFaceSamePersonDismissals(context.Background())
	require.NoError(f.t, err)
	return len(rows)
}

func TestFaceSamePersonList(t *testing.T) {
	t.Parallel()
	f := newSamePersonFixture(t)
	base := faceVec(1)
	a := f.group(base, 3)
	b := f.group(faceVecWithSim(base, faceVec(2), 0.8), 2)
	hidden := f.group(faceVecWithSim(base, faceVec(3), 0.7), 2)
	f.hide(hidden)
	// Not listed: below the threshold, one face, named, and (below) faces in
	// the same frame.
	f.group(faceVecWithSim(base, faceVec(4), 0.4), 2)
	f.group(base, 1)
	named := f.group(base, 2)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{ID: named, PersonName: sql.NullString{String: "Nora", Valid: true}})
	})

	got := f.list("")
	require.Equal(t, [][2]int64{{a, b}, {a, hidden}, {b, hidden}}, f.ids(got))
	assert.Equal(t, int64(3), got.Total)
	assert.InDelta(t, 0.8, got.Pairs[0].Similarity, 0.001)
	assert.Equal(t, int64(3), got.Pairs[0].First.Count)
	assert.NotZero(t, got.Pairs[0].First.CoverID)
	assert.True(t, got.Pairs[1].Second.Hidden)

	page := f.list("?limit=1&offset=1")
	assert.Equal(t, [][2]int64{{a, hidden}}, f.ids(page))
	assert.Equal(t, int64(3), page.Total)
	assert.Empty(t, f.list("?offset=10").Pairs)

	// Two hidden groups are not a pair.
	f.hide(b)
	assert.Equal(t, [][2]int64{{a, b}, {a, hidden}}, f.ids(f.list("")))
}

// The threshold is inclusive. These fingerprints have exact float32
// components, so the cosine is exactly SamePersonSimilarity.
func TestFaceSamePersonThreshold(t *testing.T) {
	t.Parallel()
	f := newSamePersonFixture(t)
	base, half := faces.Zero(), faces.Zero()
	base[0] = 1
	for i := range 4 {
		half[i] = 0.5
	}
	require.Equal(t, faces.SamePersonSimilarity, base.Dot(half))
	a, b := f.group(base, 2), f.group(half, 2)
	// Just below it, to base; unrelated to half.
	f.group(faceVecWithSim(base, faceVec(1), faces.SamePersonSimilarity-0.001), 2)
	assert.Equal(t, [][2]int64{{a, b}}, f.ids(f.list("")))
}

// Groups seen in the same frame of one asset are two people, whether the
// frame is a shared sampled one or only the recorded best one.
func TestFaceSamePersonSameFrame(t *testing.T) {
	t.Parallel()
	f := newSamePersonFixture(t)
	emb := faceVec(1)
	a, b, c := f.group(emb, 2), f.group(emb, 2), f.group(emb, 2)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		together, err := f.node(ctx, q)
		if err != nil {
			return err
		}
		if err := f.face(ctx, q, a, together, 2000, emb); err != nil {
			return err
		}
		if err := f.face(ctx, q, b, together, 2000, emb); err != nil {
			return err
		}
		// One asset at different times is not a shared frame.
		return f.face(ctx, q, c, together, 8000, emb)
	})
	assert.Equal(t, [][2]int64{{a, c}, {b, c}}, f.ids(f.list("")))
}

func TestFaceSamePersonDismiss(t *testing.T) {
	t.Parallel()
	f := newSamePersonFixture(t)
	emb := faceVec(1)
	a, b, c := f.group(emb, 2), f.group(emb, 2), f.group(emb, 2)

	f.dismiss(b, a) // either order
	f.dismiss(a, b) // again is fine
	assert.Equal(t, [][2]int64{{a, c}, {b, c}}, f.ids(f.list("")))
	audit, err := f.database.Reader.ListActorAudit(context.Background(), sqlcgen.ListActorAuditParams{Limit: 10})
	require.NoError(t, err)
	require.NotEmpty(t, audit)
	assert.Equal(t, "face.not_same_person", audit[0].Event)

	rr := f.do(http.MethodPost, "/api/v1/faces/same-person/dismiss", fmt.Sprintf(`{"clusterId":%d,"otherClusterId":%d}`, a, a))
	assert.Equal(t, http.StatusConflict, rr.Code)
	rr = f.do(http.MethodPost, "/api/v1/faces/same-person/dismiss", fmt.Sprintf(`{"clusterId":%d,"otherClusterId":9999}`, a))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	// b is merged away into c: what was said about b now holds for c.
	require.Equal(t, c, f.merge(b, c))
	assert.Empty(t, f.list("").Pairs)
	assert.Equal(t, 1, f.dismissals())

	// Merging the dismissed two after all drops their dismissal.
	f.merge(a, c)
	assert.Zero(t, f.dismissals())
}

func TestFaceSamePersonMergeKeepsHidden(t *testing.T) {
	t.Parallel()
	for _, hiddenIsFrom := range []bool{true, false} {
		f := newSamePersonFixture(t)
		hidden, visible := f.group(faceVec(1), 2), f.group(faceVec(1), 3)
		f.hide(hidden)
		from, into := visible, hidden
		if hiddenIsFrom {
			from, into = hidden, visible
		}
		require.Equal(t, hidden, f.merge(from, into), "hiddenIsFrom=%v", hiddenIsFrom)
		c, err := f.database.Reader.GetFaceClusterSummary(context.Background(), hidden)
		require.NoError(t, err)
		assert.Equal(t, int64(1), c.Hidden)
		assert.Equal(t, int64(5), c.Count)
		_, err = f.database.Reader.GetFaceCluster(context.Background(), visible)
		assert.ErrorIs(t, err, sql.ErrNoRows)
	}
}

// Every way a group is deleted takes its dismissals along.
func TestFaceSamePersonDismissalsGoWithTheGroup(t *testing.T) {
	t.Parallel()
	f := newSamePersonFixture(t)
	emb := faceVec(1)
	ctx := context.Background()
	a, b := f.group(emb, 2), f.group(emb, 2)

	f.dismiss(a, b)
	rr := f.do(http.MethodDelete, fmt.Sprintf("/api/v1/faces/clusters/%d", b), "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Zero(t, f.dismissals(), "forget")

	// Moving the only face out of a group removes the group.
	solo := f.group(emb, 1)
	f.dismiss(a, solo)
	rows, err := f.database.Reader.ListFaceAppearanceIDsForCluster(ctx, nullInt(solo))
	require.NoError(t, err)
	rr = f.do(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/move", rows[0].ID), fmt.Sprintf(`{"clusterId":%d}`, a))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Zero(t, f.dismissals(), "move")

	// "Not this person" on the only face of a group removes the group too.
	rejected := f.group(emb, 1)
	f.dismiss(a, rejected)
	rows, err = f.database.Reader.ListFaceAppearanceIDsForCluster(ctx, nullInt(rejected))
	require.NoError(t, err)
	rr = f.do(http.MethodPost, fmt.Sprintf("/api/v1/faces/appearances/%d/reject", rows[0].ID), "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Zero(t, f.dismissals(), "reject")

	// A group a rescan left empty is reaped by the people refresh.
	gone := f.group(emb, 1)
	f.dismiss(a, gone)
	rows, err = f.database.Reader.ListFaceAppearanceIDsForCluster(ctx, nullInt(gone))
	require.NoError(t, err)
	face, err := f.database.Reader.GetFaceAppearance(ctx, rows[0].ID)
	require.NoError(t, err)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		_, _, err := new(faces.Worker).RescanTx(ctx, q, face.NodeID, nil, "buffalo_l", 0.6)
		if err != nil {
			return err
		}
		_, err = faces.RefreshPeopleTx(ctx, q)
		return err
	})
	assert.Zero(t, f.dismissals(), "rescan")

	f.dismiss(a, f.group(emb, 2))
	f.cookie, _ = mintSessionForUser(t, f.database, f.srv.localAuth.users, "admin", true, "local")
	rr = f.do(http.MethodDelete, "/api/v1/faces", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Zero(t, f.dismissals(), "wipe")
}

func TestFaceSamePersonRefusesAssistants(t *testing.T) {
	t.Parallel()
	srv, _, patSvc, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	_, adminID := mintSessionForUser(t, srv.db, srv.localAuth.users, "admin", true, "local")
	for _, scope := range []string{"mcp:read", "mcp:enrich", "mcp:review", "admin"} {
		token, _, err := patSvc.Mint(context.Background(), adminID, scope, []string{scope}, 0)
		require.NoError(t, err)
		for _, req := range []*http.Request{
			bearerJSON(http.MethodGet, "/api/v1/faces/same-person", token, ""),
			bearerJSON(http.MethodPost, "/api/v1/faces/same-person/dismiss", token, `{"clusterId":1,"otherClusterId":2}`),
		} {
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, "%s %s: %s", scope, req.Method, rr.Body.String())
		}
	}
}

// 1,000 groups are half a million comparisons; the list still answers in
// under a second.
func TestFaceSamePersonThousandGroups(t *testing.T) {
	f := newSamePersonFixture(t)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for i := range 1000 {
			// 100 people in 10 groups each: 4,500 pairs to filter.
			emb := faceVec(i % 100)
			cluster, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: emb.Add(emb).Encode(), N: 2})
			if err != nil {
				return err
			}
			for range 2 {
				node, err := f.node(ctx, q)
				if err != nil {
					return err
				}
				if err := f.face(ctx, q, cluster, node, 1000, emb); err != nil {
					return err
				}
			}
		}
		return nil
	})
	start := time.Now()
	got := f.list("")
	elapsed := time.Since(start)
	assert.Equal(t, int64(4500), got.Total)
	assert.Len(t, got.Pairs, 50)
	t.Logf("1,000 groups listed in %s", elapsed)
	limit := time.Second
	if raceDetector {
		limit = 30 * time.Second // instrumented float loops are many times slower
	}
	assert.Less(t, elapsed, limit)
}
