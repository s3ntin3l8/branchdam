package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

type catalogFixture struct {
	srv     *Server
	handler http.Handler
	cookie  string
	userID  int64
	nodeA   sqlcgen.MediaNode
	nodeB   sqlcgen.MediaNode
	trashed sqlcgen.MediaNode
}

func newCatalogFixture(t *testing.T) *catalogFixture {
	t.Helper()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "bob", true, "local")
	root := t.TempDir()
	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "catalog", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))
	ingest := func(name, hash string, raw map[string]string) sqlcgen.MediaNode {
		t.Helper()
		r := pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg", Size: 50,
			ModTime: time.Unix(1_700_000_000, 0), FastHash: hash, ExifRaw: raw, ExifProbed: true,
		}
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{r}, 0)
		require.NoError(t, err)
		node, err := database.Reader.GetLiveNodeByPath(ctx, root+"/"+name)
		require.NoError(t, err)
		return node
	}
	f := &catalogFixture{srv: srv, handler: srv.Handler(), cookie: cookie, userID: userID}
	f.nodeA = ingest("a.jpg", "aaaaaaaaaaaaaaaa", map[string]string{"XMP:Rating": "2"})
	f.nodeB = ingest("b.jpg", "bbbbbbbbbbbbbbbb", nil)
	f.trashed = ingest("c.jpg", "cccccccccccccccc", nil)
	_, err := database.ExecInTx(ctx, `UPDATE media_nodes SET lifecycle_state = 'TRASHED' WHERE id = ?`, f.trashed.ID)
	require.NoError(t, err)
	return f
}

