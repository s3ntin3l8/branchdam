package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestAssetListMultiValueFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	var locID int64
	nodeIDs := map[string]int64{}

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: "/main", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		specs := []struct {
			name   string
			make   string
			model  string
			state  string
			person string
			lat    float64
			lon    float64
		}{
			{"dji_alice.jpg", "DJI", "Mavic 3", "ACTIVE", "Alice", 48.10, 11.50},
			{"sony_bob.jpg", "Sony", "A7IV", "ACTIVE", "Bob", 48.11, 11.51},
			{"canon_none.jpg", "Canon", "R5", "ACTIVE", "", 48.12, 11.52},
			{"dji_archived.jpg", "DJI", "Mavic 3", "ARCHIVED", "", 48.13, 11.53},
			{"sony_trashed.jpg", "Sony", "A7IV", "TRASHED", "", 48.14, 11.54},
		}
		for i, sp := range specs {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID,
				NodeUuid:          fmt.Sprintf("uuid-multi-%d", i),
				FilePath:          "/main/" + sp.name,
				FileName:          sp.name,
				FileExt:           ".jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    sp.state,
				CameraMake:        sql.NullString{String: sp.make, Valid: true},
				CameraModel:       sql.NullString{String: sp.model, Valid: true},
			})
			if err != nil {
				return err
			}
			nodeIDs[sp.name] = n.ID
			if sp.person != "" {
				if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{
					NodeID: n.ID, PersonName: sp.person, Source: "faces",
				}); err != nil {
					return err
				}
			}
			if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: n.ID, Lat: sp.lat, Lon: sp.lon, Source: "exif", GeocoderVersion: 1,
			}); err != nil {
				return err
			}
		}
		return nil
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
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		names := make([]string, len(out.Assets))
		for i, a := range out.Assets {
			names[i] = a.FileName
		}
		return rr.Code, names, rr.Body.String()
	}

	// Default hides ARCHIVED and TRASHED.
	code, names, body := listNames("")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg", "sony_bob.jpg", "canon_none.jpg"}, names)

	// Single cameraMake behaves as before.
	code, names, body = listNames("cameraMake=DJI")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg"}, names)

	// Repeated cameraMake uses any-of semantics (and still hides ARCHIVED/TRASHED).
	code, names, body = listNames("cameraMake=DJI&cameraMake=Sony")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg", "sony_bob.jpg"}, names)

	// Single and repeated person.
	code, names, body = listNames("person=Alice")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg"}, names)

	code, names, body = listNames("person=Alice&person=Bob")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg", "sony_bob.jpg"}, names)

	// Repeated lifecycleState includes explicitly named ARCHIVED/TRASHED.
	code, names, body = listNames("lifecycleState=ACTIVE&lifecycleState=ARCHIVED")
	require.Equal(t, http.StatusOK, code, body)
	assert.ElementsMatch(t, []string{"dji_alice.jpg", "sony_bob.jpg", "canon_none.jpg", "dji_archived.jpg"}, names)

	// Enum validation applies per value.
	code, _, body = listNames("mediaType=photo&mediaType=bogus")
	assert.Equal(t, http.StatusUnprocessableEntity, code, body)

	// Cap at 50 values: 51 values returns HTTP 400 with problem body.
	q51 := url.Values{}
	for i := range 51 {
		q51.Add("cameraMake", fmt.Sprintf("Make%d", i))
	}
	code, _, body = listNames(q51.Encode())
	require.Equal(t, http.StatusBadRequest, code, body)
	var prob map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &prob))
	assert.Equal(t, float64(http.StatusBadRequest), prob["status"])
	assert.Contains(t, prob["detail"], "50")

	// Map points route honours repeated cameraMake and 50-value cap.
	mapCount := func(rawQuery string) (int, int, string) {
		t.Helper()
		req := withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=11,48,12,49&zoom=18&"+rawQuery, adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			return rr.Code, 0, rr.Body.String()
		}
		var pts []locationPointDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &pts))
		total := 0
		for _, p := range pts {
			total += int(p.Count)
		}
		return rr.Code, total, rr.Body.String()
	}

	code, count, body := mapCount("cameraMake=DJI")
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 1, count)

	code, count, body = mapCount("cameraMake=DJI&cameraMake=Sony")
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 2, count)

	// Map route omits ARCHIVED/TRASHED by default and honours explicit multi-value lifecycleState.
	code, count, body = mapCount("")
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 3, count)

	code, count, body = mapCount("lifecycleState=ACTIVE&lifecycleState=ARCHIVED")
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 4, count)

	code, _, body = mapCount(q51.Encode())
	assert.Equal(t, http.StatusBadRequest, code, body)

	// 51 graphStatus values are rejected with 400 even when unlinkedOnly=true.
	gs51Q := url.Values{"unlinkedOnly": {"true"}}
	for i := range 51 {
		gs51Q.Add("graphStatus", fmt.Sprintf("G%d", i))
	}
	code, _, body = listNames(gs51Q.Encode())
	require.Equal(t, http.StatusBadRequest, code, body)

	// Bulk select-all honours array cameraMake, single string, and 50-value cap.
	bulkFilter := func(filter map[string]any) (int, int, string) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"filter":     filter,
			"operations": map[string]any{"rating": "3"},
		})
		require.NoError(t, err)
		req := withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", adminCookie, payload)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			return rr.Code, 0, rr.Body.String()
		}
		var res struct {
			Total int `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
		return rr.Code, res.Total, rr.Body.String()
	}

	code, total, body := bulkFilter(map[string]any{"cameraMake": []string{"DJI", "Sony"}})
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 2, total)

	code, total, body = bulkFilter(map[string]any{"cameraMake": "DJI"})
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 1, total)

	code, total, body = bulkFilter(map[string]any{"storageLocationId": []int64{locID}})
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, 3, total)

	makes51 := make([]string, 51)
	for i := range 51 {
		makes51[i] = fmt.Sprintf("Make%d", i)
	}
	code, _, body = bulkFilter(map[string]any{"cameraMake": makes51})
	assert.Equal(t, http.StatusBadRequest, code, body)

	code, _, body = bulkFilter(map[string]any{"unlinkedOnly": true, "graphStatus": makes51})
	assert.Equal(t, http.StatusBadRequest, code, body)
}
