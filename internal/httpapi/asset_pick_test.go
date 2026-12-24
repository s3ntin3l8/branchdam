package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

func (f *catalogFixture) send(t *testing.T, method, path, body string) {
	t.Helper()
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(method, path, f.cookie, []byte(body)))
	require.Equal(t, http.StatusOK, rr.Code, "%s %s: %s", method, path, rr.Body.String())
}

func (f *catalogFixture) putPick(t *testing.T, id int64, value string) {
	t.Helper()
	f.send(t, http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/pick", id), fmt.Sprintf(`{"value":%q}`, value))
}

// picked returns the ids ?pick=value lists, on the plain path and on the
// filtered one, and checks both totals.
func (f *catalogFixture) picked(t *testing.T, value string) []int64 {
	t.Helper()
	var first []int64
	for i, query := range []string{"pick=" + value, "pick=" + value + "&lifecycleState=ACTIVE", "pick=" + value + "&stack=false"} {
		out := getJSON[struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}](t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, f.cookie, nil))
		var ids []int64
		for _, a := range out.Assets {
			ids = append(ids, a.ID)
		}
		require.Equal(t, int64(len(ids)), out.Total, query)
		if i == 0 {
			first = ids
		} else {
			require.ElementsMatch(t, first, ids, query)
		}
	}
	return first
}

func (f *catalogFixture) flagFacets(t *testing.T) map[string]int64 {
	t.Helper()
	out := getJSON[struct {
		Flag []struct {
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"flag"`
	}](t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets/facets", f.cookie, nil))
	m := map[string]int64{}
	for _, v := range out.Flag {
		m[v.Value] = v.Count
	}
	return m
}

// A person's "none" outranks a catalog's reject; clearing it brings the
// reject back.
func TestPickUserNoneOverCatalogReject(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeA.NodeUuid, "pick": "reject"})
	require.Equal(t, []int64{f.nodeA.ID}, f.picked(t, "reject"))
	require.Equal(t, map[string]int64{"reject": 1}, f.flagFacets(t))

	f.putPick(t, f.nodeA.ID, "none")
	assert.Empty(t, f.picked(t, "reject"))
	assert.Empty(t, f.flagFacets(t))
	assert.Equal(t, "none", f.fields(t, f.nodeA.ID)["pick"].Effective.Value)

	f.putPick(t, f.nodeA.ID, "")
	assert.Equal(t, []int64{f.nodeA.ID}, f.picked(t, "reject"))
	assert.Equal(t, "catalog", f.fields(t, f.nodeA.ID)["pick"].Effective.Source)
}

func TestPickUserValueSurvivesCatalogSnapshot(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.putPick(t, f.nodeA.ID, "Pick")
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeA.NodeUuid, "pick": "reject"})

	got := f.fields(t, f.nodeA.ID)["pick"]
	assert.Equal(t, "pick", got.Effective.Value)
	assert.Equal(t, "user", got.Effective.Source)
	assert.Len(t, got.Sources, 2)
	assert.Equal(t, []int64{f.nodeA.ID}, f.picked(t, "pick"))
	assert.Empty(t, f.picked(t, "reject"))
	assert.Equal(t, map[string]int64{"pick": 1}, f.flagFacets(t))
}

func TestBulkPickSetsAndClears(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.snapshot(t, "k1", true, map[string]any{"nodeUuid": f.nodeB.NodeUuid, "pick": "reject"})
	bulk := func(value string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"nodeIds": []int64{f.nodeA.ID, f.nodeB.ID}, "operations": map[string]any{"pick": value},
		})
		require.NoError(t, err)
		f.send(t, http.MethodPost, "/api/v1/assets/bulk", string(body))
	}

	bulk("pick")
	assert.ElementsMatch(t, []int64{f.nodeA.ID, f.nodeB.ID}, f.picked(t, "pick"))
	bulk("")
	assert.Empty(t, f.picked(t, "pick"))
	assert.Equal(t, []int64{f.nodeB.ID}, f.picked(t, "reject"))

	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", f.cookie,
		[]byte(fmt.Sprintf(`{"nodeIds":[%d],"operations":{"pick":"maybe"}}`, f.nodeA.ID))))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
}

// Nothing writes lc:flag yet, so setting pick must not write a sidecar, and
// a later write for another field must not carry it.
func TestSidecarWriteBackIgnoresPick(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "a.jpg")
	id := fx.nodeIDs["a.jpg"]
	handler := fx.srv.Handler()
	send := func(method, path, body string) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(method, path, []byte(body)))
		require.Equal(t, http.StatusOK, rr.Code, "%s %s: %s", method, path, rr.Body.String())
	}
	pending := func() int {
		fx.srv.sidecars.mu.Lock()
		defer fx.srv.sidecars.mu.Unlock()
		return len(fx.srv.sidecars.dirty)
	}
	field := fmt.Sprintf("/api/v1/assets/%d/fields/pick", id)

	send(http.MethodPut, field, `{"value":"reject"}`)
	send(http.MethodPut, field, `{"value":""}`)
	send(http.MethodPut, field, `{"value":"pick"}`)
	send(http.MethodPost, "/api/v1/assets/bulk", fmt.Sprintf(`{"nodeIds":[%d],"operations":{"pick":"reject"}}`, id))
	assert.Zero(t, pending(), "pick must not mark the sidecar for a write")
	fx.srv.markSidecars(id)
	fx.srv.sidecars.flush(context.Background())
	assert.False(t, fx.exists("a.jpg.xmp"), "a pick alone is nothing to write")

	send(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/rating", id), `{"value":"4"}`)
	fx.srv.sidecars.flush(context.Background())
	doc := fx.read(t, "a.jpg.xmp")
	assert.NotContains(t, doc, "Flag")
	assert.NotContains(t, doc, "flag")
}
