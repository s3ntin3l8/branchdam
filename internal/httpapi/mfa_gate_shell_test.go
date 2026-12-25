package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
)

// A reload during the MFA challenge must load the SPA, not a JSON 403.
func TestMFAGate_HalfAuthSessionGetsShellOnly(t *testing.T) {
	t.Parallel()
	srv, database, svc, _ := mfaGateTestServer(t)
	const index = "<!doctype html><title>mfa shell</title>"
	srv.spa = fstest.MapFS{
		"index.html":    {Data: []byte(index)},
		"assets/app.js": {Data: []byte("app()")},
	}
	cookie, _ := mintHalfAuthSessionForUser(t, database, svc, "alice", "password123", true)
	h := srv.Handler()
	serve := func(method, target string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, withSessionCookie(method, target, cookie, nil))
		return rr
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, p := range []string{"/", "/login", "/assets/1", "/assets/app.js", "/healthz"} {
			assert.Equal(t, http.StatusOK, serve(method, p).Code, "%s %s", method, p)
		}
	}
	assert.Equal(t, index, serve(http.MethodGet, "/login").Body.String())

	for _, p := range []string{
		"/api/v1/assets", "/api/v1/events", "/mcp", "//api/v1/assets",
		"/docs", "/schemas/ErrorModel.json", "/.well-known/oauth-protected-resource",
		"/openapi.json", "/openapi.yaml", "/openapi-3.0.json", "/openapi-3.0.yaml",
	} {
		rr := serve(http.MethodGet, p)
		assert.Equal(t, http.StatusForbidden, rr.Code, "GET %s", p)
		assert.Contains(t, rr.Body.String(), "mfaChallengeRequired", "GET %s", p)
	}

	rr := serve(http.MethodPost, "/")
	assert.Equal(t, http.StatusForbidden, rr.Code)
	assert.Contains(t, rr.Body.String(), "mfaChallengeRequired")
}
