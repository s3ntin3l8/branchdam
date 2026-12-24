package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestHandleListUsers_IdpAdminLost: a forward-jit admin whose identity
// provider group was removed is still listed as an admin, flagged.
func TestHandleListUsers_IdpAdminLost(t *testing.T) {
	t.Parallel()
	srv, _ := newSearchTestServer(t)
	for _, u := range []struct {
		name string
		lost any
	}{{"suspended", int64(1_700_000_100)}, {"normal", nil}} {
		_, err := srv.db.ExecInTx(context.Background(),
			`INSERT INTO users (username, is_admin, source, created_at, created_by, auth_provider, external_uid, idp_admin_lost_at)
			 VALUES (?, 1, 'forward-jit', 1700000000, 'test', 'forward-jit', ?, ?)`,
			u.name, u.name, u.lost)
		require.NoError(t, err)
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/users", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body struct {
		Users []map[string]any `json:"users"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	byName := map[string]map[string]any{}
	for _, u := range body.Users {
		byName[u["username"].(string)] = u
	}
	require.Equal(t, true, byName["suspended"]["isAdmin"])
	require.Equal(t, true, byName["suspended"]["idpAdminLost"])
	require.Equal(t, true, byName["normal"]["isAdmin"])
	require.Equal(t, false, byName["normal"]["idpAdminLost"])
}
