package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

var (
	similarJune = time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	similarJuly = time.Date(2025, 7, 10, 12, 0, 0, 0, time.UTC).Unix()
)

// seedFilterNodes adds a source and five candidates, a to e, in falling
// perceptual similarity: a video in Lisbon in June, a photo in Porto in
// June, a video in Lisbon in July, an undated photo in Lisbon and an
// unlocated video in June.
func seedFilterNodes(t *testing.T, database *db.DB, userID int64) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "filters", RootPath: "/filters", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		for _, n := range []struct {
			name, ext, city string
			phash, captured int64
		}{
			{"source", ".mp4", "", 0, 0},
			{"a", ".mp4", "Lisbon", 0, similarJune},
			{"b", ".jpg", "Porto", 1, similarJune},
			{"c", ".mp4", "Lisbon", 3, similarJuly},
			{"d", ".jpg", "Lisbon", 7, 0},
			{"e", ".mp4", "", 0xF, similarJune},
		} {
			row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "filter-" + n.name, StorageLocationID: loc.ID, FilePath: "/filters/" + n.name + n.ext,
				FileName: n.name + n.ext, FileExt: n.ext, IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE", Phash: sql.NullInt64{Int64: n.phash, Valid: true},
				CapturedAtUnix: sql.NullInt64{Int64: n.captured, Valid: n.captured != 0},
			})
			if err != nil {
				return err
			}
			ids[n.name] = row.ID
			if n.city == "" {
				continue
			}
			if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: row.ID, Lat: 38.7, Lon: -9.1, Source: "exif", CountryCode: "PT", Country: "Portugal",
				Admin1: n.city + " District", City: n.city, GeocoderVersion: 1,
			}); err != nil {
				return err
			}
		}
		if err := q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{
			ID: ids["a"], CaptureUtcOffsetMin: sql.NullInt64{Int64: 60, Valid: true},
		}); err != nil {
			return err
		}
		for _, name := range []string{"Studio", "alfama"} {
			place, err := q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{Name: name, Lat: 38.7, Lon: -9.1, RadiusM: 100, CreatedByUserID: userID})
			if err != nil {
				return err
			}
			if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: ids["a"], PlaceID: place.ID}); err != nil {
				return err
			}
		}
		for _, m := range [][4]string{
			{"a", "ffprobe", "width", "1920"}, {"a", "ffprobe", "height", "1080"},
			{"a", "ffprobe", "ffprobe:rotation", "90"}, {"a", "ffprobe", "duration_seconds", "12.5"},
			{"b", "exiftool", "width", "4000"}, {"b", "exiftool", "height", "3000"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: ids[m[0]], Source: m[1], Key: m[2], Value: m[3]}); err != nil {
				return err
			}
		}
		return nil
	}))
	return ids
}

func TestListSimilarFilters(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, adminID := mintSessionForUser(t, database, userSvc, "filter-admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "reader", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	ids := seedFilterNodes(t, database, adminID)

	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })
	for name, score := range map[string]float64{"source": 1, "a": 0.95, "b": 0.9, "c": 0.8, "d": 0.7, "e": 0.6} {
		require.NoError(t, idx.Set(model, ids[name], []smartsearch.Frame{{Vec: scoreVec(score)}}))
	}
	byID := map[int64]string{}
	for name, id := range ids {
		byID[id] = name
	}
	handler := srv.Handler()
	session := dialMCP(t, handler, readToken)
	path := "/api/v1/assets/" + strconv.FormatInt(ids["source"], 10) + "/similar"

	const juneFrom, juneTo = "2025-06-01T00:00:00Z", "2025-06-02T00:00:00Z"
	cases := []struct {
		name string
		args map[string]string
		want []string
	}{
		{"none", nil, []string{"a", "b", "c", "d", "e"}},
		{"video", map[string]string{"mediaType": "video"}, []string{"a", "c", "e"}},
		{"photo", map[string]string{"mediaType": "photo"}, []string{"b", "d"}},
		{"from", map[string]string{"capturedFrom": "2025-07-01T00:00:00Z"}, []string{"c"}},
		{"to", map[string]string{"capturedTo": juneTo}, []string{"a", "b", "e"}},
		{"city", map[string]string{"location": "lisbon"}, []string{"a", "c", "d"}},
		{"named place", map[string]string{"location": "Studio"}, []string{"a"}},
		{"all", map[string]string{"mediaType": "video", "capturedFrom": juneFrom, "capturedTo": juneTo, "location": "Lisbon"}, []string{"a"}},
		{"nothing matches", map[string]string{"location": "Berlin"}, []string{}},
	}
	for _, mode := range []string{similarModePerceptual, similarModeSemantic} {
		for _, tc := range cases {
			query := url.Values{"mode": {mode}}
			args := map[string]any{"id": ids["source"], "mode": mode}
			for k, v := range tc.args {
				query.Set(k, v)
				args[k] = v
			}
			got := []string{}
			for _, a := range getSimilar(t, handler, cookie, ids["source"], "?"+query.Encode()).Assets {
				got = append(got, byID[a.ID])
			}
			assert.Equal(t, tc.want, got, "route %s %s", mode, tc.name)

			res := callMCP(t, session, "find_similar", args)
			require.False(t, res.IsError, "%s %s: %s", mode, tc.name, mcpText(res))
			got = []string{}
			for _, a := range structuredSlice(t, res, "assets") {
				got = append(got, byID[int64(a["id"].(float64))])
			}
			assert.Equal(t, tc.want, got, "mcp %s %s", mode, tc.name)
		}

		// The filter applies before limit: the most similar asset is outside
		// the range, so the best one inside it is returned.
		limited := getSimilar(t, handler, cookie, ids["source"], "?mode="+mode+"&limit=1&capturedFrom=2025-07-01T00:00:00Z")
		require.Len(t, limited.Assets, 1, mode)
		assert.Equal(t, ids["c"], limited.Assets[0].ID, mode)
		res := callMCP(t, session, "find_similar", map[string]any{"id": ids["source"], "mode": mode, "limit": 1, "capturedFrom": "2025-07-01T00:00:00Z"})
		require.False(t, res.IsError, mcpText(res))
		assert.Equal(t, float64(ids["c"]), structuredSlice(t, res, "assets")[0]["id"], mode)

		for _, bad := range []map[string]string{
			{"mediaType": "audio"},
			{"capturedFrom": "yesterday"},
			{"capturedTo": "2025-06-01"},
			{"capturedFrom": juneTo, "capturedTo": juneFrom},
		} {
			query := url.Values{"mode": {mode}}
			args := map[string]any{"id": ids["source"], "mode": mode}
			for k, v := range bad {
				query.Set(k, v)
				args[k] = v
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path+"?"+query.Encode(), cookie, nil))
			assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%v: %s", bad, rr.Body.String())
			res := callMCP(t, session, "find_similar", args)
			assert.True(t, res.IsError, "%s %v", mode, bad)
		}

		assertSimilarFields(t, callMCP(t, session, "find_similar", map[string]any{"id": ids["source"], "mode": mode}), ids)
	}
}

