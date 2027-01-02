package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
)

func TestMutatingRoutesAuthorization(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

	mutatingPaths := []string{
		"/api/v1/scan",
		"/api/v1/jobs/1/cancel",
		"/api/v1/edges/1/confirm",
		"/api/v1/edges/1/reject",
		"/api/v1/prune",
		"/api/v1/repath/plan",
		"/api/v1/repath/apply",
	}

	for _, path := range mutatingPaths {
		t.Run("non-admin forbidden: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d for non-admin on %s", rr.Code, http.StatusForbidden, path)
			}
		})

		t.Run("admin allowed: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "bob")
			req.Header.Set("X-Authentik-Groups", "dam-users|dam-admins")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code == http.StatusForbidden {
				t.Errorf("status = %d, want non-403 for admin on %s", rr.Code, path)
			}
		})
	}
}

func TestOpenAPIEndpointExposure(t *testing.T) {
	t.Parallel()
	openAPIPaths := []string{
		"/openapi.json",
		"/openapi.yaml",
		"/openapi-3.0.json",
		"/openapi-3.0.yaml",
		"/docs",
		"/schemas/ErrorModel.json",
	}
	normalizedBypassPaths := []string{
		"//openapi-3.0.json",
		"/x/../openapi-3.0.json",
		"//schemas/ErrorModel.json",
		"/x/../schemas/ErrorModel.json",
	}

	t.Run("disabled by default", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = false
		h := srv.Handler()

		for _, p := range append(append([]string{}, openAPIPaths...), normalizedBypassPaths...) {
			// Authenticated user -> 404
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusNotFound {
				t.Errorf("GET %s (authenticated) when exposeOpenAPI=false: status = %d, want %d", p, rr.Code, http.StatusNotFound)
			}

			// Unauthenticated request -> 404
			reqAnon := httptest.NewRequest(http.MethodGet, p, nil)
			rrAnon := httptest.NewRecorder()
			h.ServeHTTP(rrAnon, reqAnon)

			if rrAnon.Code != http.StatusNotFound {
				t.Errorf("GET %s (unauthenticated) when exposeOpenAPI=false: status = %d, want %d", p, rrAnon.Code, http.StatusNotFound)
			}
		}
	})

	t.Run("enabled and gated by admin check", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		srv.cfg().Authz.Groups = []string{"dam-admins"}
		h := srv.Handler()

		for _, p := range openAPIPaths {
			// Non-admin -> 403 Forbidden
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s non-admin when exposeOpenAPI=true: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}

			// Admin -> 200 OK
			reqAdmin := httptest.NewRequest(http.MethodGet, p, nil)
			reqAdmin.Header.Set("X-Authentik-Username", "bob")
			reqAdmin.Header.Set("X-Authentik-Groups", "dam-admins")
			rrAdmin := httptest.NewRecorder()
			h.ServeHTTP(rrAdmin, reqAdmin)

			if rrAdmin.Code != http.StatusOK {
				t.Errorf("GET %s admin when exposeOpenAPI=true: status = %d, want %d", p, rrAdmin.Code, http.StatusOK)
			}
		}
	})

	// #164: openAPIMiddleware's admin check must reject unauthenticated
	// requests even when allowedGroups is empty, including /openapi-3.0.*,
	// /schemas/*, and double-slash / dot-segment variants.
	t.Run("no identity headers denied even with empty allowedGroups", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		h := srv.Handler()

		for _, p := range append(append([]string{}, openAPIPaths...), normalizedBypassPaths...) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s with no identity headers, empty allowedGroups: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}
		}
	})

	t.Run("local non-admin denied even with empty allowedGroups", func(t *testing.T) {
		srv := localAuthTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		srv.cfg().Authz.Groups = nil
		cookieVal, _ := mintSessionForUser(t, srv.db, srv.localAuth.users, "regular", false, "local")
		h := srv.Handler()

		for _, p := range append(append([]string{}, openAPIPaths...), normalizedBypassPaths...) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.AddCookie(&http.Cookie{Name: "branchdam_session", Value: cookieVal})
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s local non-admin (empty authz.groups): status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}
		}
	})

	t.Run("local admin allowed in both mode with non-empty allowedGroups", func(t *testing.T) {
		srv, database, _, _ := newMCPReviewServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		srv.cfg().Authz.Groups = []string{"dam-admins"}
		cookieVal, _ := mintSessionForUser(t, database, srv.localAuth.users, "localadmin", true, "local")
		h := srv.Handler()

		for _, p := range openAPIPaths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.RemoteAddr = "203.0.113.9:5555" // not a trusted proxy; pure local session
			req.AddCookie(&http.Cookie{Name: "branchdam_session", Value: cookieVal})
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("GET %s local admin (both mode, non-empty authz.groups): status = %d, want %d (body: %s)", p, rr.Code, http.StatusOK, rr.Body.String())
			}
		}

		// Anonymous requests in both mode are still rejected.
		for _, p := range append(append([]string{}, openAPIPaths...), normalizedBypassPaths...) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.RemoteAddr = "203.0.113.9:5555"
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s anonymous (both mode, exposeOpenAPI=true): status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}
		}
	})

	t.Run("machine principal rejected on all OpenAPI and schema paths", func(t *testing.T) {
		for _, groups := range [][]string{nil, {"dam-admins"}} {
			mw := openAPIMiddleware(true, groups, nil, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			for _, p := range append(append([]string{}, openAPIPaths...), normalizedBypassPaths...) {
				req := httptest.NewRequest(http.MethodGet, p, nil)
				req = req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{
					Kind:          auth.KindMachine,
					Name:          "agent-1",
					Authenticated: true,
				}))
				rr := httptest.NewRecorder()
				mw.ServeHTTP(rr, req)

				if rr.Code != http.StatusForbidden {
					t.Errorf("GET %s KindMachine (groups=%v): status = %d, want %d", p, groups, rr.Code, http.StatusForbidden)
				}
			}
		}
	})
}

func TestHandleListPathRewrites(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().PathRewrites = []config.PathRewrite{
		{From: "D:\\Footage", To: "/storage/footage"},
		{From: "/Volumes/NAS", To: "/storage/nas"},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/config/path-rewrites", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/config/path-rewrites: status = %d, want %d", rr.Code, http.StatusOK)
	}

	var rewrites []PathRewriteDTO
	if err := json.NewDecoder(rr.Body).Decode(&rewrites); err != nil {
		t.Fatalf("decode json response: %v", err)
	}

	if len(rewrites) != 2 {
		t.Fatalf("got %d path rewrites, want 2", len(rewrites))
	}
	if rewrites[0].From != "D:\\Footage" || rewrites[0].To != "/storage/footage" {
		t.Errorf("rewrite 0 mismatch: %+v", rewrites[0])
	}
	if rewrites[1].From != "/Volumes/NAS" || rewrites[1].To != "/storage/nas" {
		t.Errorf("rewrite 1 mismatch: %+v", rewrites[1])
	}
}
