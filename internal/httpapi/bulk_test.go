package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

func TestBulkAssets_ByIDsAndFilter(t *testing.T) {
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()

	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")
	userCookie, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	enrichToken, _, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "bulk", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	ingest := func(name, camera, hash string) int64 {
		t.Helper()
		r := pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: hash,
			CameraModel: camera,
		}
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{r}, 0)
		require.NoError(t, err)
		node, err := database.Reader.GetLiveNodeByPath(ctx, root+"/"+name)
		require.NoError(t, err)
		return node.ID
	}

	id1 := ingest("a.jpg", "Sony A7IV", "1111111111111111")
	id2 := ingest("b.jpg", "Sony A7IV", "2222222222222222")
	id3 := ingest("c.jpg", "Canon R5", "3333333333333333")

	postBulk := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// Non-owner (non-admin) session and assistant PAT are refused.
	rr := postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", userCookie, []byte(`{"nodeIds":[1],"operations":{"rating":"5"}}`)))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	rr = postBulk(bearerJSON(http.MethodPost, "/api/v1/assets/bulk", enrichToken, `{"nodeIds":[1],"operations":{"rating":"5"}}`))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// Unauthenticated request is refused.
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/assets/bulk", bytes.NewReader([]byte(`{"nodeIds":[1],"operations":{"rating":"5"}}`)))
	unauthReq.Header.Set("Content-Type", "application/json")
	rr = postBulk(unauthReq)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// More than 5000 nodeIds returns 422.
	tooMany := make([]int64, 5001)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	tooManyBody, _ := json.Marshal(map[string]any{
		"nodeIds":    tooMany,
		"operations": map[string]any{"rating": "4"},
	})
	rr = postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, tooManyBody))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())

	// Validation errors return 422.
	for _, bad := range []string{
		`{"operations":{"rating":"4"}}`,
		`{"nodeIds":[1],"filter":{"cameraModel":"Sony A7IV"},"operations":{"rating":"4"}}`,
		`{"nodeIds":[1],"operations":{}}`,
		`{"nodeIds":[1],"operations":{"rating":"9"}}`,
		`{"nodeIds":[1],"operations":{"label":"Orange"}}`,
	} {
		rr = postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, []byte(bad)))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad+": "+rr.Body.String())
	}

	// Bulk by explicit IDs: add tags, set rating, label, caption, location.
	byIDsBody, _ := json.Marshal(map[string]any{
		"nodeIds": []int64{id1, id2, 999999},
		"operations": map[string]any{
			"addTags":  []string{"Harbour", "Sunset"},
			"rating":   "4",
			"label":    "green",
			"caption":  "Harbour shoot",
			"location": map[string]float64{"lat": 54.3233, "lon": 10.1228},
		},
	})
	rr = postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, byIDsBody))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res struct {
		Total     int              `json:"total"`
		Succeeded int              `json:"succeeded"`
		Failed    int              `json:"failed"`
		Errors    []BulkAssetError `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.Equal(t, 3, res.Total)
	assert.Equal(t, 2, res.Succeeded)
	assert.Equal(t, 1, res.Failed)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, int64(999999), res.Errors[0].NodeID)

	// Verify tags, fields, and location were written with user source.
	for _, id := range []int64{id1, id2} {
		tagsOut, err := database.Reader.ListAssetTags(ctx, id)
		require.NoError(t, err)
		require.Len(t, tagsOut, 2)
		assert.Equal(t, "user", tagsOut[0].Source)

		fieldsOut, err := database.Reader.ListAssetFields(ctx, id)
		require.NoError(t, err)
		byField := map[string]sqlcgen.AssetField{}
		for _, f := range fieldsOut {
			byField[f.Field] = f
		}
		assert.Equal(t, "4", byField["rating"].Value)
		assert.Equal(t, "user", byField["rating"].Source)
		assert.Equal(t, "Green", byField["label"].Value)
		assert.Equal(t, "Harbour shoot", byField["caption"].Value)

		loc, err := database.Reader.GetNodeLocation(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "user", loc.Source)
		assert.InDelta(t, 54.3233, loc.Lat, 0.0001)
	}

	// Verify ONE audit entry was written for the request.
	auditRows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 100, Offset: 0})
	require.NoError(t, err)
	bulkAuditCount := 0
	for _, r := range auditRows {
		if r.Event == audit.EventAssetsBulkEdited {
			bulkAuditCount++
		}
	}
	assert.Equal(t, 1, bulkAuditCount, "expected exactly one actor_audit entry for the bulk request")

	// Bulk by filter: remove one tag, clear rating and label on Sony A7IV assets.
	byFilterBody, _ := json.Marshal(map[string]any{
		"filter": map[string]any{
			"cameraModel": "Sony A7IV",
		},
		"operations": map[string]any{
			"removeTags": []string{"sunset"},
			"rating":     "",
			"label":      "",
		},
	})
	rr = postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, byFilterBody))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.Equal(t, 2, res.Total)
	assert.Equal(t, 2, res.Succeeded)
	assert.Equal(t, 0, res.Failed)

	for _, id := range []int64{id1, id2} {
		tagsOut, err := database.Reader.ListAssetTags(ctx, id)
		require.NoError(t, err)
		require.Len(t, tagsOut, 1)
		assert.Equal(t, "harbour", tagsOut[0].Tag)

		fieldsOut, err := database.Reader.ListAssetFields(ctx, id)
		require.NoError(t, err)
		for _, f := range fieldsOut {
			assert.NotEqual(t, "rating", f.Field)
			assert.NotEqual(t, "label", f.Field)
		}
	}
	// id3 (Canon R5) was untouched.
	id3Tags, err := database.Reader.ListAssetTags(ctx, id3)
	require.NoError(t, err)
	assert.Empty(t, id3Tags)

	// inheritMetadata on an asset with no parent reports a per-node failure without failing the HTTP request.
	inheritBody, _ := json.Marshal(map[string]any{
		"nodeIds":    []int64{id3},
		"operations": map[string]any{"inheritMetadata": true},
	})
	rr = postBulk(withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, inheritBody))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.Equal(t, 1, res.Total)
	assert.Equal(t, 0, res.Succeeded)
	assert.Equal(t, 1, res.Failed)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, id3, res.Errors[0].NodeID)
	assert.Contains(t, res.Errors[0].Error, "no resolved parent edge")
}

func TestBulkAssets_BatchesOver200Nodes(t *testing.T) {
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "batch", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	const count = 250
	results := make([]pipeline.Result, count)
	for i := range count {
		name := fmt.Sprintf("img_%03d.jpg", i)
		results[i] = pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: fmt.Sprintf("%016x", i+1),
		}
	}
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	body, _ := json.Marshal(map[string]any{
		"filter": map[string]any{"storageLocationId": locID},
		"operations": map[string]any{
			"addTags": []string{"shoot"},
			"rating":  "5",
		},
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var res struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.Equal(t, count, res.Total)
	assert.Equal(t, count, res.Succeeded)
	assert.Equal(t, 0, res.Failed)

	// Still exactly one audit entry.
	auditRows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 100, Offset: 0})
	require.NoError(t, err)
	bulkAuditCount := 0
	for _, r := range auditRows {
		if r.Event == audit.EventAssetsBulkEdited {
			bulkAuditCount++
		}
	}
	assert.Equal(t, 1, bulkAuditCount)
}
