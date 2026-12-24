package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestAssetStateFiltersRejectUnknownValues(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()

	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	ids := seedCollectionNodes(t, database, "a.jpg")

	get := func(path string) (int, string) {
		rr := doCollection(t, handler, withSessionCookie(http.MethodGet, path, cookie, nil))
		return rr.Code, rr.Body.String()
	}
	post := func(path, body string) (int, string) {
		rr := doCollection(t, handler, withSessionCookie(http.MethodPost, path, cookie, []byte(body)))
		return rr.Code, rr.Body.String()
	}

	for _, path := range []string{"/api/v1/assets", "/api/v1/assets/facets", "/api/v1/assets/groups", "/api/v1/locations/points"} {
		query := "?lifecycleState="
		if path == "/api/v1/assets/groups" {
			query = "?groupBy=day&lifecycleState="
		}
		if path == "/api/v1/locations/points" {
			query = "?bbox=11,48,12,49&zoom=18&lifecycleState="
		}
		for _, bad := range []string{query + "FOO", query + "trashed"} {
			code, body := get(path + bad)
			assert.Equal(t, http.StatusUnprocessableEntity, code, "%s%s: %s", path, bad, body)
		}
	}
	code, body := get("/api/v1/assets?graphStatus=FOO")
	assert.Equal(t, http.StatusUnprocessableEntity, code, body)
	// The handler check applies even when unlinkedOnly replaces the value.
	code, body = get("/api/v1/assets?unlinkedOnly=true&graphStatus=FOO")
	assert.Equal(t, http.StatusUnprocessableEntity, code, body)

	for _, field := range []string{"lifecycleState", "graphStatus"} {
		code, body = post("/api/v1/assets/bulk", `{"filter":{"`+field+`":["FOO"]},"operations":{"rating":"4"}}`)
		assert.Equal(t, http.StatusUnprocessableEntity, code, "bulk %s: %s", field, body)
		code, body = post("/api/v1/collections", `{"name":"bad","query":{"`+field+`":"FOO"}}`)
		assert.Equal(t, http.StatusUnprocessableEntity, code, "collection %s: %s", field, body)
	}

	session := dialMCP(t, handler, readToken)
	for _, field := range []string{"lifecycleState", "graphStatus"} {
		for _, tool := range []string{"search_assets", "group_assets"} {
			args := map[string]any{field: "FOO"}
			if tool == "group_assets" {
				args["groupBy"] = "day"
			}
			res := callMCP(t, session, tool, args)
			assert.True(t, res.IsError, "%s %s: %s", tool, field, mcpText(res))
			assert.Contains(t, mcpText(res), field+" must be one of", tool)
		}
	}

	// Valid values still filter.
	total := func(path string) int64 {
		code, body := get(path)
		require.Equal(t, http.StatusOK, code, body)
		var out struct {
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		return out.Total
	}
	assert.EqualValues(t, 0, total("/api/v1/assets?lifecycleState=TRASHED"))
	assert.EqualValues(t, 0, total("/api/v1/assets?graphStatus=NEEDS_REVIEW"))
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{ID: ids[0], GraphStatus: "NEEDS_REVIEW"})
	}))
	assert.EqualValues(t, 1, total("/api/v1/assets?graphStatus=NEEDS_REVIEW"))
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkNodeTrashed(ctx, ids[0])
	}))
	assert.EqualValues(t, 1, total("/api/v1/assets?lifecycleState=TRASHED"))
}
