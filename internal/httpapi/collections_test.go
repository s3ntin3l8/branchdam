package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

type collectionsOut struct {
	Collections []collectionDTO `json:"collections"`
}

type collectionCountOut struct {
	Total int64 `json:"total"`
}

type collectionAssetsOut struct {
	Assets []assetDTO `json:"assets"`
	Total  int64      `json:"total"`
}

var collectionNodeSeq atomic.Int64

func seedCollectionNodes(t *testing.T, database *db.DB, names ...string) []int64 {
	t.Helper()
	ctx := context.Background()
	var ids []int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: fmt.Sprintf("collections-%d", collectionNodeSeq.Add(1)), RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for _, name := range names {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198cccc-0000-7000-8000-%012d", collectionNodeSeq.Add(1)),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids = append(ids, node.ID)
		}
		return nil
	})
	require.NoError(t, err)
	return ids
}

func doCollection(t *testing.T, handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestCollectionsRoutes(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	aliceCookie, aliceID := mintSessionForUser(t, database, userSvc, "alice", false, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	adminCookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, aliceID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	enrichToken, _, err := patSvc.Mint(ctx, aliceID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	seedCollectionNodes(t, database, "lisbon-harbour.jpg", "lisbon-tram.jpg", "porto-bridge.jpg")

	create := func(cookie, body string) *httptest.ResponseRecorder {
		return doCollection(t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", cookie, []byte(body)))
	}

	// Alice saves a private and a shared collection. limit/offset/sort are
	// stripped; zero-valued filters are dropped.
	rr := create(aliceCookie, `{"name":"  Lisbon ","query":{"q":"lisbon","limit":10,"offset":5,"sort":"name_asc","unlinkedOnly":false}}`)
	require.Equal(t, http.StatusOK, rr.Code, "create: %s", rr.Body.String())
	var private collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &private))
	assert.Equal(t, "Lisbon", private.Name)
	assert.Equal(t, map[string]any{"q": "lisbon"}, private.Query)
	assert.False(t, private.Shared)
	assert.Equal(t, aliceID, private.OwnerUserID)
	assert.Equal(t, "alice", private.OwnerName)

	rr = create(aliceCookie, fmt.Sprintf(`{"name":"Alice uploads","query":{"uploadedByUserId":%d},"shared":true}`, aliceID))
	require.Equal(t, http.StatusOK, rr.Code, "create shared: %s", rr.Body.String())
	var shared collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &shared))
	assert.True(t, shared.Shared)
	assert.Equal(t, map[string]any{"uploadedByUserId": float64(aliceID)}, shared.Query)

	// Names are unique per owner, case-insensitively.
	rr = create(aliceCookie, `{"name":"lisbon","query":{}}`)
	assert.Equal(t, http.StatusConflict, rr.Code, "dup: %s", rr.Body.String())
	// ... but another user may reuse one.
	rr = create(bobCookie, `{"name":"Lisbon","query":{"q":"tram"}}`)
	require.Equal(t, http.StatusOK, rr.Code, "bob create: %s", rr.Body.String())
	var bobs collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bobs))

	t.Run("invalid queries are 422", func(t *testing.T) {
		for _, body := range []string{
			`{"name":"x","query":{"bogus":"1"}}`,
			`{"name":"x","query":{"q":"` + strings.Repeat("a", 257) + `"}}`,
			`{"name":"x","query":{"storageLocationId":1.5}}`,
			`{"name":"x","query":{"storageLocationId":-1}}`,
			`{"name":"x","query":{"storageLocationId":"3"}}`,
			`{"name":"x","query":{"unlinkedOnly":"yes"}}`,
			`{"name":"x","query":{"tag":"a/b"}}`,
			`{"name":"   ","query":{}}`,
		} {
			rr := create(aliceCookie, body)
			assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%s: %s", body, rr.Body.String())
		}
	})

	t.Run("invalid metadata filters are rejected on create and update", func(t *testing.T) {
		for _, tc := range []struct {
			query  string
			detail string
		}{
			{`{"capturedFrom":"not-a-date"}`, "capturedFrom must be an RFC 3339 date-time"},
			{`{"capturedFrom":"2025-07-01T00:00:00Z","capturedTo":"2025-06-01T00:00:00Z"}`, "capturedTo must be after capturedFrom"},
			{`{"minRating":9}`, "minRating must be <= 5"},
		} {
			body := fmt.Sprintf(`{"name":"Invalid metadata","query":%s}`, tc.query)
			update := withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", private.ID), aliceCookie, []byte(body))
			for _, rr := range []*httptest.ResponseRecorder{create(aliceCookie, body), doCollection(t, handler, update)} {
				assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%s: %s", tc.query, rr.Body.String())
				var problem huma.ErrorModel
				require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &problem))
				assert.Contains(t, problem.Detail, tc.detail)
			}
		}
	})

	t.Run("list is own plus shared, no counts", func(t *testing.T) {
		alice := getJSON[collectionsOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/collections", aliceCookie, nil))
		require.Len(t, alice.Collections, 2)
		assert.Equal(t, "Alice uploads", alice.Collections[0].Name)
		assert.Equal(t, "Lisbon", alice.Collections[1].Name)
		assert.Equal(t, private.ID, alice.Collections[1].ID)

		bob := getJSON[collectionsOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/collections", bobCookie, nil))
		ids := []int64{}
		for _, c := range bob.Collections {
			ids = append(ids, c.ID)
		}
		assert.ElementsMatch(t, []int64{shared.ID, bobs.ID}, ids)

		raw := doCollection(t, handler, withSessionCookie(http.MethodGet, "/api/v1/collections", aliceCookie, nil))
		assert.NotContains(t, raw.Body.String(), "total")
		assert.NotContains(t, raw.Body.String(), "count")
	})

	t.Run("count equals assets total and follows new footage", func(t *testing.T) {
		countURL := fmt.Sprintf("/api/v1/collections/%d/count", private.ID)
		assetsURL := fmt.Sprintf("/api/v1/collections/%d/assets?limit=1&sort=name_asc", private.ID)
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, countURL, aliceCookie, nil))
		page := getJSON[collectionAssetsOut](t, handler, withSessionCookie(http.MethodGet, assetsURL, aliceCookie, nil))
		assert.Equal(t, int64(2), count.Total)
		assert.Equal(t, count.Total, page.Total)
		require.Len(t, page.Assets, 1, "the request's limit applies")
		assert.Equal(t, "lisbon-harbour.jpg", page.Assets[0].FileName, "the request's sort applies")

		seedCollectionNodes(t, database, "lisbon-castle.jpg")
		count = getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, countURL, aliceCookie, nil))
		page = getJSON[collectionAssetsOut](t, handler, withSessionCookie(http.MethodGet, assetsURL, aliceCookie, nil))
		assert.Equal(t, int64(3), count.Total)
		assert.Equal(t, count.Total, page.Total)

		rr := doCollection(t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/assets?sort=bogus", private.ID), aliceCookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
	})

	t.Run("a private collection of another user is 404", func(t *testing.T) {
		for _, req := range []*http.Request{
			withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", private.ID), bobCookie, nil),
			withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/assets", private.ID), bobCookie, nil),
			withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", private.ID), bobCookie, []byte(`{"name":"mine","query":{}}`)),
			withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", private.ID), bobCookie, nil),
			withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", private.ID), adminCookie, nil),
			withSessionCookie(http.MethodGet, "/api/v1/collections/99999/count", aliceCookie, nil),
		} {
			rr := doCollection(t, handler, req)
			assert.Equal(t, http.StatusNotFound, rr.Code, "%s %s: %s", req.Method, req.URL, rr.Body.String())
		}
	})

	t.Run("a shared collection is readable, not writable, by others", func(t *testing.T) {
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", shared.ID), bobCookie, nil))
		assert.Equal(t, int64(0), count.Total, "uploadedByUserId is the literal id, the same for every reader")
		rr := doCollection(t, handler, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", shared.ID), bobCookie, []byte(`{"name":"mine","query":{}}`)))
		assert.Equal(t, http.StatusForbidden, rr.Code, "put: %s", rr.Body.String())
		rr = doCollection(t, handler, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", shared.ID), bobCookie, nil))
		assert.Equal(t, http.StatusForbidden, rr.Code, "delete: %s", rr.Body.String())
		rr = doCollection(t, handler, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", shared.ID), adminCookie, []byte(`{"name":"mine","query":{}}`)))
		assert.Equal(t, http.StatusForbidden, rr.Code, "admin may delete, not edit: %s", rr.Body.String())
	})

	t.Run("assistants read but never write", func(t *testing.T) {
		rr := doCollection(t, handler, bearerJSON(http.MethodGet, "/api/v1/collections", readToken, ""))
		require.Equal(t, http.StatusOK, rr.Code, "read token list: %s", rr.Body.String())
		rr = doCollection(t, handler, bearerJSON(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", private.ID), readToken, ""))
		require.Equal(t, http.StatusOK, rr.Code, "read token count: %s", rr.Body.String())
		for _, req := range []*http.Request{
			bearerJSON(http.MethodPost, "/api/v1/collections", readToken, `{"name":"bot","query":{}}`),
			bearerJSON(http.MethodPost, "/api/v1/collections", enrichToken, `{"name":"bot","query":{}}`),
			bearerJSON(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", private.ID), enrichToken, `{"name":"bot","query":{}}`),
			bearerJSON(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", private.ID), enrichToken, ""),
		} {
			rr := doCollection(t, handler, req)
			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, "%s %s: %s", req.Method, req.URL, rr.Body.String())
		}
	})

	t.Run("owner updates, admin deletes a shared one", func(t *testing.T) {
		rr := doCollection(t, handler, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", private.ID), aliceCookie,
			[]byte(`{"name":"Lisbon trams","query":{"q":"tram"},"shared":true}`)))
		require.Equal(t, http.StatusOK, rr.Code, "put: %s", rr.Body.String())
		var updated collectionDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &updated))
		assert.Equal(t, "Lisbon trams", updated.Name)
		assert.True(t, updated.Shared)
		assert.Equal(t, map[string]any{"q": "tram"}, updated.Query)

		rr = doCollection(t, handler, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", shared.ID), adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "admin delete: %s", rr.Body.String())
		rr = doCollection(t, handler, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", bobs.ID), bobCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "owner delete: %s", rr.Body.String())
		rr = doCollection(t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", shared.ID), aliceCookie, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code)
	})

	var events []string
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 50})
	require.NoError(t, err)
	for _, r := range rows {
		events = append(events, r.Event)
	}
	assert.Subset(t, events, []string{"collection.created", "collection.updated", "collection.deleted"})
}

func TestMCPCollections(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	aliceCookie, aliceID := mintSessionForUser(t, database, userSvc, "alice", false, "local")
	bobCookie, bobID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	aliceRead, _, err := patSvc.Mint(ctx, aliceID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	bobRead, _, err := patSvc.Mint(ctx, bobID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	_, adminID := mintSessionForUser(t, database, userSvc, "carol", true, "local")
	reviewOnly, _, err := patSvc.Mint(ctx, adminID, "review", []string{"mcp:review"}, 0)
	require.NoError(t, err)

	seedCollectionNodes(t, database, "lisbon-harbour.jpg", "lisbon-tram.jpg", "porto-bridge.jpg")
	rr := doCollection(t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", aliceCookie, []byte(`{"name":"Lisbon","query":{"q":"lisbon"}}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var private collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &private))
	rr = doCollection(t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", bobCookie, []byte(`{"name":"Porto","query":{"q":"porto"},"shared":true}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var bobShared collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bobShared))

	session := dialMCP(t, handler, aliceRead)
	list := callMCP(t, session, "list_collections", map[string]any{})
	require.False(t, list.IsError, mcpText(list))
	cols := structuredSlice(t, list, "collections")
	require.Len(t, cols, 2)
	assert.Equal(t, "Lisbon", cols[0]["name"])
	assert.Equal(t, "Porto", cols[1]["name"])
	assert.Contains(t, mcpText(list), "2 collections")

	assets := callMCP(t, session, "get_collection_assets", map[string]any{"id": private.ID, "sort": "name_desc"})
	require.False(t, assets.IsError, mcpText(assets))
	got := structuredSlice(t, assets, "assets")
	require.Len(t, got, 2)
	assert.Equal(t, "lisbon-tram.jpg", got[0]["fileName"])
	assert.Equal(t, float64(2), structuredMap(t, assets)["total"])

	shared := callMCP(t, session, "get_collection_assets", map[string]any{"id": bobShared.ID})
	require.False(t, shared.IsError, mcpText(shared))
	assert.Len(t, structuredSlice(t, shared, "assets"), 1)

	bad := callMCP(t, session, "get_collection_assets", map[string]any{"id": private.ID, "sort": "bogus"})
	assert.True(t, bad.IsError)

	// Bob's token sees only his own and shared collections.
	bobSession := dialMCP(t, handler, bobRead)
	hidden := callMCP(t, bobSession, "get_collection_assets", map[string]any{"id": private.ID})
	require.True(t, hidden.IsError)
	assert.Contains(t, mcpText(hidden), "not found")
	bobList := structuredSlice(t, callMCP(t, bobSession, "list_collections", map[string]any{}), "collections")
	require.Len(t, bobList, 1)
	assert.Equal(t, "Porto", bobList[0]["name"])

	reviewSession := dialMCP(t, handler, reviewOnly)
	denied := callMCP(t, reviewSession, "list_collections", map[string]any{})
	require.True(t, denied.IsError)
	assert.Contains(t, mcpText(denied), "mcp:read")
}

func TestCollectionSmartSearch(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "smartuser", false, "local")
	ids := seedCollectionNodes(t, database, "coast-best.jpg", "coast-good.jpg", "coast-unscored.jpg", "inland.jpg")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 2}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder {
		return &fakeCLIP{}
	})
	for i, score := range map[int]float64{0: 0.9, 1: 0.8, 3: 0.99} {
		require.NoError(t, idx.Set(model, ids[i], []smartsearch.Frame{{Vec: scoreVec(score)}}))
	}

	handler := srv.Handler()
	const path = "/api/v1/collections"
	get := func(suffix string) *http.Request {
		return withSessionCookie(http.MethodGet, path+suffix, cookie, nil)
	}
	for _, body := range []string{
		`{"name":"Coast","query":{"smart":"beach","q":"coast"}}`,
		`{"name":"Unlinked coast","query":{"smart":"beach","q":"coast","graphStatus":"UNLINKED"}}`,
	} {
		rr := doCollection(t, handler, withSessionCookie(http.MethodPost, path, cookie, []byte(body)))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var saved collectionDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &saved))
		assert.Equal(t, "beach", saved.Query["smart"])
		assert.True(t, saved.QueryValid)

		prefix := fmt.Sprintf("/%d", saved.ID)
		out := getJSON[collectionAssetsOut](t, handler, get(prefix+"/assets"))
		require.Len(t, out.Assets, 2)
		assert.Equal(t, ids[0], out.Assets[0].ID)
		assert.Equal(t, ids[1], out.Assets[1].ID)
		require.NotNil(t, out.Assets[0].SmartMatch)

		page := getJSON[collectionAssetsOut](t, handler, get(prefix+"/assets?sort=name_desc&limit=1"))
		require.Len(t, page.Assets, 1)
		assert.Equal(t, ids[1], page.Assets[0].ID)
		count := getJSON[collectionCountOut](t, handler, get(prefix+"/count"))
		assert.EqualValues(t, 2, count.Total)
		assert.Equal(t, count.Total, out.Total)
		assert.Equal(t, count.Total, page.Total)

		cfg.Enabled = false
		for _, suffix := range []string{"/assets", "/count"} {
			rr := doCollection(t, handler, get(prefix+suffix))
			require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "smartSearch.enabled")
		}
		listed := getJSON[collectionsOut](t, handler, get(""))
		assert.Contains(t, listed.Collections, saved)
		cfg.Enabled = true
	}
}

func TestValidateListParams(t *testing.T) {
	t.Parallel()
	// Every ListAssetsInput query param except paging and sort is a collection
	// filter. When the list grows a filter, this checks that it can be stored.
	// Filters whose rules reject an arbitrary "x" get a valid sample.
	samples := map[string]any{
		"capturedFrom":   "2025-06-01T00:00:00Z",
		"capturedTo":     "2025-07-01T00:00:00Z",
		"addedFrom":      "2025-06-01T00:00:00Z",
		"addedTo":        "2025-07-01T00:00:00Z",
		"mediaType":      "video",
		"graphStatus":    "LINKED",
		"lifecycleState": "TRASHED",
		"minDuration":    float64(0),
		"maxDuration":    float64(30),
		"minAltitude":    "10",
		"maxAltitude":    "100",
		"hdr":            "hlg",
		"colorProfile":   "log",
		"orientation":    "landscape",
		"fps":            "29.97",
		"pick":           "pick",
		"origin":         "mobile",
		"published":      "yes",
	}
	rt := reflect.TypeOf(ListAssetsInput{})
	for i := range rt.NumField() {
		name := strings.Split(rt.Field(i).Tag.Get("query"), ",")[0]
		if name == "" || listParamsUnstored[name] {
			continue
		}
		var v any
		switch rt.Field(i).Type.Kind() {
		case reflect.String:
			v = "x"
		case reflect.Bool:
			v = true
		case reflect.Int64:
			v = float64(3)
		case reflect.Slice:
			if rt.Field(i).Type.Elem().Kind() == reflect.String {
				v = "x"
			} else {
				v = float64(3)
			}
		}
		if sample, ok := samples[name]; ok {
			v = sample
		}
		in, err := validateListParams(map[string]any{name: v})
		require.NoError(t, err, name)
		expected := reflect.ValueOf(in).Field(i).Interface()
		if bound, ok := expected.(durationParam); ok {
			expected = bound.Int64
		}
		if rv := reflect.ValueOf(expected); rv.Kind() == reflect.Slice && rv.Len() == 1 {
			expected = rv.Index(0).Interface()
		}
		assert.Equal(t, map[string]any{name: expected}, listParamsMap(in), name)
	}

	smart := strings.Repeat("é", 256)
	in, err := validateListParams(map[string]any{"smart": smart})
	require.NoError(t, err)
	assert.Equal(t, smart, in.Smart)

	in, err = validateListParams(map[string]any{"limit": float64(9), "offset": float64(2), "sort": "bogus", "person": "Anna"})
	require.NoError(t, err)
	assert.Zero(t, in.Limit)
	assert.Zero(t, in.Offset)
	assert.Empty(t, in.Sort)
	assert.Equal(t, map[string]any{"person": "Anna"}, listParamsMap(in))

	for _, params := range []map[string]any{
		{"minRating": float64(9)},
		{"capturedFrom": "2025-06-01"},
		{"capturedFrom": "2025-07-01T00:00:00Z", "capturedTo": "2025-06-01T00:00:00Z"},
		{"label": strings.Repeat("l", 65)},
		{"person": strings.Repeat("p", 129)},
		{"tag": strings.Repeat("t", 65)},
		{"uploadedByUserId": "1"},
		{"unlinkedOnly": float64(1)},
		{"smart": strings.Repeat("é", 257)},
	} {
		_, err := validateListParams(params)
		assert.Error(t, err, "%v", params)
	}

	assert.True(t, knownAssetSort(""))
	assert.True(t, knownAssetSort("captured_desc"))
	assert.False(t, knownAssetSort("bogus"))

	// CollectionAssetsInput.Sort is a hand copy of ListAssetsInput.Sort's
	// enum (Huma needs it as a literal tag); a sort added to the list must
	// be added to the collection route too.
	listSort, ok := reflect.TypeFor[ListAssetsInput]().FieldByName("Sort")
	require.True(t, ok)
	collSort, ok := reflect.TypeFor[CollectionAssetsInput]().FieldByName("Sort")
	require.True(t, ok)
	assert.Equal(t, listSort.Tag.Get("enum"), collSort.Tag.Get("enum"))
}

// TestCollectionDTOQueryValid: a stored query that no longer decodes or
// validates is flagged on the list DTO rather than shown as "All assets".
func TestCollectionDTOQueryValid(t *testing.T) {
	t.Parallel()
	dto := func(query string) collectionDTO {
		return toCollectionDTO(sqlcgen.GetVisibleSavedSearchRow{ID: 1, UserID: 1, Name: "n", QueryJson: query, OwnerName: "a"})
	}
	assert.True(t, dto(`{"person":"Anna"}`).QueryValid)
	assert.True(t, dto(`{}`).QueryValid)
	bad := dto(`{"minRating":9}`)
	assert.False(t, bad.QueryValid)
	assert.Equal(t, map[string]any{"minRating": float64(9)}, bad.Query)
	broken := dto(`[1]`)
	assert.False(t, broken.QueryValid)
	assert.Equal(t, map[string]any{}, broken.Query)
}

func TestCollectionsCameraMakeRoundTrip(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	aliceCookie, _ := mintSessionForUser(t, database, userSvc, "alice", false, "local")

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "col-make-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198cccc-0000-7000-8000-000000000901", StorageLocationID: loc.ID,
			FilePath: "/archive/dji.mp4", FileName: "dji.mp4", FileExt: "mp4",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "DJI", Valid: true},
		}); err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198cccc-0000-7000-8000-000000000902", StorageLocationID: loc.ID,
			FilePath: "/archive/sony.jpg", FileName: "sony.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Sony", Valid: true},
		})
		return err
	})
	require.NoError(t, err)

	rr := doCollection(t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", aliceCookie, []byte(`{"name":"DJI","query":{"cameraMake":"DJI"}}`)))
	require.Equal(t, http.StatusOK, rr.Code, "create: %s", rr.Body.String())
	var col collectionDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &col))
	assert.Equal(t, map[string]any{"cameraMake": "DJI"}, col.Query)

	rrCount := doCollection(t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", col.ID), aliceCookie, nil))
	require.Equal(t, http.StatusOK, rrCount.Code)
	var countOut collectionCountOut
	require.NoError(t, json.Unmarshal(rrCount.Body.Bytes(), &countOut))
	assert.Equal(t, int64(1), countOut.Total)

	rrAssets := doCollection(t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/assets", col.ID), aliceCookie, nil))
	require.Equal(t, http.StatusOK, rrAssets.Code)
	var assetsOut collectionAssetsOut
	require.NoError(t, json.Unmarshal(rrAssets.Body.Bytes(), &assetsOut))
	require.Len(t, assetsOut.Assets, 1)
	assert.Equal(t, "DJI", assetsOut.Assets[0].CameraMake)
}
