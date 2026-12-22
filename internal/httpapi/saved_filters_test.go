package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type savedFiltersOut struct {
	Filters []savedFilterDTO `json:"filters"`
}

func TestSavedFiltersRoutes(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	aliceCookie, _ := mintSessionForUser(t, database, userSvc, "alice", false, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	t.Run("unauthenticated requests are refused", func(t *testing.T) {
		for _, tc := range []struct {
			method, path, body string
		}{
			{http.MethodGet, "/api/v1/saved-filters", ""},
			{http.MethodPost, "/api/v1/saved-filters", `{"name":"Drone","query":"cameraMake=DJI"}`},
			{http.MethodPatch, "/api/v1/saved-filters/1", `{"name":"Renamed"}`},
			{http.MethodDelete, "/api/v1/saved-filters/1", ""},
		} {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rr := do(req)
			assert.Equal(t, http.StatusForbidden, rr.Code, "%s %s: %s", tc.method, tc.path, rr.Body.String())
		}
	})

	// Alice starts with an empty list.
	rr := do(withSessionCookie(http.MethodGet, "/api/v1/saved-filters", aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var empty savedFiltersOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &empty))
	assert.Empty(t, empty.Filters)
	assert.NotNil(t, empty.Filters)

	// Create two saved filters for Alice. Query is stored as given.
	rr = do(withSessionCookie(http.MethodPost, "/api/v1/saved-filters", aliceCookie,
		[]byte(`{"name":"  Drone, 10-bit log, picks ","query":"cameraMake=DJI&colorProfile=log&flag=PICK"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var created savedFilterDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &created))
	assert.Equal(t, "Drone, 10-bit log, picks", created.Name)
	assert.Equal(t, "cameraMake=DJI&colorProfile=log&flag=PICK", created.Query)
	assert.Positive(t, created.ID)

	rr = do(withSessionCookie(http.MethodPost, "/api/v1/saved-filters", aliceCookie,
		[]byte(`{"name":"Alpha","query":"q=harbour&arbitrary=1"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var second savedFilterDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &second))

	// List returns Alice's filters sorted by name.
	rr = do(withSessionCookie(http.MethodGet, "/api/v1/saved-filters", aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var list savedFiltersOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.Filters, 2)
	assert.Equal(t, "Alpha", list.Filters[0].Name)
	assert.Equal(t, "Drone, 10-bit log, picks", list.Filters[1].Name)

	// Bob does not see Alice's saved filters and gets 404 on rename/delete.
	rr = do(withSessionCookie(http.MethodGet, "/api/v1/saved-filters", bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var bobList savedFiltersOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bobList))
	assert.Empty(t, bobList.Filters)

	rr = do(withSessionCookie(http.MethodPatch, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), bobCookie, []byte(`{"name":"Stolen"}`)))
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), bobCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	// Validation rejects blank names, names over 80 chars, and queries over 2 KB.
	t.Run("validation", func(t *testing.T) {
		for _, body := range []string{
			`{"name":"   ","query":"q=ok"}`,
			fmt.Sprintf(`{"name":"%s","query":"q=ok"}`, strings.Repeat("a", 81)),
			fmt.Sprintf(`{"name":"Too big","query":"%s"}`, strings.Repeat("q", 2049)),
		} {
			rr := do(withSessionCookie(http.MethodPost, "/api/v1/saved-filters", aliceCookie, []byte(body)))
			assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%s: %s", body, rr.Body.String())
		}
		// Multi-byte query exceeding 2048 bytes but <= 2048 runes is rejected too.
		body := fmt.Sprintf(`{"name":"UTF8","query":"%s"}`, strings.Repeat("\u00e9", 1025))
		rr := do(withSessionCookie(http.MethodPost, "/api/v1/saved-filters", aliceCookie, []byte(body)))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
		// Blank rename is rejected.
		rr = do(withSessionCookie(http.MethodPatch, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), aliceCookie, []byte(`{"name":"   "}`)))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
	})

	// Alice renames her filter; query stays intact.
	rr = do(withSessionCookie(http.MethodPatch, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), aliceCookie, []byte(`{"name":"  Scandinavia 2024 video "}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var renamed savedFilterDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &renamed))
	assert.Equal(t, "Scandinavia 2024 video", renamed.Name)
	assert.Equal(t, created.Query, renamed.Query)

	// Alice deletes her filter; deleting again gives 404.
	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/saved-filters/%d", created.ID), aliceCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	// Only the second filter remains.
	rr = do(withSessionCookie(http.MethodGet, "/api/v1/saved-filters", aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.Filters, 1)
	assert.Equal(t, second.ID, list.Filters[0].ID)
}
