package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestSavedFiltersLimitAndUniqueNames(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	aliceCookie, aliceID := mintSessionForUser(t, database, userSvc, "alice", false, "local")
	bobCookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	create := func(cookie string, name string) *httptest.ResponseRecorder {
		return do(withSessionCookie(http.MethodPost, "/api/v1/saved-filters", cookie,
			fmt.Appendf(nil, `{"name":%q,"query":"q=ok"}`, name)))
	}
	rename := func(cookie string, id int64, name string) *httptest.ResponseRecorder {
		return do(withSessionCookie(http.MethodPatch, fmt.Sprintf("/api/v1/saved-filters/%d", id), cookie,
			fmt.Appendf(nil, `{"name":%q}`, name)))
	}
	mustCreate := func(cookie string, name string) savedFilterDTO {
		t.Helper()
		rr := create(cookie, name)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out savedFilterDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		return out
	}

	drone := mustCreate(aliceCookie, "Drone")
	other := mustCreate(aliceCookie, "Other")

	for _, name := range []string{"Drone", "  drone "} {
		rr := create(aliceCookie, name)
		assert.Equal(t, http.StatusConflict, rr.Code, "%q: %s", name, rr.Body.String())
		assert.Contains(t, rr.Body.String(), savedFilterNameTakenDetail)
	}
	rr := rename(aliceCookie, other.ID, "DRONE")
	assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), savedFilterNameTakenDetail)

	// The refused rename changes nothing.
	rr = do(withSessionCookie(http.MethodGet, "/api/v1/saved-filters", aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var list savedFiltersOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.Filters, 2)
	assert.Equal(t, "Other", list.Filters[1].Name)

	// A filter may keep its own name or change only its case.
	rr = rename(aliceCookie, drone.ID, "drone")
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// A duplicate saved before the check existed can keep its name.
	require.NoError(t, database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		_, err := q.RenameSavedAssetFilter(t.Context(), sqlcgen.RenameSavedAssetFilterParams{
			ID: other.ID, UserID: aliceID, Name: "drone",
		})
		return err
	}))
	rr = rename(aliceCookie, other.ID, "drone")
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = rename(aliceCookie, other.ID, "Other")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Another user may use the same name, and cannot probe Alice's ids.
	mustCreate(bobCookie, "Drone")
	bobSecond := mustCreate(bobCookie, "Second")
	rr = rename(bobCookie, bobSecond.ID, "Other")
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = rename(bobCookie, drone.ID, "Other")
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())

	for i := 2; i < savedFiltersPerUserMax; i++ {
		mustCreate(aliceCookie, fmt.Sprintf("Filter %d", i))
	}
	rr = create(aliceCookie, "One too many")
	assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "at most 100 saved filters")
	mustCreate(bobCookie, "One too many")

	// Deleting one makes room again.
	rr = do(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/saved-filters/%d", drone.ID), aliceCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	mustCreate(aliceCookie, "One too many")
}
