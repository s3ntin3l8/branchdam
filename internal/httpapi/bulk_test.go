package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestBulkAssets_ByIDsAndFilter(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
		Total       int   `json:"total"`
		Succeeded   int   `json:"succeeded"`
		Failed      int   `json:"failed"`
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
	assert.Equal(t, count, res.Total)
	assert.Equal(t, count, res.Succeeded)
	assert.Equal(t, 0, res.Failed)
	assert.False(t, res.HasMore)
	assert.Equal(t, int64(0), res.NextAfterID)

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

func TestBulkAssets_UndescribedFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, aliceID := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "undesc", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	ingest := func(name, hash string) int64 {
		t.Helper()
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: hash,
		}}, 0)
		require.NoError(t, err)
		node, err := database.Reader.GetLiveNodeByPath(ctx, root+"/"+name)
		require.NoError(t, err)
		return node.ID
	}

	describedID := ingest("described.jpg", "aaaa111111111111")
	undescribedID := ingest("undescribed.jpg", "bbbb222222222222")

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertAssetDescription(ctx, sqlcgen.UpsertAssetDescriptionParams{
			NodeID: describedID, Text: "Already described", Source: "user", CreatedByUserID: aliceID,
		})
		return err
	}))

	body, _ := json.Marshal(map[string]any{
		"filter":     map[string]any{"undescribed": true},
		"operations": map[string]any{"rating": "2"},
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
	assert.Equal(t, 1, res.Total)
	assert.Equal(t, 1, res.Succeeded)
	assert.Equal(t, 0, res.Failed)

	undescFields, err := database.Reader.ListAssetFields(ctx, undescribedID)
	require.NoError(t, err)
	require.Len(t, undescFields, 1)
	assert.Equal(t, "rating", undescFields[0].Field)
	assert.Equal(t, "2", undescFields[0].Value)

	descFields, err := database.Reader.ListAssetFields(ctx, describedID)
	require.NoError(t, err)
	assert.Empty(t, descFields, "described asset must be left untouched by undescribed:true filter")
}

func TestBulkAssets_FilterCursorPaginationAndInheritCap(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "paged", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	const count = 550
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

	type bulkResp struct {
		Total       int   `json:"total"`
		Succeeded   int   `json:"succeeded"`
		Failed      int   `json:"failed"`
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}

	// Page 1: 500 nodes.
	body1, _ := json.Marshal(map[string]any{
		"filter":     map[string]any{"storageLocationId": locID},
		"operations": map[string]any{"rating": "3"},
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body1))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res1 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res1))
	assert.Equal(t, maxBulkFilterBatch, res1.Total)
	assert.Equal(t, maxBulkFilterBatch, res1.Succeeded)
	assert.True(t, res1.HasMore)
	assert.Positive(t, res1.NextAfterID)

	// Page 2: remaining 50 nodes.
	body2, _ := json.Marshal(map[string]any{
		"filter":     map[string]any{"storageLocationId": locID},
		"afterId":    res1.NextAfterID,
		"operations": map[string]any{"rating": "3"},
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body2))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res2 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res2))
	assert.Equal(t, 50, res2.Total)
	assert.Equal(t, 50, res2.Succeeded)
	assert.False(t, res2.HasMore)
	assert.Equal(t, int64(0), res2.NextAfterID)

	// inheritMetadata caps each batch to maxBulkInheritBatch (50).
	inheritBody, _ := json.Marshal(map[string]any{
		"filter":     map[string]any{"storageLocationId": locID},
		"operations": map[string]any{"inheritMetadata": true},
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, inheritBody))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var inheritRes bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &inheritRes))
	assert.Equal(t, maxBulkInheritBatch, inheritRes.Total)
	assert.True(t, inheritRes.HasMore)
	assert.Positive(t, inheritRes.NextAfterID)
}

