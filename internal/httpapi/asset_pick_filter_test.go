package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
)

func TestAssetPickFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	nodeIDs := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		specs := []struct {
			name string
			make string
			lat  float64
			lon  float64
		}{
			{"picked.jpg", "Canon", 48.10, 11.50},
			{"rejected.jpg", "Canon", 48.11, 11.51},
			{"unpicked.jpg", "Canon", 48.12, 11.52},
			{"overridden.jpg", "Canon", 48.13, 11.53},
			{"null-newer.jpg", "Sony", 48.14, 11.54},
		}
		for _, sp := range specs {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID,
				NodeUuid:          "uuid-pick-" + sp.name,
				FilePath:          loc.RootPath + "/" + sp.name,
				FileName:          sp.name,
				FileExt:           ".jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
				CameraMake:        sql.NullString{String: sp.make, Valid: true},
			})
			if err != nil {
				return err
			}
			nodeIDs[sp.name] = n.ID
			if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: n.ID, Lat: sp.lat, Lon: sp.lon, Source: "exif", GeocoderVersion: 1,
			}); err != nil {
				return err
			}
		}

		annotate := func(app, cat, name string, pick sql.NullString, rating sql.NullInt64) error {
			_, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
				App: app, CatalogKey: cat, NodeID: nodeIDs[name],
				Pick: pick, Rating: rating,
			})
			return err
		}
		pickVal := sql.NullString{String: "pick", Valid: true}
		rejectVal := sql.NullString{String: "reject", Valid: true}
		noPick := sql.NullString{}
		noRating := sql.NullInt64{}

		if err := annotate("lightroom", "cat1", "picked.jpg", pickVal, noRating); err != nil {
			return err
		}
		if err := annotate("lightroom", "cat1", "rejected.jpg", rejectVal, noRating); err != nil {
			return err
		}
		// Rating-only annotation on unpicked.jpg must match neither pick nor reject.
		if err := annotate("lightroom", "cat1", "unpicked.jpg", noPick, sql.NullInt64{Int64: 3, Valid: true}); err != nil {
			return err
		}
		// Older catalog picks overridden.jpg; newer revision rejects it.
		if err := annotate("lightroom", "cat1", "overridden.jpg", pickVal, noRating); err != nil {
			return err
		}
		if err := annotate("luminar-neo", "cat2", "overridden.jpg", rejectVal, noRating); err != nil {
			return err
		}
		// Older catalog picks null-newer.jpg; newer catalog has no pick flag.
		if err := annotate("lightroom", "cat1", "null-newer.jpg", pickVal, noRating); err != nil {
			return err
		}
		if err := annotate("luminar-neo", "cat2", "null-newer.jpg", noPick, sql.NullInt64{Int64: 5, Valid: true}); err != nil {
			return err
		}
		// The catalog's effective picks, as the snapshot projection writes
		// them (internal/catalog; the recency rule is its test's subject).
		ids := make([]int64, 0, len(specs))
		want := map[int64]map[string]string{}
		for _, sp := range specs {
			ids = append(ids, nodeIDs[sp.name])
		}
		for name, v := range map[string]string{
			"picked.jpg": "pick", "rejected.jpg": "reject", "overridden.jpg": "reject", "null-newer.jpg": "pick",
		} {
			want[nodeIDs[name]] = map[string]string{fields.Pick: v}
		}
		_, err = fields.SetCatalogTx(ctx, q, ids, want)
		return err
	}))

	listNames := func(rawQuery string) (int, []string, string) {
		t.Helper()
		req := withSessionCookie(http.MethodGet, "/api/v1/assets?"+rawQuery, adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			return rr.Code, nil, rr.Body.String()
		}
		var out struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		names := make([]string, len(out.Assets))
		for i, a := range out.Assets {
			names[i] = a.FileName
		}
		assert.Equal(t, int64(len(out.Assets)), out.Total)
		return rr.Code, names, rr.Body.String()
	}

	t.Run("list route filters by effective pick", func(t *testing.T) {
		code, names, body := listNames("pick=pick")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"picked.jpg", "null-newer.jpg"}, names)

		code, names, body = listNames("pick=reject")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"rejected.jpg", "overridden.jpg"}, names)

		// Repeated any-of pick matches both effective picks and rejects, excluding unpicked.
		code, names, body = listNames("pick=pick&pick=reject")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"picked.jpg", "rejected.jpg", "overridden.jpg", "null-newer.jpg"}, names)

		// Filtered query path (with cameraMake) also honours pick and repeated pick.
		code, names, body = listNames("pick=pick&cameraMake=Canon")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"picked.jpg"}, names)

		code, names, body = listNames("pick=pick&pick=reject&cameraMake=Canon")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"picked.jpg", "rejected.jpg", "overridden.jpg"}, names)

		// Invalid value in single or repeated parameter returns 400.
		code, _, body = listNames("pick=maybe")
		assert.Equal(t, http.StatusBadRequest, code, body)
		code, _, body = listNames("pick=pick&pick=maybe")
		assert.Equal(t, http.StatusBadRequest, code, body)
	})

	t.Run("map route honours pick", func(t *testing.T) {
		req := withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=11.0,48.0,12.0,49.0&zoom=15&pick=pick", adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		var points []locationPointDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &points))
		var ids []int64
		for _, p := range points {
			if p.AssetID != nil {
				ids = append(ids, *p.AssetID)
			}
		}
		assert.ElementsMatch(t, []int64{nodeIDs["picked.jpg"], nodeIDs["null-newer.jpg"]}, ids)

		reqBoth := withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=11.0,48.0,12.0,49.0&zoom=15&pick=pick&pick=reject", adminCookie, nil)
		rrBoth := httptest.NewRecorder()
		handler.ServeHTTP(rrBoth, reqBoth)
		require.Equal(t, http.StatusOK, rrBoth.Code, rrBoth.Body.String())
		var bothPoints []locationPointDTO
		require.NoError(t, json.Unmarshal(rrBoth.Body.Bytes(), &bothPoints))
		var bothIDs []int64
		for _, p := range bothPoints {
			if p.AssetID != nil {
				bothIDs = append(bothIDs, *p.AssetID)
			}
		}
		assert.ElementsMatch(t, []int64{nodeIDs["picked.jpg"], nodeIDs["rejected.jpg"], nodeIDs["overridden.jpg"], nodeIDs["null-newer.jpg"]}, bothIDs)

		reqBad := withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=11.0,48.0,12.0,49.0&zoom=15&pick=invalid", adminCookie, nil)
		rrBad := httptest.NewRecorder()
		handler.ServeHTTP(rrBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, rrBad.Code, rrBad.Body.String())
	})

	t.Run("bulk select-all honours pick", func(t *testing.T) {
		payload := []byte(`{"filter":{"pick":"reject"},"operations":{"addTags":["bulk-rejected"]}}`)
		req := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, payload)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		var out struct {
			Total     int `json:"total"`
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		assert.Equal(t, 2, out.Total)
		assert.Equal(t, 2, out.Succeeded)
		assert.Equal(t, 0, out.Failed)

		// Only rejected.jpg and overridden.jpg received the tag.
		code, names, body := listNames("tag=bulk-rejected")
		require.Equal(t, http.StatusOK, code, body)
		assert.ElementsMatch(t, []string{"rejected.jpg", "overridden.jpg"}, names)

		arrayPayload := []byte(`{"filter":{"pick":["pick","reject"]},"operations":{"addTags":["bulk-any"]}}`)
		reqArr := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, arrayPayload)
		reqArr.Header.Set("Content-Type", "application/json")
		rrArr := httptest.NewRecorder()
		handler.ServeHTTP(rrArr, reqArr)
		require.Equal(t, http.StatusOK, rrArr.Code, rrArr.Body.String())
		var arrOut struct {
			Total     int `json:"total"`
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
		}
		require.NoError(t, json.Unmarshal(rrArr.Body.Bytes(), &arrOut))
		assert.Equal(t, 4, arrOut.Total)
		assert.Equal(t, 4, arrOut.Succeeded)
		assert.Equal(t, 0, arrOut.Failed)

		badPayload := []byte(`{"filter":{"pick":"bogus"},"operations":{"addTags":["x"]}}`)
		reqBad := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, badPayload)
		reqBad.Header.Set("Content-Type", "application/json")
		rrBad := httptest.NewRecorder()
		handler.ServeHTTP(rrBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, rrBad.Code, rrBad.Body.String())

		badArrPayload := []byte(`{"filter":{"pick":["pick","bogus"]},"operations":{"addTags":["x"]}}`)
		reqBadArr := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, badArrPayload)
		reqBadArr.Header.Set("Content-Type", "application/json")
		rrBadArr := httptest.NewRecorder()
		handler.ServeHTTP(rrBadArr, reqBadArr)
		assert.Equal(t, http.StatusBadRequest, rrBadArr.Code, rrBadArr.Body.String())
	})

	t.Run("facets route self-excludes repeated pick", func(t *testing.T) {
		req := withSessionCookie(http.MethodGet, "/api/v1/assets/facets?pick=pick&pick=reject", adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		var facets struct {
			Flag []facetOptionDTO `json:"flag"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &facets))
		flagCounts := map[string]int64{}
		for _, opt := range facets.Flag {
			flagCounts[opt.Value] = opt.Count
		}
		assert.Equal(t, int64(2), flagCounts["pick"])
		assert.Equal(t, int64(2), flagCounts["reject"])
	})

	t.Run("saved collection honours repeated pick", func(t *testing.T) {
		body := []byte(`{"name":"Flagged","query":{"pick":["pick","reject"]}}`)
		created := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", adminCookie, body))
		assert.Equal(t, map[string]any{
			"pick": []any{"pick", "reject"},
		}, created.Query)

		path := fmt.Sprintf("/api/v1/collections/%d", created.ID)
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, path+"/count", adminCookie, nil))
		assets := getJSON[struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}](t, handler, withSessionCookie(http.MethodGet, path+"/assets", adminCookie, nil))
		gotNames := make([]string, len(assets.Assets))
		for i, a := range assets.Assets {
			gotNames[i] = a.FileName
		}
		assert.Equal(t, int64(4), count.Total)
		assert.Equal(t, count.Total, assets.Total)
		assert.ElementsMatch(t, []string{"picked.jpg", "rejected.jpg", "overridden.jpg", "null-newer.jpg"}, gotNames)

		badBody := []byte(`{"name":"Bad pick","query":{"pick":["pick","bogus"]}}`)
		rrBad := httptest.NewRecorder()
		handler.ServeHTTP(rrBad, withSessionCookie(http.MethodPost, "/api/v1/collections", adminCookie, badBody))
		assert.Equal(t, http.StatusBadRequest, rrBad.Code, rrBad.Body.String())
	})
}
