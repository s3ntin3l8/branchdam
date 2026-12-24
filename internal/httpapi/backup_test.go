package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/audit"
)

func TestPostBackup(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, "/api/v1/backup", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, `"name":"branchdam-manual-`) || !strings.Contains(body, `"sizeBytes":`) {
		t.Errorf("body = %s, want the file name and size", body)
	}
	if _, _, ok := findActorAuditRow(t, srv, audit.EventBackup); !ok {
		t.Error("no server.backup actor_audit row")
	}
}

func TestPostBackup_NonAdminForbidden(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)

	req := adminReq(http.MethodPost, "/api/v1/backup", nil)
	req.Header.Set("X-Authentik-Groups", "viewers")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403, body=%s", rr.Code, rr.Body.String())
	}
	if _, _, ok := findActorAuditRow(t, srv, audit.EventBackup); ok {
		t.Error("a refused backup wrote an audit row")
	}
}
