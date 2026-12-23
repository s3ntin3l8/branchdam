package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
)

// TestRebasedMasterAuthorisesPruneOnlyAfterRehash: once a device rebases a
// verified master, its proxy is no longer prunable and node-status no longer
// reports it verified, until internal/rehash has read the file at the new
// path and matched it. Different bytes there never restore it.
func TestRebasedMasterAuthorisesPruneOnlyAfterRehash(t *testing.T) {
	t.Parallel()
	content := []byte("the bytes the agent actually wrote")
	for _, tc := range []struct {
		name         string
		moved        []byte
		wantVerified bool
	}{
		{"same bytes", content, true},
		{"other bytes of the same size", bytes.Repeat([]byte("x"), len(content)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			srv, database, guard, staging, _, archive := serverWithGuard(t)
			hash, err := hashing.FullHash(bytes.NewReader(content))
			if err != nil {
				t.Fatal(err)
			}
			masterUUID, _, cacheID := agentAssertedMaster(t, srv, database, staging, archive, content, hash)
			worker := rehash.NewWorker(database, guard, nil)
			if stats, err := worker.ProcessBatch(ctx); err != nil || stats.Matched != 1 {
				t.Fatalf("ProcessBatch = %+v, %v; want one match", stats, err)
			}
			if !nodeStatusVerified(t, srv, masterUUID) || !planIncludes(t, database, cacheID) {
				t.Fatal("precondition: the master must be verified before the rebase")
			}

			target := filepath.Join(archive, "moved.mov")
			if err := os.WriteFile(target, tc.moved, 0o644); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
				"nodeUuid": masterUUID, "targetPath": target, "fullHash": hash,
				"mtimeUnix": info.ModTime().Unix(), "sizeBytes": info.Size(),
			}))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-API-Key", routeTestAgentKey)
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("rebase = %d, body = %s", rr.Code, rr.Body.String())
			}

			if nodeStatusVerified(t, srv, masterUUID) {
				t.Error("node-status verified = true before the new path was read")
			}
			if planIncludes(t, database, cacheID) {
				t.Error("prune.Plan offers the proxy before the new path was read")
			}

			if _, err := worker.ProcessBatch(ctx); err != nil {
				t.Fatal(err)
			}
			if got := nodeStatusVerified(t, srv, masterUUID); got != tc.wantVerified {
				t.Errorf("node-status verified after re-hash = %v, want %v", got, tc.wantVerified)
			}
			if got := planIncludes(t, database, cacheID); got != tc.wantVerified {
				t.Errorf("prune.Plan offers the proxy after re-hash = %v, want %v", got, tc.wantVerified)
			}
		})
	}
}