func TestBulkAssets_AuditWrittenOnCancelledContext(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "cancel", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	const count = 400
	results := make([]pipeline.Result, count)
	for i := range count {
		name := fmt.Sprintf("cancel_%03d.jpg", i)
		results[i] = pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: fmt.Sprintf("%016x", i+1),
		}
	}
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	ids, err := database.Reader.ListMediaNodeIDsFiltered(ctx, sqlcgen.ListMediaNodeIDsFilteredParams{
		StorageLocationID: sql.NullString{String: fmt.Sprintf("[%d]", locID), Valid: true},
	})
	require.NoError(t, err)
	require.Len(t, ids, count)

	body, _ := json.Marshal(map[string]any{
		"nodeIds":    ids,
		"operations": map[string]any{"rating": "4"},
	})
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body).WithContext(reqCtx)
	rr := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(rr, req)
	}()

	require.Eventually(t, func() bool {
		fs, err := database.Reader.ListAssetFields(ctx, ids[0])
		return err == nil && len(fs) > 0
	}, 2*time.Minute, 2*time.Millisecond)
	cancel()
	<-done

	assert.Equal(t, http.StatusInternalServerError, rr.Code)

	auditRows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 10, Offset: 0})
	require.NoError(t, err)
	var bulkRows []sqlcgen.ListActorAuditRow
	for _, row := range auditRows {
		if row.Event == audit.EventAssetsBulkEdited {
			bulkRows = append(bulkRows, row)
		}
	}
	require.Len(t, bulkRows, 1)
	assert.Contains(t, bulkRows[0].DetailsJson, `"partial":true`)
	assert.Contains(t, bulkRows[0].DetailsJson, `"succeeded":200`)
}

func TestBulkAssets_ExplicitNodeIDsCursorPagination(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "explicit", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	const count = 600
	results := make([]pipeline.Result, count)
	for i := range count {
		name := fmt.Sprintf("exp_%03d.jpg", i)
		results[i] = pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: fmt.Sprintf("%016x", i+1),
		}
	}
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	ids, err := database.Reader.ListMediaNodeIDsFiltered(ctx, sqlcgen.ListMediaNodeIDsFilteredParams{
		StorageLocationID: sql.NullString{String: fmt.Sprintf("[%d]", locID), Valid: true},
	})
	require.NoError(t, err)
	require.Len(t, ids, count)

	// Send unsorted (reversed) IDs to verify sorting + cursor pagination.
	reversed := make([]int64, len(ids))
	for i, id := range ids {
		reversed[len(ids)-1-i] = id
	}

	type bulkResp struct {
		Total       int   `json:"total"`
		Succeeded   int   `json:"succeeded"`
		Failed      int   `json:"failed"`
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}

	body1, _ := json.Marshal(map[string]any{
		"nodeIds":    reversed,
		"operations": map[string]any{"rating": "5"},
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body1))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res1 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res1))
	assert.Equal(t, maxBulkFilterBatch, res1.Total)
	assert.Equal(t, maxBulkFilterBatch, res1.Succeeded)
	assert.True(t, res1.HasMore)
	assert.Positive(t, res1.NextAfterID)

	body2, _ := json.Marshal(map[string]any{
		"nodeIds":    reversed,
		"afterId":    res1.NextAfterID,
		"operations": map[string]any{"rating": "5"},
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body2))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res2 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res2))
	assert.Equal(t, 100, res2.Total)
	assert.Equal(t, 100, res2.Succeeded)
	assert.False(t, res2.HasMore)
	assert.Equal(t, int64(0), res2.NextAfterID)

	for _, id := range ids {
		fs, err := database.Reader.ListAssetFields(ctx, id)
		require.NoError(t, err)
		require.Len(t, fs, 1)
		assert.Equal(t, "5", fs[0].Value)
	}
}

