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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// TestAssetFieldsPrecedence: a user rating outranks the file's, a re-ingest
// with a changed rating updates the embedded value underneath it, and
// clearing the user value makes the file's value effective again. The
// rating filter and search follow the effective value; a Lightroom-style
// XMP:Description is the embedded caption.
func TestAssetFieldsPrecedence(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userCookie, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	enrichToken, _, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	var locID int64
	root := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "fields", RootPath: root, Tier: "TIER2_EXPORTS"})
		locID = loc.ID
		return err
	}))
	ingestRaw := func(raw map[string]string) int64 {
		t.Helper()
		r := pipeline.Result{
			Path: root + "/harbour.jpg", FileName: "harbour.jpg", FileExt: "jpg",
			Size: 50, ModTime: time.Unix(1_700_000_000, 0), FastHash: "abababababababab",
			ExifRaw:    raw,
			ExifProbed: true,
		}
		_, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{r}, 0)
		require.NoError(t, err)
		node, err := database.Reader.GetLiveNodeByPath(ctx, root+"/harbour.jpg")
		require.NoError(t, err)
		return node.ID
	}
	ingest := func(rating string) int64 {
		t.Helper()
		return ingestRaw(map[string]string{
			"XMP:Rating":      rating,
			"XMP:Description": "Harbour at dawn",
			"XMP:Creator":     "Jane Doe; John Roe",
			"EXIF:Artist":     "Camera Owner",
		})
	}
	nodeID := ingest("2")

	type fieldsOut struct {
		Fields []assetFieldDTO `json:"fields"`
	}
	field := func(name string) assetFieldDTO {
		t.Helper()
		out := getJSON[fieldsOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/fields", nodeID), userCookie, nil))
		require.Len(t, out.Fields, 7)
		for _, f := range out.Fields {
			if f.Field == name {
				return f
			}
		}
		t.Fatalf("no field %s", name)
		return assetFieldDTO{}
	}
	put := func(name, value string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		body, _ := json.Marshal(map[string]string{"value": value})
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/%s", nodeID, name), userCookie, body))
		return rr
	}
	names := func(query string) []string {
		out := getJSON[struct {
			Assets []assetDTO `json:"assets"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, userCookie, nil))
		var got []string
		for _, a := range out.Assets {
			got = append(got, a.FileName)
		}
		return got
	}

	// The file's values, projected on ingest.
	caption := field("caption")
	require.NotNil(t, caption.Effective)
	assert.Equal(t, "Harbour at dawn", caption.Effective.Value)
	assert.Equal(t, "embedded", caption.Effective.Source)
	creator := field("creator")
	require.NotNil(t, creator.Effective)
	assert.Equal(t, "Jane Doe; John Roe", creator.Effective.Value, "XMP:Creator outranks EXIF:Artist")
	assert.Nil(t, field("title").Effective)
	assert.Equal(t, []string{"harbour.jpg"}, names("q=dawn"))

	// A user sets 4 stars over the file's 2.
	rr := put("rating", "4")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var set assetFieldDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &set))
	require.NotNil(t, set.Effective)
	assert.Equal(t, "4", set.Effective.Value)
	assert.Equal(t, "user", set.Effective.Source)
	assert.Equal(t, []string{"harbour.jpg"}, names("minRating=4"))

	// Re-ingest: the file now says 1. The user's 4 stays effective; the
	// embedded value is updated underneath it.
	require.Equal(t, nodeID, ingest("1"))
	rating := field("rating")
	require.NotNil(t, rating.Effective)
	assert.Equal(t, "4", rating.Effective.Value)
	assert.Equal(t, "user", rating.Effective.Source)
	require.Len(t, rating.Sources, 2)
	assert.Equal(t, "user", rating.Sources[0].Source)
	assert.Equal(t, "embedded", rating.Sources[1].Source)
	assert.Equal(t, "1", rating.Sources[1].Value)
	assert.Equal(t, []string{"harbour.jpg"}, names("minRating=3"), "the filter uses the effective (user) rating")

	// Clearing the user value reverts to the file's.
	rr = put("rating", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rating = field("rating")
	require.NotNil(t, rating.Effective)
	assert.Equal(t, "1", rating.Effective.Value)
	assert.Equal(t, "embedded", rating.Effective.Source)
	assert.Empty(t, names("minRating=3"))
	// Clearing again is a no-op, not an error.
	assert.Equal(t, http.StatusOK, put("rating", "").Code)

	// A user caption outranks the file's in search too.
	require.Equal(t, http.StatusOK, put("caption", "Fishing boats").Code)
	assert.Equal(t, []string{"harbour.jpg"}, names("q=fishing"))
	assert.Empty(t, names("q=dawn"), "an overridden file caption no longer matches")

	// Labels are a fixed set, stored in canonical case.
	rr = put("label", "green")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &set))
	assert.Equal(t, "Green", set.Effective.Value)
	assert.Equal(t, []string{"harbour.jpg"}, names("label=Green"))

	for _, bad := range []struct{ field, value string }{
		{"rating", "6"}, {"rating", "-1"}, {"rating", "four"},
		{"label", "Orange"}, {"title", strings.Repeat("x", 2001)},
		{"nonsense", "x"},
	} {
		rr := put(bad.field, bad.value)
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%s=%q: %s", bad.field, bad.value, rr.Body.String())
	}

	// An assistant token can neither reach nor write the route.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/rating", nodeID), enrichToken, `{"value":"5"}`))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.Equal(t, "Green", field("label").Effective.Value)

	// The file's XMP creator is removed: the next key (EXIF:Artist) takes
	// over ahead of the last-resort XMP:Credit, and the removed rating
	// leaves no embedded value behind.
	require.Equal(t, nodeID, ingestRaw(map[string]string{"XMP:Description": "Harbour at dawn", "EXIF:Artist": "Camera Owner", "XMP:Credit": "Agency"}))
	creator = field("creator")
	require.NotNil(t, creator.Effective)
	assert.Equal(t, "Camera Owner", creator.Effective.Value)
	assert.Nil(t, field("rating").Effective)

	// With neither creator key left, the credit line is the creator.
	require.Equal(t, nodeID, ingestRaw(map[string]string{"XMP:Description": "Harbour at dawn", "XMP:Credit": "Agency"}))
	creator = field("creator")
	require.NotNil(t, creator.Effective)
	assert.Equal(t, "Agency", creator.Effective.Value)

	// The MCP get_asset body carries the fields.
	body, err := mcpBackend{s: srv}.GetAsset(ctx, nodeID, nil, false)
	require.NoError(t, err)
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	var got struct {
		Fields []assetFieldDTO `json:"fields"`
	}
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Len(t, got.Fields, 7)
}