func (f *catalogFixture) post(t *testing.T, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	switch v := body.(type) {
	case string:
		raw = []byte(v)
	default:
		var err error
		raw, err = json.Marshal(v)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/catalog-snapshot", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, req)
	return rr
}

func (f *catalogFixture) snapshot(t *testing.T, key string, complete bool, items ...map[string]any) CatalogSnapshotResult {
	t.Helper()
	if items == nil {
		items = []map[string]any{}
	}
	rr := f.post(t, map[string]any{
		"catalog": map[string]any{"app": "luminar-neo", "key": key}, "complete": complete, "items": items,
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out CatalogSnapshotResult
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out
}

func (f *catalogFixture) fields(t *testing.T, id int64) map[string]assetFieldDTO {
	t.Helper()
	out := getJSON[struct {
		Fields []assetFieldDTO `json:"fields"`
	}](t, f.handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/fields", id), f.cookie, nil))
	m := map[string]assetFieldDTO{}
	for _, fd := range out.Fields {
		m[fd.Field] = fd
	}
	return m
}

func (f *catalogFixture) tags(t *testing.T, id int64) map[string]string {
	t.Helper()
	rows, err := f.srv.db.Reader.ListAssetTags(context.Background(), id)
	require.NoError(t, err)
	m := map[string]string{}
	for _, r := range rows {
		m[r.Tag] = r.Source
	}
	return m
}

func (f *catalogFixture) annotationCount(t *testing.T) int {
	t.Helper()
	ids, err := json.Marshal([]int64{f.nodeA.ID, f.nodeB.ID, f.trashed.ID})
	require.NoError(t, err)
	rows, err := f.srv.db.Reader.ListCatalogAnnotationsForNodes(context.Background(), string(ids))
	require.NoError(t, err)
	return len(rows)
}

func TestCatalogSnapshotProjectsAndRemoves(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	item := func(n sqlcgen.MediaNode, pick string) map[string]any {
		return map[string]any{
			"nodeUuid": n.NodeUuid, "rating": 5, "pick": pick, "colorLabel": "Red",
			"edit": map[string]any{"editedAt": 1797718673, "tools": []string{"AIEnhanceAdjustmentLayer", "AIStructureEffect"}},
		}
	}
	res := f.snapshot(t, "k1", true, item(f.nodeA, "pick"), item(f.nodeB, "reject"),
		map[string]any{"nodeUuid": "018f0000-0000-7000-8000-00000000dead", "rating": 1},
		map[string]any{"nodeUuid": f.trashed.NodeUuid, "rating": 1},
		map[string]any{"nodeUuid": f.nodeA.NodeUuid + "x"},
	)
	require.Equal(t, CatalogSnapshotResult{Applied: 2, SkippedUnknownNode: 2, SkippedInvalid: 1}, res)

	// A catalog rating outranks the embedded XMP:Rating.
	fd := f.fields(t, f.nodeA.ID)
	require.Equal(t, "5", fd["rating"].Effective.Value)
	require.Equal(t, "catalog", fd["rating"].Effective.Source)
	require.Len(t, fd["rating"].Sources, 2)
	require.Equal(t, "Red", fd["label"].Effective.Value)
	require.Equal(t, "catalog", fd["label"].Effective.Source)
	require.Equal(t, map[string]string{"pick": "catalog"}, f.tags(t, f.nodeA.ID))
	require.Equal(t, map[string]string{"reject": "catalog"}, f.tags(t, f.nodeB.ID))
	require.Equal(t, 2, f.annotationCount(t))

	// The annotation row holds the edit.
	row, err := f.srv.db.Reader.GetCatalogAnnotation(context.Background(), sqlcgen.GetCatalogAnnotationParams{App: "luminar-neo", CatalogKey: "k1", NodeID: f.nodeA.ID})
	require.NoError(t, err)
	require.Equal(t, int64(1797718673), row.EditedAt.Int64)
	require.JSONEq(t, `["AIEnhanceAdjustmentLayer","AIStructureEffect"]`, row.EditToolsJson.String)

	// A user rating stays effective over the catalog's.
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/rating", f.nodeA.ID), f.cookie, []byte(`{"value":"1"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	f.snapshot(t, "k1", false, item(f.nodeA, "pick"))
	require.Equal(t, "1", f.fields(t, f.nodeA.ID)["rating"].Effective.Value)
	require.Equal(t, "user", f.fields(t, f.nodeA.ID)["rating"].Effective.Source)

	// complete:false leaves nodes not in items untouched.
	f.snapshot(t, "k1", false, map[string]any{"nodeUuid": f.nodeA.NodeUuid, "rating": 4})
	require.Equal(t, "catalog", f.fields(t, f.nodeB.ID)["rating"].Effective.Source)
	require.Equal(t, 2, f.annotationCount(t))
	// The node A item now carries no pick and no label.
	require.Empty(t, f.tags(t, f.nodeA.ID))
	require.Nil(t, f.fields(t, f.nodeA.ID)["label"].Effective)

	// A complete snapshot without node B removes its annotation, fields and tags.
	res = f.snapshot(t, "k1", true, item(f.nodeA, "pick"))
	require.Equal(t, CatalogSnapshotResult{Applied: 1, Removed: 1}, res)
	require.Equal(t, 1, f.annotationCount(t))
	require.Nil(t, f.fields(t, f.nodeB.ID)["rating"].Effective)
	require.Nil(t, f.fields(t, f.nodeB.ID)["label"].Effective)
	require.Empty(t, f.tags(t, f.nodeB.ID))
	// The user's row survives; the removal never touches other sources.
	require.Equal(t, "user", f.fields(t, f.nodeA.ID)["rating"].Effective.Source)
}

func TestCatalogSnapshotFromXMPSidecar(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	post := func() {
		rr := f.post(t, map[string]any{
			"catalog": map[string]any{"app": "xmp-sidecar", "key": "k"}, "complete": true,
			"items": []map[string]any{{
				"nodeUuid": f.nodeA.NodeUuid, "rating": 4, "pick": "pick",
				"edit": map[string]any{"editedAt": 1797718673},
			}},
		})
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	}
	post()
	fd := f.fields(t, f.nodeA.ID)
	require.Equal(t, "4", fd["rating"].Effective.Value)
	require.Equal(t, "catalog", fd["rating"].Effective.Source)
	require.Equal(t, "pick", fd["pick"].Effective.Value)
	state, err := f.srv.db.Reader.GetEditState(context.Background(), f.nodeA.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1797718673), state.SettingsAt)
	require.Zero(t, state.HasExport)

	// A user's own value still wins.
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/rating", f.nodeA.ID), f.cookie, []byte(`{"value":"1"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	post()
	require.Equal(t, "1", f.fields(t, f.nodeA.ID)["rating"].Effective.Value)
	require.Equal(t, "user", f.fields(t, f.nodeA.ID)["rating"].Effective.Source)
}

func TestCatalogSnapshotRemovalScopedToCatalog(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 3, "pick": "pick"})
	f.snapshot(t, "k2", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 4, "colorLabel": "blue"})
	// The most recently updated catalog wins per field.
	require.Equal(t, "4", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
	require.Equal(t, "Blue", f.fields(t, f.nodeB.ID)["label"].Effective.Value)
	require.Equal(t, map[string]string{"pick": "catalog"}, f.tags(t, f.nodeB.ID))

	// Emptying k2 does not touch k1's annotation: its rating is projected again.
	res := f.snapshot(t, "k2", true)
	require.Equal(t, 1, res.Removed)
	require.Equal(t, "3", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
	require.Nil(t, f.fields(t, f.nodeB.ID)["label"].Effective)
	require.Equal(t, map[string]string{"pick": "catalog"}, f.tags(t, f.nodeB.ID))
	require.Equal(t, 1, f.annotationCount(t))
}

func TestCatalogSnapshotInvalidItemKeepsExistingAnnotation(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 3})
	res := f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 9})
	require.Equal(t, CatalogSnapshotResult{SkippedInvalid: 1}, res)
	require.Equal(t, "3", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
}

