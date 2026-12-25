package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	attribution "github.com/s3ntin3l8/branchdam/internal/users"
)

func postSetupAdmin(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, noAuthRequest(t, http.MethodPost, "/api/v1/setup/admin", []byte(body)))
	return w
}

func TestSetupAdmin_ServerFaultIsRedacted(t *testing.T) {
	srv := localAuthTestServer(t)
	var logs bytes.Buffer
	srv.log = slog.New(slog.NewTextHandler(&logs, nil))
	_, err := srv.db.ExecInTx(context.Background(), `CREATE TRIGGER fail_setup BEFORE INSERT ON users
		BEGIN SELECT RAISE(ABORT, 'driver-secret-text'); END`)
	require.NoError(t, err)

	w := postSetupAdmin(t, srv, `{"username":"admin","password":"password123"}`)

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"detail":"create admin"`)
	assert.NotContains(t, w.Body.String(), "driver-secret-text")
	assert.Contains(t, logs.String(), "driver-secret-text")
}

func TestSetupAdmin_UsernameOfSystemUserIsRefused(t *testing.T) {
	srv := localAuthTestServer(t)
	_, err := attribution.NewService(srv.db).EnsureSystemUser(context.Background())
	require.NoError(t, err)

	w := postSetupAdmin(t, srv, `{"username":"system","password":"password123"}`)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"detail":"username is already taken"`)
	assert.NotContains(t, w.Body.String(), "constraint")

	// The refusal leaves setup open.
	w = postSetupAdmin(t, srv, `{"username":"admin","password":"password123"}`)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