func TestBulkAssets_InheritTimeBudgetPagination(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	srv.bulkInheritTimeBudget = time.Nanosecond
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "budget", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))

	const count = 3
	results := make([]pipeline.Result, count)
	for i := range count {
		name := fmt.Sprintf("bud_%03d.jpg", i)
		results[i] = pipeline.Result{
			Path: root + "/" + name, FileName: name, FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: fmt.Sprintf("%016x", i+1),
		}
	}
	_, err := pipeline.Commit(ctx, database, locID, results, 0)
	require.NoError(t, err)

	ids, err := database.Reader.ListMediaNodeIDsFiltered(ctx, sqlcgen.ListMediaNodeIDsFilteredParams{
		StorageLocationID: sql.NullString{String: fmt.Sprintf("[%d]", locID), Valid: true},
	})
	require.NoError(t, err)
	require.Len(t, ids, count)
	slices.Sort(ids)

	type bulkResp struct {
		Total       int   `json:"total"`
		Succeeded   int   `json:"succeeded"`
		Failed      int   `json:"failed"`
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}

	body1, _ := json.Marshal(map[string]any{
		"nodeIds":    ids,
		"operations": map[string]any{"inheritMetadata": true},
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body1))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res1 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res1))
	assert.Equal(t, 1, res1.Total)
	assert.True(t, res1.HasMore)
	assert.Equal(t, ids[0], res1.NextAfterID)

	body2, _ := json.Marshal(map[string]any{
		"nodeIds":    ids,
		"afterId":    res1.NextAfterID,
		"operations": map[string]any{"inheritMetadata": true},
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body2))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res2 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res2))
	assert.Equal(t, 1, res2.Total)
	assert.True(t, res2.HasMore)
	assert.Equal(t, ids[1], res2.NextAfterID)
}