func assertSimilarFields(t *testing.T, res *sdkmcp.CallToolResult, ids map[string]int64) {
	t.Helper()
	require.False(t, res.IsError, mcpText(res))
	assets := structuredSlice(t, res, "assets")
	require.Len(t, assets, 5)
	a, b, d, e := assets[0], assets[1], assets[3], assets[4]

	assert.Equal(t, "video", a["mediaType"])
	assert.Equal(t, float64(similarJune), a["capturedAtUnix"])
	assert.Equal(t, float64(60), a["captureUtcOffsetMin"])
	assert.Equal(t, 12.5, a["durationSeconds"])
	// Rotated by 90 degrees, so the size as shown is swapped.
	assert.Equal(t, float64(1080), a["width"])
	assert.Equal(t, float64(1920), a["height"])
	loc, ok := a["location"].(map[string]any)
	require.True(t, ok, "location: %v", a)
	assert.Equal(t, "Lisbon", loc["city"])
	assert.Equal(t, "PT", loc["countryCode"])
	assert.Equal(t, "exif", loc["source"])
	assert.Equal(t, false, loc["estimated"])
	places, ok := loc["places"].([]any)
	require.True(t, ok)
	require.Len(t, places, 2)
	assert.Equal(t, "alfama", places[0].(map[string]any)["name"])

	assert.Equal(t, "photo", b["mediaType"])
	assert.Equal(t, float64(4000), b["width"])
	assert.NotContains(t, b, "durationSeconds")
	assert.NotContains(t, b, "captureUtcOffsetMin")

	for _, k := range []string{"capturedAtUnix", "durationSeconds", "width", "height"} {
		assert.NotContains(t, d, k)
	}
	assert.Equal(t, float64(ids["e"]), e["id"])
	assert.NotContains(t, e, "location")
}

// A confirmed suggestion's point is estimated, and so is a copy of it down
// the lineage, as get_asset reports it.
func TestSimilarFieldsEstimatedLocation(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	_, adminID := mintSessionForUser(t, database, userSvc, "estimate-admin", true, "local")
	ids := seedFilterNodes(t, database, adminID)
	suggestion := seedLocationSuggestion(t, database, ids["e"], ids["a"], 38.7, -9.1)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
			NodeID: ids["e"], Lat: 38.7, Lon: -9.1, City: "Lisbon", GeocoderVersion: 1,
			SetByUserID:  sql.NullInt64{Int64: adminID, Valid: true},
			SuggestionID: sql.NullInt64{Int64: suggestion, Valid: true},
		}); err != nil {
			return err
		}
		_, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
			NodeID: ids["d"], Lat: 38.7, Lon: -9.1, Source: "lineage",
			SourceNodeID: sql.NullInt64{Int64: ids["e"], Valid: true}, City: "Lisbon", GeocoderVersion: 1,
		})
		return err
	}))

	assets := []similarAssetDTO{{ID: ids["a"]}, {ID: ids["d"]}, {ID: ids["e"]}}
	require.NoError(t, fillSimilarFields(ctx, srv.db.Reader, assets))
	assert.False(t, assets[0].Location.Estimated)
	assert.True(t, assets[1].Location.Estimated)
	assert.True(t, assets[2].Location.Estimated)
}

// The added fields cost one query, however many results there are.
func TestSimilarFieldsOneQuery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "count.db")
	counted, err := db.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = counted.Close() })
	userSvc := users.NewService(counted, usersCookieTestBase64, users.ServiceOptions{CookieKey: usersCookieTestKey})
	_, userID := mintSessionForUser(t, counted, userSvc, "count-admin", true, "local")
	ids := seedFilterNodes(t, counted, userID)
	raw, err := sql.Open("sqlite3_branchdam_ro", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	var n atomic.Int64
	counted.Reader = sqlcgen.New(countingDB{DBTX: raw, n: &n})

	count := func(limit int64) int64 {
		n.Store(0)
		out, err := (&Server{db: counted}).handleListSimilar(ctx, &SimilarAssetsInput{ID: ids["source"], Limit: limit, MaxDistance: SimilarMaxDistance})
		require.NoError(t, err)
		require.Len(t, out.Body.Assets, int(limit))
		require.Equal(t, "video", out.Body.Assets[0].MediaType)
		return n.Load()
	}
	require.Equal(t, count(1), count(5))
}
