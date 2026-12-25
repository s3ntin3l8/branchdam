package httpapi

import (
	"net/http"
	"path"
	"strings"
)

// gatedPathRoots are the path roots an anonymous request never reaches through
// the SPA shell exemption: the API, MCP, the OpenAPI document, docs and schemas
// (Huma's "/schemas/{schema}"), and well-known metadata. A new server route
// outside /api must be added here unless it is meant to be public.
var gatedPathRoots = []string{"/api", "/mcp", "/docs", "/openapi", "/openapi.json", "/openapi.yaml", "/schemas", "/.well-known"}

// isPublicShellRequest reports whether r is a GET or HEAD for GET /healthz or
// the SPA's static shell (index.html, client-side routes and build assets),
// which skip requireAdmin: in auth.mode local and both a browser with no
// session has no principal, yet needs the shell to show the login page.
//
// It decides on the path alone, before the mux runs, and also on its cleaned
// form so a dot segment or doubled slash cannot dress up a gated path.
func isPublicShellRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return !isGatedPath(r.URL.Path) && !isGatedPath(path.Clean("/"+r.URL.Path))
}

func isGatedPath(p string) bool {
	for _, root := range gatedPathRoots {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}