func TestCatalogSnapshotHiddenTagNotProjected(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	ctx := context.Background()
	require.NoError(t, f.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.HideAssetTag(ctx, sqlcgen.HideAssetTagParams{NodeID: f.nodeB.ID, Tag: "pick"})
	}))
	res := f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "pick": "pick", "rating": 2})
	require.Equal(t, 1, res.Applied)
	require.Empty(t, f.tags(t, f.nodeB.ID))
	require.Equal(t, "2", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
}

func TestCatalogSnapshotRefusals(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	check := func(body any, status int, code string) {
		t.Helper()
		rr := f.post(t, body)
		require.Equal(t, status, rr.Code, rr.Body.String())
		require.Contains(t, rr.Body.String(), code)
	}
	ok := map[string]any{"app": "luminar-neo", "key": "k"}
	check(map[string]any{"catalog": map[string]any{"app": "lightroom", "key": "k"}, "complete": true, "items": []any{}}, 400, "VALIDATION_FAILED")
	check(map[string]any{"catalog": map[string]any{"app": "luminar-neo", "key": ""}, "complete": true, "items": []any{}}, 400, "VALIDATION_FAILED")
	check(map[string]any{"catalog": map[string]any{"app": "luminar-neo", "key": strings.Repeat("k", 129)}, "complete": true, "items": []any{}}, 400, "VALIDATION_FAILED")
	check(map[string]any{"catalog": ok, "items": []any{}}, 400, "VALIDATION_FAILED")
	check("{not json", 400, "VALIDATION_FAILED")
	items := make([]map[string]any, 50_001)
	for i := range items {
		items[i] = map[string]any{"nodeUuid": f.nodeA.NodeUuid}
	}
	check(map[string]any{"catalog": ok, "complete": true, "items": items}, 413, "PAYLOAD_TOO_LARGE")
	require.Zero(t, f.annotationCount(t))

	// Not an agent principal: a browser session is refused.
	body, _ := json.Marshal(map[string]any{"catalog": ok, "complete": true, "items": []any{}})
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/agent/catalog-snapshot", f.cookie, body))
	require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, rr.Code, rr.Body.String())
}