func TestBulkAssets_CombinedLocationAndInheritTimeBudget(t *testing.T) {
	binDir := t.TempDir()
	writeLogPath := filepath.Join(binDir, "writes.log")
	script := `#!/bin/sh
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  printf '%s\n' "$path" >> "$EXIFTOOL_WRITE_LOG"
  printf 'updated\n' >> "$path"
  echo "1 image files updated"
  exit 0
fi
printf '[{"SourceFile":"%s"}]\n' "$path"
exit 0
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "exiftool"), []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXIFTOOL_WRITE_LOG", writeLogPath)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	srv, database, _, _ := newMCPReviewServer(t)
	srv.bulkInheritTimeBudget = 400 * time.Millisecond
	// Each metadata write costs 250ms of fake time and nothing else costs any,
	// so a slow runner cannot change how many writes fit in the budget.
	srv.bulkInheritNow = func() time.Time {
		log, err := os.ReadFile(writeLogPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("read write log: %v", err)
		}
		return time.Unix(0, 0).Add(time.Duration(bytes.Count(log, []byte("\n"))) * 250 * time.Millisecond)
	}
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	parentPath := filepath.Join(root, "parent.jpg")
	require.NoError(t, os.WriteFile(parentPath, []byte("parent\n"), 0o644))

	const count = 3
	childPaths := make([]string, count)
	for i := range count {
		childPaths[i] = filepath.Join(root, fmt.Sprintf("combo_%03d.jpg", i))
		require.NoError(t, os.WriteFile(childPaths[i], []byte("child\n"), 0o644))
	}

	var locID int64
	ids := make([]int64, count)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "combo-budget", RootPath: root, Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		locID = loc.ID

		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abab-0000-7000-8000-000000000100", StorageLocationID: locID,
			FilePath: parentPath, FileName: "parent.jpg", FileExt: ".jpg",
			SizeBytes: 7, CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		// Warm up geotag's lazy reverse-geocoding index before the timed request.
		if err := geotag.SetUserLocationTx(ctx, q, parent.ID, 48.1, 11.5, adminID); err != nil {
			return err
		}

		for i := range count {
			name := fmt.Sprintf("combo_%03d.jpg", i)
			child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198abab-0000-7000-8000-0000000001%02d", i+1), StorageLocationID: locID,
				FilePath: childPaths[i], FileName: name, FileExt: ".jpg",
				SizeBytes: 6, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[i] = child.ID
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
				Confidence: 0.95, Tier: 2, Resolver: "stem", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	slices.Sort(ids)

	srv.guard = storage.NewGuard([]storage.Location{{ID: locID, Name: "combo-budget", RootPath: root, Tier: "TIER2_EXPORTS"}})
	srv.prober = probe.New()
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Auth:     config.Auth{Mode: "both"},
		Metadata: config.Metadata{AutoInherit: true},
	}}

	type bulkResp struct {
		Total       int   `json:"total"`
		Succeeded   int   `json:"succeeded"`
		Failed      int   `json:"failed"`
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}

	// Combining location + inheritMetadata must advance the cursor monotonically
	// (stopping at ids[1], never overwriting stoppedAtID backward to ids[0]) and
	// run inheritance once per node rather than both auto-inheriting and inheriting.
	body1, _ := json.Marshal(map[string]any{
		"nodeIds": ids,
		"operations": map[string]any{
			"location":        map[string]any{"lat": 48.1, "lon": 11.5},
			"inheritMetadata": true,
		},
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body1))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res1 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res1))
	assert.Equal(t, 2, res1.Total)
	assert.Equal(t, 2, res1.Succeeded)
	assert.Equal(t, 0, res1.Failed)
	assert.True(t, res1.HasMore)
	assert.Equal(t, ids[1], res1.NextAfterID)

	rawLog, err := os.ReadFile(writeLogPath)
	require.NoError(t, err)
	writes := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	assert.Equal(t, []string{childPaths[0], childPaths[1]}, writes)

	body2, _ := json.Marshal(map[string]any{
		"nodeIds": ids,
		"afterId": res1.NextAfterID,
		"operations": map[string]any{
			"location":        map[string]any{"lat": 48.1, "lon": 11.5},
			"inheritMetadata": true,
		},
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body2))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var res2 bulkResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res2))
	assert.Equal(t, 1, res2.Total)
	assert.Equal(t, 1, res2.Succeeded)
	assert.Equal(t, 0, res2.Failed)
	assert.False(t, res2.HasMore)
	assert.Equal(t, int64(0), res2.NextAfterID)

	rawLog, err = os.ReadFile(writeLogPath)
	require.NoError(t, err)
	writes = strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	assert.Equal(t, childPaths, writes)
}

func TestBulkAssets_HasMetadataConflictsFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()

	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var conflictedID, cleanID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		for name, dst := range map[string]*int64{"conflicted.jpg": &conflictedID, "clean.jpg": &cleanID} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          name,
				StorageLocationID: loc.ID,
				FilePath:          loc.RootPath + "/" + name,
				FileName:          name,
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			*dst = node.ID
		}
		return nil
	}))

	require.NoError(t, pipeline.PersistExifMetadata(ctx, database, conflictedID, &probe.ExifResult{
		Raw:               map[string]string{"XMP:Rating": "1"},
		MetadataConflicts: map[string]probe.MetadataConflict{"rating": {Embedded: "5", Sidecar: "1"}},
	}, srv.log))

	type bulkResp struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}

	// Both the search path (no lifecycle/location filter) and the filtered path
	// (with lifecycleState) must honor hasMetadataConflicts and leave clean.jpg untouched.
	for _, tc := range []struct {
		name   string
		filter map[string]any
		ops    map[string]any
	}{
		{
			name:   "search path",
			filter: map[string]any{"hasMetadataConflicts": true},
			ops:    map[string]any{"label": "Red"},
		},
		{
			name:   "filtered path",
			filter: map[string]any{"hasMetadataConflicts": true, "lifecycleState": "ACTIVE"},
			ops:    map[string]any{"rating": "4"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"filter":     tc.filter,
				"operations": tc.ops,
			})
			require.NoError(t, err)
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, body))
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

			var res bulkResp
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
			assert.Equal(t, 1, res.Total)
			assert.Equal(t, 1, res.Succeeded)
			assert.Equal(t, 0, res.Failed)
		})
	}

	userFields := func(nodeID int64) map[string]string {
		t.Helper()
		rows, err := database.Reader.ListAssetFields(ctx, nodeID)
		require.NoError(t, err)
		out := make(map[string]string)
		for _, r := range rows {
			if r.Source == "user" {
				out[r.Field] = r.Value
			}
		}
		return out
	}

	assert.Equal(t, map[string]string{"label": "Red", "rating": "4"}, userFields(conflictedID))
	assert.Empty(t, userFields(cleanID))
}

func TestBulkAssetFilter_ParityWithListAssetsInput(t *testing.T) {
	t.Parallel()
	listOnly := map[string]bool{
		"limit":  true,
		"offset": true,
		"sort":   true,
		// A view setting: a bulk filter covers folded versions too.
		"stack": true,
		// Grouping orders the list; it selects nothing.
		"groupBy":     true,
		"tzOffsetMin": true,
		// Which person section is being loaded; bulk filters take person.
		"personId": true,
	}

	listTags := make(map[string]bool)
	listType := reflect.TypeOf(ListAssetsInput{})
	for i := 0; i < listType.NumField(); i++ {
		tag := listType.Field(i).Tag.Get("query")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if !listOnly[name] {
			listTags[name] = true
		}
	}

	bulkTags := make(map[string]bool)
	bulkType := reflect.TypeOf(BulkAssetFilter{})
	for i := 0; i < bulkType.NumField(); i++ {
		tag := bulkType.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		bulkTags[name] = true
	}

	assert.Equal(t, listTags, bulkTags, "BulkAssetFilter json tags must match ListAssetsInput query tags (excluding limit/offset/sort)")
}

func TestBulkAssets_TextFields(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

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
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: hash, CameraModel: camera,
		}
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{r}, 0)
		require.NoError(t, err)
		node, err := database.Reader.GetLiveNodeByPath(ctx, root+"/"+name)
		require.NoError(t, err)
		return node.ID
	}
	id1 := ingest("a.jpg", "Sony A7IV", "1111111111111111")
	id2 := ingest("b.jpg", "Sony A7IV", "2222222222222222")
	id3 := ingest("c.jpg", "Sony A7IV", "3333333333333333")
	id4 := ingest("d.jpg", "Canon R5", "4444444444444444")

	post := func(body map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, b))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	}
	fieldsOf := func(id int64) map[string]sqlcgen.AssetField {
		t.Helper()
		rows, err := database.Reader.ListAssetFields(ctx, id)
		require.NoError(t, err)
		m := map[string]sqlcgen.AssetField{}
		for _, f := range rows {
			m[f.Field] = f
		}
		return m
	}

	// Set creator and copyright (and title) on three assets by ids.
	post(map[string]any{
		"nodeIds": []int64{id1, id2, id3},
		"operations": map[string]any{
			"creator": "  Ada Lovelace ", "copyright": "© 2026 Ada", "title": "Harbour",
		},
	})
	for _, id := range []int64{id1, id2, id3} {
		f := fieldsOf(id)
		assert.Equal(t, "Ada Lovelace", f["creator"].Value)
		assert.Equal(t, "© 2026 Ada", f["copyright"].Value)
		assert.Equal(t, "Harbour", f["title"].Value)
		assert.Equal(t, "user", f["creator"].Source)
	}

	// An empty string clears just that field on one asset.
	post(map[string]any{"nodeIds": []int64{id1}, "operations": map[string]any{"copyright": ""}})
	f := fieldsOf(id1)
	assert.NotContains(t, f, "copyright")
	assert.Equal(t, "Ada Lovelace", f["creator"].Value)
	assert.Equal(t, "© 2026 Ada", fieldsOf(id2)["copyright"].Value)

	// The route reflects the same state: copyright cleared on id1, kept on id2.
	effective := func(id int64) map[string]string {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/fields", id), adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var resp struct {
			Fields []struct {
				Field     string `json:"field"`
				Effective *struct {
					Value string `json:"value"`
				} `json:"effective"`
			} `json:"fields"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		m := map[string]string{}
		for _, f := range resp.Fields {
			if f.Effective != nil {
				m[f.Field] = f.Effective.Value
			}
		}
		return m
	}
	assert.NotContains(t, effective(id1), "copyright")
	assert.Equal(t, "Ada Lovelace", effective(id1)["creator"])
	assert.Equal(t, "© 2026 Ada", effective(id2)["copyright"])

	// Filter mode reaches every matching asset and leaves others alone.
	post(map[string]any{
		"filter":     map[string]any{"cameraModel": "Sony A7IV"},
		"operations": map[string]any{"creator": "Grace Hopper"},
	})
	for _, id := range []int64{id1, id2, id3} {
		assert.Equal(t, "Grace Hopper", fieldsOf(id)["creator"].Value)
	}
	assert.NotContains(t, fieldsOf(id4), "creator")

	// Over-long values are refused like on the single-asset route.
	b, _ := json.Marshal(map[string]any{"nodeIds": []int64{id1}, "operations": map[string]any{"title": strings.Repeat("x", 5000)}})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, b))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
}
