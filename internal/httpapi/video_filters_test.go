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

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// TestListAssetsVideoProductionFilters covers hdr and fps (#785): both are
// EXISTS checks on the ffprobe node_metadata rows, fps compared at 2
// decimals, on the plain and the structured-filter query paths.
func TestListAssetsVideoProductionFilters(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var hlg2997, pq2398, none30, hlg30 int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "video", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mk := func(uuid, name, hdr, fps string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: "mp4", IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			for key, value := range map[string]string{"ffprobe:hdr": hdr, "ffprobe:fps": fps} {
				if value == "" {
					continue
				}
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "ffprobe", Key: key, Value: value,
				}); err != nil {
					return 0, err
				}
			}
			return n.ID, nil
		}
		if hlg2997, err = mk("0198eeee-3000-7000-8000-000000000001", "a.mp4", "hlg", "29.97"); err != nil {
			return err
		}
		if pq2398, err = mk("0198eeee-3000-7000-8000-000000000002", "b.mp4", "pq", "23.976"); err != nil {
			return err
		}
		if none30, err = mk("0198eeee-3000-7000-8000-000000000003", "c.mp4", "none", "30"); err != nil {
			return err
		}
		if hlg30, err = mk("0198eeee-3000-7000-8000-000000000004", "d.mp4", "hlg", "30"); err != nil {
			return err
		}
		// A file with no ffprobe rows never matches either filter.
		_, err = mk("0198eeee-3000-7000-8000-000000000005", "e.mp4", "", "")
		if err != nil {
			return err
		}
		// An exiftool row with the same key must not count: the filter
		// reads ffprobe's own rows only.
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: none30, Source: "exiftool", Key: "ffprobe:hdr", Value: "pq",
		})
	})
	require.NoError(t, err)

	list := func(qs string) ([]int64, int64) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+qs, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out struct {
			Assets []struct {
				ID int64 `json:"id"`
			} `json:"assets"`
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		ids := make([]int64, len(out.Assets))
		for i, a := range out.Assets {
			ids[i] = a.ID
		}
		return ids, out.Total
	}

	for _, tc := range []struct {
		qs   string
		want []int64
	}{
		{"hdr=hlg", []int64{hlg2997, hlg30}},
		{"hdr=pq", []int64{pq2398}},
		{"hdr=none", []int64{none30}},
		{"fps=29.97", []int64{hlg2997}},
		{"fps=23.976", []int64{pq2398}},
		{"fps=23.98", []int64{pq2398}},
		{"fps=30", []int64{none30, hlg30}},
		{"fps=30.00", []int64{none30, hlg30}},
		{"fps=24", nil},
		{"hdr=hlg&fps=30", []int64{hlg30}},
		// lifecycleState switches to the structured-filter query path.
		{"hdr=hlg&lifecycleState=ACTIVE", []int64{hlg2997, hlg30}},
		{"fps=29.97&lifecycleState=ACTIVE", []int64{hlg2997}},
	} {
		ids, total := list(tc.qs)
		assert.ElementsMatch(t, tc.want, ids, tc.qs)
		assert.Equal(t, int64(len(tc.want)), total, tc.qs+" total")
	}

	for _, bad := range []string{"hdr=dolby", "hdr=HLG", "fps=abc", "fps=0", "fps=-24", "fps=NaN", "fps=1e1", "fps=%2B30", "fps=0x1p-2", "fps=Inf", "fps=1001", "fps=30."} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}

	// A bulk edit narrowed by hdr/fps touches only the matching nodes, on
	// both the search path and the structured-filter path (lifecycleState).
	all := []int64{hlg2997, pq2398, none30, hlg30}
	for _, tc := range []struct {
		filter map[string]any
		rating string
		want   []int64
	}{
		{map[string]any{"hdr": "hlg"}, "1", []int64{hlg2997, hlg30}},
		{map[string]any{"fps": "29.97"}, "2", []int64{hlg2997}},
		{map[string]any{"hdr": "pq", "lifecycleState": "ACTIVE"}, "3", []int64{pq2398}},
		{map[string]any{"fps": "30", "lifecycleState": "ACTIVE"}, "4", []int64{none30, hlg30}},
	} {
		body, err := json.Marshal(map[string]any{"filter": tc.filter, "operations": map[string]any{"rating": tc.rating}})
		require.NoError(t, err)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", cookie, body))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var res struct {
			Total     int `json:"total"`
			Succeeded int `json:"succeeded"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
		assert.Equal(t, len(tc.want), res.Total, tc.filter)
		assert.Equal(t, len(tc.want), res.Succeeded, tc.filter)
		var rated []int64
		for _, id := range all {
			fields, err := database.Reader.ListAssetFields(ctx, id)
			require.NoError(t, err)
			for _, fl := range fields {
				if fl.Source == "user" && fl.Field == "rating" && fl.Value == tc.rating {
					rated = append(rated, id)
				}
			}
		}
		assert.ElementsMatch(t, tc.want, rated, tc.filter)
	}
	for _, bad := range []map[string]any{{"hdr": "dolby"}, {"fps": "1e1"}} {
		body, err := json.Marshal(map[string]any{"filter": bad, "operations": map[string]any{"rating": "5"}})
		require.NoError(t, err)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", cookie, body))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}

	// The MCP search_assets tool takes the same two filters.
	session := dialMCP(t, handler, readToken)
	search := callMCP(t, session, "search_assets", map[string]any{"hdr": "hlg", "fps": "29.97"})
	require.False(t, search.IsError, "search: %s", mcpText(search))
	assets := structuredSlice(t, search, "assets")
	require.Len(t, assets, 1)
	assert.EqualValues(t, hlg2997, assets[0]["id"])
	bad := callMCP(t, session, "search_assets", map[string]any{"hdr": "dolby"})
	assert.True(t, bad.IsError, "hdr=dolby should be an error")
}

func TestAssetMediaTypeAndDurationFilters(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, userID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	files := []struct {
		ext, duration string
		id            int64
	}{
		{ext: ".MP4", duration: "30"},
		{ext: "mov", duration: "20"},
		{ext: ".lrf", duration: "45.5"},
		{ext: "braw", duration: "60"},
		{ext: ".jpg"},
		{ext: "arw"},
		{ext: "aac", duration: "0"},
	}
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "trip", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i := range files {
			f := &files[i]
			name := fmt.Sprintf("trip-%d", i)
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, StorageLocationID: loc.ID, FilePath: root + "/" + name,
				FileName: name, FileExt: f.ext, IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			f.id = node.ID
			if f.duration != "" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: node.ID, Source: "ffprobe", Key: "duration_seconds", Value: f.duration,
				}); err != nil {
					return err
				}
			}
		}
		// Metadata with the same key from another source is ignored.
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: files[4].id, Source: "exiftool", Key: "duration_seconds", Value: "60",
		})
	}))
	mp4, mov, lrf, braw, jpg, raw, aac := files[0].id, files[1].id, files[2].id, files[3].id, files[4].id, files[5].id, files[6].id

	// High-scoring stills and short clips must be filtered out before
	// ranking, or they consume the result cap and hide eligible clips.
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 1}
	index := smartsearch.NewIndex()
	index.Reset(model)
	for id, score := range map[int64]float64{jpg: 0.99, mov: 0.95, mp4: 0.8, lrf: 0.6} {
		require.NoError(t, index.Set(model, id, []smartsearch.Frame{{Vec: scoreVec(score)}}))
	}
	srv.smartSearch = smartsearch.NewSearcher(index, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })
	handler := srv.Handler()

	assertList := func(t *testing.T, path string, want ...int64) {
		t.Helper()
		out := getJSON[collectionAssetsOut](t, handler, withSessionCookie(http.MethodGet, path, cookie, nil))
		var ids []int64
		for _, asset := range out.Assets {
			ids = append(ids, asset.ID)
		}
		assert.ElementsMatch(t, want, ids)
		assert.EqualValues(t, len(want), out.Total)
	}
	for _, tc := range []struct {
		query string
		want  []int64
	}{
		{"mediaType=video", []int64{mp4, mov, lrf, braw}},
		{"q=trip&mediaType=video", []int64{mp4, mov, lrf, braw}},
		{"mediaType=photo", []int64{jpg, raw}},
		{"minDuration=30", []int64{mp4, lrf, braw}},
		{"minDuration=0", []int64{mp4, mov, lrf, braw, aac}},
		{"maxDuration=0", []int64{aac}},
		{"mediaType=video&minDuration=30&maxDuration=45", []int64{mp4}},
		{"lifecycleState=ACTIVE&q=trip&mediaType=video&minDuration=30", []int64{mp4, lrf, braw}},
		{"smart=trip&mediaType=video&minDuration=30", []int64{mp4}},
		{"smart=trip&lifecycleState=ACTIVE&mediaType=video&minDuration=30", []int64{mp4}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			assertList(t, "/api/v1/assets?"+tc.query, tc.want...)
		})
	}
	for _, bad := range []string{"mediaType=image", "minDuration=30&maxDuration=30", "minDuration=30&maxDuration=20", "minDuration=0&maxDuration=0", "minDuration=-1", "maxDuration=1.5"} {
		rr := doCollection(t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}

	t.Run("collection", func(t *testing.T) {
		collection := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", cookie,
			[]byte(`{"name":"Long trip clips","query":{"mediaType":"video","minDuration":30}}`)))
		assert.Equal(t, map[string]any{"mediaType": "video", "minDuration": float64(30)}, collection.Query)
		path := fmt.Sprintf("/api/v1/collections/%d", collection.ID)
		assertList(t, path+"/assets", mp4, lrf, braw)
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, path+"/count", cookie, nil))
		assert.EqualValues(t, 3, count.Total)
	})

	t.Run("bulk", func(t *testing.T) {
		rr := doCollection(t, handler, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", cookie,
			[]byte(`{"filter":{"mediaType":"audio"},"operations":{"addTags":["trip-audio"]}}`)))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assertList(t, "/api/v1/assets?tag=trip-audio", aac)
	})

	t.Run("MCP", func(t *testing.T) {
		session := dialMCP(t, handler, readToken)
		search := callMCP(t, session, "search_assets", map[string]any{
			"mediaType": "video", "minDuration": 30, "maxDuration": 45,
		})
		require.False(t, search.IsError, "search: %s", mcpText(search))
		assets := structuredSlice(t, search, "assets")
		require.Len(t, assets, 1)
		assert.EqualValues(t, mp4, assets[0]["id"])
	})
}

func TestListAssetsColorProfileFilter(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var dlogID, hlgID, normalID, noneID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "video", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mk := func(uuid, name, profile string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: "mp4", IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			if profile != "" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "internal", Key: "internal:color_profile", Value: profile,
				}); err != nil {
					return 0, err
				}
			}
			return n.ID, nil
		}
		if dlogID, err = mk("0198eeee-4000-7000-8000-000000000001", "dlog.mp4", "dlog_m"); err != nil {
			return err
		}
		if hlgID, err = mk("0198eeee-4000-7000-8000-000000000002", "hlg.mp4", "hlg"); err != nil {
			return err
		}
		if normalID, err = mk("0198eeee-4000-7000-8000-000000000003", "normal.mp4", "normal"); err != nil {
			return err
		}
		if noneID, err = mk("0198eeee-4000-7000-8000-000000000004", "none.mp4", ""); err != nil {
			return err
		}
		// Only source="internal" counts for internal:color_profile.
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: noneID, Source: "exiftool", Key: "internal:color_profile", Value: "dlog_m",
		})
	})
	require.NoError(t, err)

	list := func(qs string) ([]int64, map[int64]string, int64) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+qs, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out struct {
			Assets []struct {
				ID           int64  `json:"id"`
				ColorProfile string `json:"colorProfile"`
			} `json:"assets"`
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		ids := make([]int64, len(out.Assets))
		profiles := make(map[int64]string, len(out.Assets))
		for i, a := range out.Assets {
			ids[i] = a.ID
			profiles[a.ID] = a.ColorProfile
		}
		return ids, profiles, out.Total
	}

	_, profiles, _ := list("")
	assert.Equal(t, "dlog_m", profiles[dlogID])
	assert.Equal(t, "hlg", profiles[hlgID])
	assert.Equal(t, "normal", profiles[normalID])
	assert.Equal(t, "", profiles[noneID])

	for _, tc := range []struct {
		qs   string
		want []int64
	}{
		{"colorProfile=log", []int64{dlogID}},
		{"colorProfile=hlg", []int64{hlgID}},
		{"colorProfile=normal", []int64{normalID}},
		// Structured-filter query path (stacked and unstacked).
		{"colorProfile=log&lifecycleState=ACTIVE", []int64{dlogID}},
		{"colorProfile=hlg&lifecycleState=ACTIVE", []int64{hlgID}},
		{"colorProfile=log&lifecycleState=ACTIVE&stack=false", []int64{dlogID}},
		{"colorProfile=log&lifecycleState=ACTIVE&stack=false&sort=name_asc", []int64{dlogID}},
		{"colorProfile=hlg&lifecycleState=ACTIVE&stack=false", []int64{hlgID}},
	} {
		ids, _, total := list(tc.qs)
		assert.ElementsMatch(t, tc.want, ids, tc.qs)
		assert.Equal(t, int64(len(tc.want)), total, tc.qs+" total")
	}

	for _, bad := range []string{"colorProfile=flog", "colorProfile=DLOG_M", "colorProfile=dlog_m"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}

	session := dialMCP(t, handler, readToken)
	search := callMCP(t, session, "search_assets", map[string]any{"colorProfile": "log"})
	require.False(t, search.IsError, "search: %s", mcpText(search))
	assets := structuredSlice(t, search, "assets")
	require.Len(t, assets, 1)
	assert.EqualValues(t, dlogID, assets[0]["id"])
}