func TestCatalogSnapshotInvalidItems(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 3})
	tools := make([]string, 51)
	for i := range tools {
		tools[i] = "t"
	}
	for name, item := range map[string]map[string]any{
		"51 tools":       {"edit": map[string]any{"tools": tools}},
		"empty tool":     {"edit": map[string]any{"tools": []string{""}}},
		"65-rune tool":   {"edit": map[string]any{"tools": []string{strings.Repeat("é", 65)}}},
		"bad pick":       {"pick": "flag"},
		"bad colorLabel": {"colorLabel": "Mauve"},
		"negative edit":  {"edit": map[string]any{"editedAt": -1}},
		"rating 6":       {"rating": 6},
	} {
		item["nodeUuid"] = f.nodeB.NodeUuid
		// complete:true with an invalid item keeps the node's annotation.
		res := f.snapshot(t, "k1", true, item)
		require.Equal(t, CatalogSnapshotResult{SkippedInvalid: 1}, res, name)
		require.Equal(t, "3", f.fields(t, f.nodeB.ID)["rating"].Effective.Value, name)
	}
	// A repeated nodeUuid keeps the first item.
	res := f.snapshot(t, "k1", true,
		map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 4},
		map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 1})
	require.Equal(t, CatalogSnapshotResult{Applied: 1, SkippedInvalid: 1}, res)
	require.Equal(t, "4", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
}

func TestCatalogSnapshotRecencyWithinOneSecond(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 1, "pick": "pick"})
	f.snapshot(t, "k2", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 2, "pick": "reject"})
	require.Equal(t, "2", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
	require.Equal(t, map[string]string{"reject": "catalog"}, f.tags(t, f.nodeB.ID))
	// k1 changes next, within the same second: it is now the most recent.
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 5, "pick": "pick"})
	require.Equal(t, "5", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
	require.Equal(t, "pick", f.fields(t, f.nodeB.ID)["pick"].Effective.Value)
	require.Equal(t, map[string]string{"pick": "catalog"}, f.tags(t, f.nodeB.ID))
	// Re-sending k2 unchanged does not make it the most recent.
	f.snapshot(t, "k2", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "rating": 2, "pick": "reject"})
	require.Equal(t, "5", f.fields(t, f.nodeB.ID)["rating"].Effective.Value)
}

// A tag write that deletes a higher row (an assistant's claim of the catalog
// tag) re-derives the catalog tag: the annotation still stands.
func TestCatalogTagReturnsWhenHigherRowGoes(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	ctx := context.Background()
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "pick": "pick"})
	require.NoError(t, f.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.ClaimAssetTag(ctx, sqlcgen.ClaimAssetTagParams{Source: "assistant", CreatedByUserID: f.userID, NodeID: f.nodeB.ID, Tag: "pick"})
		return err
	}))
	require.Equal(t, map[string]string{"pick": "assistant"}, f.tags(t, f.nodeB.ID))
	require.NoError(t, f.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: f.nodeB.ID, Tag: "pick"}); err != nil {
			return err
		}
		_, err := tags.RefreshTx(ctx, q, []int64{f.nodeB.ID})
		return err
	}))
	require.Equal(t, map[string]string{"pick": "catalog"}, f.tags(t, f.nodeB.ID))
}

// Only a snapshot that changes something requests a rule sweep: re-sending an
// identical one (the agent's normal idempotent sync) does not.
func TestCatalogSnapshotUnchangedRequestsNoSweep(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	sweeps := &sweepCounter{}
	f.srv.tagRules = sweeps
	item := map[string]any{"nodeUuid": f.nodeA.NodeUuid, "rating": 3, "pick": "pick"}
	f.snapshot(t, "k1", true, item)
	require.Equal(t, 1, sweeps.n)
	f.snapshot(t, "k1", true, item)
	require.Equal(t, 1, sweeps.n)
	// A rating, colour label or edit change moves no tag row: no sweep.
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeA.NodeUuid, "rating": 4, "pick": "pick", "colorLabel": "Red", "edit": map[string]any{"editedAt": 1797718673, "tools": []string{"AIEnhanceAdjustmentLayer"}}})
	require.Equal(t, 1, sweeps.n)
	f.snapshot(t, "k1", true, item)
	require.Equal(t, 1, sweeps.n)
	f.snapshot(t, "k1", true)
	require.Equal(t, 2, sweeps.n)
}
