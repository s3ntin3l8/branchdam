package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
)

// TestAgentRebase_RefusesTrashedNode: RebaseNodePathByUUID sets
// lifecycle_state='ACTIVE' unconditionally, so before this check the device
// that created a node could rebase it straight out of the trash, undoing a
// user's delete. The node here is owned by the calling device, so the 404
// comes from the TRASHED refusal (the same answer as for ARCHIVED), not
// from the ownership check.
func TestAgentRebase_RefusesTrashedNode(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	trashedUUID := "018f0000-0000-7000-8000-0000000000ab"
	originalPath := filepath.Join(staging, "deleted.mov")
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          trashedUUID,
			StorageLocationID: 1,
			FilePath:          originalPath,
			FileName:          "deleted.mov",
			LifecycleState:    "TRASHED",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		}); err != nil {
			return err
		}
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: trashedUUID, AgentID: "test-device"})
	})
	if err != nil {
		t.Fatalf("seed trashed node: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   trashedUUID,
		"targetPath": filepath.Join(exports, "resurrected.mov"),
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("rebase of trashed node status = %d, want 404 Not Found, body = %s", rr.Code, rr.Body.String())
	}

	node, err := database.Reader.GetMediaNodeByUUID(ctx, trashedUUID)
	if err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if node.LifecycleState != "TRASHED" {
		t.Errorf("lifecycle_state = %q, want TRASHED -- a refused rebase must not restore the node", node.LifecycleState)
	}
	if node.FilePath != originalPath {
		t.Errorf("file_path = %q, want unchanged %q", node.FilePath, originalPath)
	}
}

func TestAgentRebase_LinksCreatedNodeToExistingMaster(t *testing.T) {
	t.Parallel()
	srv, database, _, _, exports, _ := serverWithGuard(t)
	srv.engine = graph.NewEngine(database, nil,
		graph.NewProjectSidecarResolver(nil, srv.guard),
		graph.XMPOriginalDocumentIDResolver{},
		graph.FilenameStemResolver{Guard: srv.guard},
		graph.HeuristicSpatialTemporalResolver{},
	)
	ctx := context.Background()

	var master sqlcgen.MediaNode
	masterPath := filepath.Join(exports, "A001_C001.CR2")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		master, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "018f0000-0000-7000-8000-000000000201",
			StorageLocationID: 1,
			FilePath:          masterPath,
			FileName:          "A001_C001.CR2",
			FileExt:           "cr2",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed master: %v", err)
	}

	manifestPath := filepath.Join(exports, "edit.dam.json")
	manifest := `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"` + masterPath + `","role":"media"}]}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	childUUID := "018f0000-0000-7000-8000-000000000202"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   childUUID,
		"targetPath": manifestPath,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("rebase status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	child, err := database.Reader.GetMediaNodeByUUID(ctx, childUUID)
	if err != nil {
		t.Fatalf("reload child: %v", err)
	}
	if child.GraphStatus != "LINKED" {
		t.Fatalf("child graph_status = %q, want LINKED", child.GraphStatus)
	}
	edges, err := database.Reader.ListEdgesByTarget(ctx, child.ID)
	if err != nil || len(edges) != 1 || edges[0].SourceNodeID != master.ID {
		t.Fatalf("child edges = %+v (err=%v), want 1 edge from master %d", edges, err, master.ID)
	}
}
