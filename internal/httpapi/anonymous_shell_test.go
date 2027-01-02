package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
)

const shellMarker = "<!doctype html><title>shell</title>"

func shellFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte(shellMarker)},
		"assets/app.js": {Data: []byte("app()")},
		"theme-init.js": {Data: []byte("theme()")},
	}
}

func anonymousRequest(h http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "203.0.113.9:5555" // not a trusted proxy
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// The local and both mode servers, each with an SPA attached.
func anonymousShellServers(t *testing.T) map[string]http.Handler {
	t.Helper()
	local := localAuthTestServer(t)
	local.spa = shellFS()
	both, _, _, _ := newMCPReviewServer(t)
	both.spa = shellFS()
	return map[string]http.Handler{"local": local.Handler(), "both": both.Handler()}
}

func TestAnonymousShellAndHealthz(t *testing.T) {
	t.Parallel()
	for mode, h := range anonymousShellServers(t) {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for _, p := range []string{"/", "/login", "/assets/1", "/assets/app.js", "/theme-init.js", "/healthz"} {
				rr := anonymousRequest(h, method, p)
				assert.Equal(t, http.StatusOK, rr.Code, "%s: %s %s", mode, method, p)
			}
		}
		assert.Equal(t, shellMarker, anonymousRequest(h, http.MethodGet, "/login").Body.String(), mode)
		assert.Equal(t, "ok", anonymousRequest(h, http.MethodGet, "/healthz").Body.String(), mode)
	}
}

func TestAnonymousShellExemptionLeavesAPIGated(t *testing.T) {
	t.Parallel()
	for mode, h := range anonymousShellServers(t) {
		for _, p := range []string{
			"/api/v1/assets", "/api/v1/events", "/api/v1/assets/1/stream", "/api/v1/assets/1/thumbnail",
			"/api/v1/assets/1/preview-clip", "/api/v1/config", "/api/v1/settings",
			"/api", "/api/v1/anything-unregistered", "/%61pi/v1/assets", "/api%2Fv1%2Fassets",
		} {
			assert.Equal(t, http.StatusForbidden, anonymousRequest(h, http.MethodGet, p).Code, "%s: GET %s", mode, p)
		}
		// Refused one way or another (401, 403, 404 or a redirect to the
		// gated path), and never the shell.
		for _, p := range []string{
			"/mcp", "/mcp/", "/openapi.json", "/openapi.yaml", "/openapi-3.0.json", "/openapi-3.0.yaml",
			"/docs", "/schemas/ErrorModel.json",
			"/.well-known/oauth-protected-resource/x", "//api/v1/assets", "/x/../api/v1/assets",
			"//openapi-3.0.json", "/x/../openapi-3.0.json", "//schemas/ErrorModel.json", "/x/../schemas/ErrorModel.json",
		} {
			rr := anonymousRequest(h, http.MethodGet, p)
			assert.NotEqual(t, http.StatusOK, rr.Code, "%s: GET %s", mode, p)
			assert.False(t, strings.Contains(rr.Body.String(), shellMarker), "%s: GET %s served the shell", mode, p)
		}
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
			for _, p := range []string{"/", "/healthz"} {
				assert.Equal(t, http.StatusForbidden, anonymousRequest(h, method, p).Code, "%s: %s %s", mode, method, p)
			}
		}
	}
}

func TestIsPublicShellRequest(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]bool{
		"/": true, "/login": true, "/healthz": true, "/apiary": true, "/mcp-help": true,
		"/openapiary": true, "/docs-help": true, "/schematics": true,
		"/api": false, "/api/v1/assets": false, "/mcp": false, "/docs": false, "/docs/x": false,
		"/openapi": false, "/openapi.json": false, "/openapi.yaml": false,
		"/openapi-3.0.json": false, "/openapi-3.0.yaml": false, "/openapi/x": false,
		"/schemas": false, "/schemas/x": false, "/.well-known/x": false,
		"//api/v1/assets": false, "/x/../api/v1/assets": false, "/api/../login": false,
		"//openapi-3.0.json": false, "/x/../openapi-3.0.json": false,
		"//schemas/ErrorModel.json": false, "/x/../schemas/ErrorModel.json": false,
		"/schemas/../login": false,
	} {
		assert.Equal(t, want, isPublicShellRequest(httptest.NewRequest(http.MethodGet, target, nil)), target)
	}
}
