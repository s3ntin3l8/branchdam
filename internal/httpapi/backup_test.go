package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestPostBackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := newAuditWiredServerAt(t, filepath.Join(dir, "backup.db"), true, true, nil)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, "/api/v1/backup", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		Name      string `json:"name"`
		SizeBytes int64  `json:"sizeBytes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !strings.HasPrefix(body.Name, "branchdam-manual-") {
		t.Errorf("name = %q, want a manual backup name", body.Name)
	}
	info, err := os.Stat(filepath.Join(dir, "backups", body.Name))
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if info.Size() != body.SizeBytes {
		t.Errorf("sizeBytes = %d, file is %d", body.SizeBytes, info.Size())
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

func TestPostBackup_ConcurrentConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// No audit or attribution: nothing but the backup itself may wait for the
	// writer this test holds.
	srv := newAuditWiredServerAt(t, filepath.Join(dir, "backup.db"), false, false, nil)

	held, release, txDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		txDone <- srv.db.InTx(context.Background(), func(*sqlcgen.Queries) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held

	first := make(chan error, 1)
	go func() {
		_, err := srv.db.Backup(context.Background())
		first <- err
	}()
	// The .partial file appears once the first backup holds the backup lock;
	// it then waits for the writer.
	deadline := time.After(time.Minute)
	for {
		partial, err := filepath.Glob(filepath.Join(dir, "backups", "*.partial"))
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if len(partial) == 1 {
			break
		}
		select {
		case <-deadline:
			close(release)
			t.Fatal("the first backup never started")
		case <-time.After(time.Millisecond):
		}
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, "/api/v1/backup", nil))
	close(release)
	if rr.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409, body=%s", rr.Code, rr.Body.String())
	}
	if err := <-txDone; err != nil {
		t.Errorf("InTx: %v", err)
	}
	if err := <-first; err != nil {
		t.Errorf("first backup: %v", err)
	}
}
