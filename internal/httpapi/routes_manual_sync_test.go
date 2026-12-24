package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sync"
)

func TestCreateManualEdge(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var n1, n2 sqlcgen.MediaNode

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m1", FilePath: "/m1.raw", FileName: "m1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: ".jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// 1. Create valid manual edge n1 -> n2
	body := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n2.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/edges status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var created edgeDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.SourceNodeID != n1.ID || created.TargetNodeID != n2.ID || created.Resolver != "manual" || created.ReviewState != "CONFIRMED" {
		t.Errorf("created edge = %+v, unexpected fields", created)
	}

	// 2. Self-loop attempt n1 -> n1 returns 422
	selfLoopBody := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n1.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rrSelf := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", selfLoopBody)
	if rrSelf.Code != http.StatusUnprocessableEntity {
		t.Errorf("self-loop status = %d, want 422", rrSelf.Code)
	}

	// 3. Cycle attempt n2 -> n1 (when n1 -> n2 exists) returns 409 Conflict
	cycleBody := map[string]any{
		"sourceNodeId":     n2.ID,
		"targetNodeId":     n1.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rrCycle := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", cycleBody)
	if rrCycle.Code != http.StatusConflict {
		t.Errorf("cycle status = %d, want 409, body = %s", rrCycle.Code, rrCycle.Body.String())
	}
}

// TestCreateManualEdgeRefusesProjectFileNodes backs #199: a manual edge must
// not use a project file (.drp/.fcpxml/.edl/.dam.json/.prproj) as the
// CHILD/target of an identity-ancestry relationship (DERIVED_FROM/
// FINAL_EXPORT/PROXY_OF) -- the edge is never created CONFIRMED. This is the
// dangerous shape: it would pass pipeline.PickWinningParent and make
// handleInheritMetadata run exiftool's write in-place against the project
// archive (WriteTags always targets the CHILD's file). There is no
// source-side (parent) refusal -- see
// TestCreateManualEdgeAllowsProjectFileAsSource for why that shape is
// hazard-free and must stay allowed.
func TestCreateManualEdgeRefusesProjectFileNodes(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var media, media2, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		media2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// 1. DERIVED_FROM with the project file as the CHILD (target) is refused.
	body := map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     proj.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("project-file-target status = %d, want 422, body = %s", rr.Code, rr.Body.String())
	}
	if got, want := strings.TrimSpace(rr.Body.String()), "cannot create an identity-ancestry edge targeting a project file"; !strings.Contains(got, want) {
		t.Errorf("project-file-target body = %q, want it to contain %q", got, want)
	}

	// 2. A normal media->media edge is still accepted (the refusal is scoped
	// to project files, not to the manual-edge path in general).
	rrOK := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     media2.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrOK.Code != http.StatusOK {
		t.Fatalf("media->media status = %d, want 200, body = %s", rrOK.Code, rrOK.Body.String())
	}

	// 3. No edge was created targeting the project file.
	byTarget, err := database.Reader.ListEdgesByTarget(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by target: %v", err)
	}
	if len(byTarget) != 0 {
		t.Errorf("expected no edges targeting the project file, got %d", len(byTarget))
	}
}

// TestCreateManualEdgeAllowsProjectSidecarTarget backs #199's scoping of the
// target-side project-file refusal: PROJECT_SIDECAR edges *legitimately*
// target a project file -- ProjectSidecarResolver.Resolve always makes the
// project file the child of such an edge (media node as parent/source). It is
// excluded from validParentRelationships, so it can never reach
// pipeline.PickWinningParent/handleInheritMetadata's exiftool call, and the manual
// path must keep allowing exactly the shape the automatic resolver emits.
func TestCreateManualEdgeAllowsProjectSidecarTarget(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var media, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// PROJECT_SIDECAR with the project file as the CHILD (target) -- the exact
	// shape ProjectSidecarResolver emits -- is accepted, not refused.
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     proj.ID,
		"relationshipType": "PROJECT_SIDECAR",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("PROJECT_SIDECAR->project-file status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var created edgeDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.SourceNodeID != media.ID || created.TargetNodeID != proj.ID || created.RelationshipType != "PROJECT_SIDECAR" {
		t.Errorf("created edge = %+v, unexpected fields", created)
	}

	// The edge really landed (CONFIRMED at insert time, manual resolver).
	byTarget, err := database.Reader.ListEdgesByTarget(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by target: %v", err)
	}
	if len(byTarget) != 1 || byTarget[0].RelationshipType != "PROJECT_SIDECAR" || byTarget[0].ReviewState != "CONFIRMED" {
		t.Errorf("edges targeting the project file = %+v, want exactly one CONFIRMED PROJECT_SIDECAR", byTarget)
	}
}

// TestCreateManualEdgeAllowsProjectFileAsSourceForNonAncestryRelationship
// backs the source-side scoping fix: DUPLICATE_OF is excluded from
// validParentRelationships, so it can never reach pipeline.PickWinningParent/
// handleInheritMetadata's exiftool call regardless of which endpoint is a
// project file -- a user marking two project files (or a project file and a
// media node) as DUPLICATE_OF poses none of the hazard the source-side
// refusal exists to close, and the web UI's ManualLinkModal lets the caller
// pick source/target freely for exactly this relationship type.
// TestCreateManualEdgeAllowsProjectFileAsSource backs Hermes's finding on
// #199's review: unlike the target/child side, a project file as the
// SOURCE/parent of ANY relationship type -- including the identity-ancestry
// ones (DERIVED_FROM/FINAL_EXPORT/PROXY_OF) -- poses no exiftool hazard and
// must be allowed. handleInheritMetadata's pipeline.LoadTagSet reads a node's tags
// entirely from the DB (ListNodeMetadata + promoted columns); it never runs
// exiftool against the PARENT's file, only WriteTags against the CHILD's.
// So a real use case like "this export is the FINAL_EXPORT of this .drp
// project" (ManualLinkModal already exposes source/target freely) must not
// be refused just because the parent happens to be a project file.
func TestCreateManualEdgeAllowsProjectFileAsSource(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var media, media2, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		media2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// DUPLICATE_OF with the project file as the SOURCE (parent) is accepted.
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     proj.ID,
		"targetNodeId":     media.ID,
		"relationshipType": "DUPLICATE_OF",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("DUPLICATE_OF project-source status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	// DERIVED_FROM (identity-ancestry) with the project file as the SOURCE
	// (parent) is ALSO accepted -- this is the shape the removed source-side
	// check used to wrongly refuse.
	rrAncestry := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     proj.ID,
		"targetNodeId":     media2.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrAncestry.Code != http.StatusOK {
		t.Fatalf("DERIVED_FROM project-source status = %d, want 200, body = %s", rrAncestry.Code, rrAncestry.Body.String())
	}

	bySource, err := database.Reader.ListEdgesBySource(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by source: %v", err)
	}
	if len(bySource) != 2 {
		t.Errorf("edges sourced from the project file = %+v, want 2 (DUPLICATE_OF and DERIVED_FROM)", bySource)
	}
}

// TestCreateManualEdgeRefusesArchivedEndpoint backs the #115 lifecycle-state
// guard: an ARCHIVED node passes the existence/FK check handleCreateEdge
// already performs, but a manual edge to or from it is never traversed by
// anything (v_media_edges_resolved / lineage walks all key off a live node),
// so it would be a dead write masquerading as a real link.
func TestCreateManualEdgeRefusesArchivedEndpoint(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var live, archived sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		live, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-live", FilePath: "/live.raw", FileName: "live.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		archived, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-archived", FilePath: "/archived.jpg", FileName: "archived.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	rrTarget := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     live.ID,
		"targetNodeId":     archived.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrTarget.Code != http.StatusNotFound {
		t.Errorf("archived-target status = %d, want 404, body = %s", rrTarget.Code, rrTarget.Body.String())
	}

	rrSource := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     archived.ID,
		"targetNodeId":     live.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrSource.Code != http.StatusNotFound {
		t.Errorf("archived-source status = %d, want 404, body = %s", rrSource.Code, rrSource.Body.String())
	}
}

// TestCreateManualEdgeMissingNodeReturns404 covers the node lookups
// handleCreateEdge now performs for its project-file check: a nonexistent
// source or target is a 404, not the 500 a foreign-key violation used to
// produce.
func TestCreateManualEdgeMissingNodeReturns404(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}

	rrMissingTarget := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     node.ID,
		"targetNodeId":     node.ID + 1,
		"relationshipType": "DERIVED_FROM",
	})
	if rrMissingTarget.Code != http.StatusNotFound {
		t.Errorf("missing target status = %d, want 404, body = %s", rrMissingTarget.Code, rrMissingTarget.Body.String())
	}

	rrMissingSource := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     node.ID + 1,
		"targetNodeId":     node.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrMissingSource.Code != http.StatusNotFound {
		t.Errorf("missing source status = %d, want 404, body = %s", rrMissingSource.Code, rrMissingSource.Body.String())
	}
}

// TestCreateManualEdgeSetsGraphStatusLinked backs M3's third fix: a manual
// edge is CONFIRMED at insert time (CreateManualMediaEdge), the same
// review_state write confirm/reject makes -- the target node's
// graph_status must reflect that immediately, not stay UNLINKED until an
// unrelated resolve pass happens to touch it.
func TestCreateManualEdgeSetsGraphStatusLinked(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	body := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n2.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/edges status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target node: %v", err)
	}
	if target.GraphStatus != "LINKED" {
		t.Errorf("target graph_status = %q, want LINKED", target.GraphStatus)
	}
}

// seedTwoUnlinkedNodes is a small shared fixture for the confirm/reject/
// manual-create tests below: two UNLINKED nodes in one storage location, no
// edge between them yet.
func seedTwoUnlinkedNodes(t *testing.T, database *db.DB) (n1, n2 sqlcgen.MediaNode) {
	t.Helper()
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: t.Name(), RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-1", FilePath: "/p-" + t.Name() + ".raw",
			FileName: "p.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-2", FilePath: "/c-" + t.Name() + ".jpg",
			FileName: "c.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}
	return n1, n2
}

// seedSyncLocation creates a storage location for seeding nodes.
func seedSyncLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	var locID int64
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "sync-loc", RootPath: root, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return locID
}

// seedSyncState inserts a remote_sync_state row via UpsertRemoteSyncState (the
// only sanctioned row-creation path). Returns the upserted row.
func seedSyncState(t *testing.T, database *db.DB, nodeID int64, remote, status string, lastError string, lastAttemptAt int64) sqlcgen.RemoteSyncState {
	t.Helper()
	var row sqlcgen.RemoteSyncState
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var errStr sql.NullString
		if lastError != "" {
			errStr = sql.NullString{String: lastError, Valid: true}
		}
		var attempt sql.NullInt64
		if lastAttemptAt != 0 {
			attempt = sql.NullInt64{Int64: lastAttemptAt, Valid: true}
		}
		var err error
		row, err = q.UpsertRemoteSyncState(context.Background(), sqlcgen.UpsertRemoteSyncStateParams{
			NodeID: nodeID, Remote: remote, SyncStatus: status,
			RemoteAssetID: sql.NullString{}, LastError: errStr, LastAttemptAt: attempt,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed sync state: %v", err)
	}
	return row
}

func TestAssetSyncStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "asset.jpg"), "uuid-sync-status")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom: 500", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PUSHED", "", now)

	t.Run("returns both remotes with expected fields", func(t *testing.T) {
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync-status", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var got struct {
			Sync []syncStateDTO `json:"sync"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(got.Sync) != 2 {
			t.Fatalf("got %d sync rows, want 2: %+v", len(got.Sync), got.Sync)
		}
		byRemote := map[string]syncStateDTO{}
		for _, r := range got.Sync {
			byRemote[r.Remote] = r
		}
		immich, ok := byRemote["IMMICH"]
		if !ok {
			t.Fatalf("missing IMMICH row: %+v", byRemote)
		}
		if immich.SyncStatus != "PUSH_FAILED" {
			t.Errorf("IMMICH syncStatus = %q, want PUSH_FAILED", immich.SyncStatus)
		}
		if immich.LastError == nil || *immich.LastError != "boom: 500" {
			t.Errorf("IMMICH lastError = %v, want boom: 500", immich.LastError)
		}
		if immich.LastAttemptAt == nil || *immich.LastAttemptAt != now {
			t.Errorf("IMMICH lastAttemptAt = %v, want %d", immich.LastAttemptAt, now)
		}

		gp, ok := byRemote["GOOGLE_PHOTOS"]
		if !ok {
			t.Fatalf("missing GOOGLE_PHOTOS row: %+v", byRemote)
		}
		if gp.SyncStatus != "PUSHED" {
			t.Errorf("GOOGLE_PHOTOS syncStatus = %q, want PUSHED", gp.SyncStatus)
		}
		if gp.LastError != nil {
			t.Errorf("GOOGLE_PHOTOS lastError = %v, want nil", gp.LastError)
		}
	})

	t.Run("surfaces retryCount and exhausted once a row hits the retry bound", func(t *testing.T) {
		below := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "below-bound.jpg"), "uuid-sync-status-below")
		atBound := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "at-bound.jpg"), "uuid-sync-status-at-bound")
		seedSyncState(t, database, below.ID, "IMMICH", "PUSH_FAILED", "boom", now)
		seedSyncState(t, database, atBound.ID, "IMMICH", "PUSH_FAILED", "boom", now)

		markFailed := func(t *testing.T, nodeID int64, times int) {
			t.Helper()
			for i := 0; i < times; i++ {
				if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
					return q.MarkRemoteSyncStateFailed(context.Background(), sqlcgen.MarkRemoteSyncStateFailedParams{
						NodeID: nodeID, Remote: "IMMICH", LastError: sql.NullString{String: "boom", Valid: true},
					})
				}); err != nil {
					t.Fatalf("mark failed (%d): %v", i, err)
				}
			}
		}
		markFailed(t, below.ID, sync.DefaultMaxSyncRetries-1)
		markFailed(t, atBound.ID, sync.DefaultMaxSyncRetries)

		get := func(t *testing.T, nodeID int64) syncStateDTO {
			t.Helper()
			rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(nodeID)+"/sync-status", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
			}
			var got struct {
				Sync []syncStateDTO `json:"sync"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			for _, r := range got.Sync {
				if r.Remote == "IMMICH" {
					return r
				}
			}
			t.Fatalf("missing IMMICH row: %+v", got.Sync)
			return syncStateDTO{}
		}

		belowDTO := get(t, below.ID)
		if belowDTO.RetryCount != int64(sync.DefaultMaxSyncRetries-1) {
			t.Errorf("below-bound retryCount = %d, want %d", belowDTO.RetryCount, sync.DefaultMaxSyncRetries-1)
		}
		if belowDTO.Exhausted {
			t.Errorf("below-bound exhausted = true, want false")
		}

		atBoundDTO := get(t, atBound.ID)
		if atBoundDTO.RetryCount != int64(sync.DefaultMaxSyncRetries) {
			t.Errorf("at-bound retryCount = %d, want %d", atBoundDTO.RetryCount, sync.DefaultMaxSyncRetries)
		}
		if !atBoundDTO.Exhausted {
			t.Errorf("at-bound exhausted = false, want true")
		}
	})

	t.Run("unknown asset 404s", func(t *testing.T) {
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/sync-status", nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rr.Code)
		}
	})

	// Finding K: handleSyncRetry and handleInheritMetadata both 404 an
	// ARCHIVED node; handleAssetSyncStatus previously didn't, despite the
	// three handlers sitting adjacent.
	t.Run("ARCHIVED asset 404s", func(t *testing.T) {
		archived := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "archived-status.jpg"), "uuid-sync-status-archived")
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.ArchiveMediaNode(context.Background(), archived.ID)
		}); err != nil {
			t.Fatalf("archive node: %v", err)
		}
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(archived.ID)+"/sync-status", nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404 for ARCHIVED node", rr.Code)
		}
	})
}

func TestSyncRetryRequeuesFailed(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry.jpg"), "uuid-sync-retry")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom: 500", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PUSHED", "", now)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 1 {
		t.Errorf("requeued = %d, want 1 (only the PUSH_FAILED row)", out.Requeued)
	}

	rows, err := database.Reader.ListRemoteSyncStateByNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("list sync state: %v", err)
	}
	byRemote := map[string]sqlcgen.RemoteSyncState{}
	for _, r := range rows {
		byRemote[r.Remote] = r
	}
	immich, ok := byRemote["IMMICH"]
	if !ok {
		t.Fatalf("missing IMMICH row after retry: %+v", byRemote)
	}
	if immich.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("IMMICH syncStatus after retry = %q, want PENDING_CLOUD_PUSH", immich.SyncStatus)
	}
	if immich.LastError.Valid {
		t.Errorf("IMMICH lastError after retry = %q, want cleared", immich.LastError.String)
	}
	if gp, ok := byRemote["GOOGLE_PHOTOS"]; !ok || gp.SyncStatus != "PUSHED" {
		t.Errorf("GOOGLE_PHOTOS should stay PUSHED and uncounted: %+v", gp)
	}
}

// TestSyncRetryResetsRetryCount covers the gap an independent review of #200
// found: a manual retry must restore a full automatic-retry budget, not just
// buy one more attempt before immediately re-hitting
// ResetRemoteSyncStateFailed's bound on the very next failure.
func TestSyncRetryResetsRetryCount(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry-count.jpg"), "uuid-sync-retry-count")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom", now)
	// Drive retry_count above 0 via the real failure transition, mirroring
	// internal/sync's own tests -- not a direct column poke.
	for i := 0; i < 3; i++ {
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkRemoteSyncStateFailed(context.Background(), sqlcgen.MarkRemoteSyncStateFailedParams{
				NodeID: node.ID, Remote: "IMMICH", LastError: sql.NullString{String: "boom", Valid: true},
			})
		}); err != nil {
			t.Fatalf("mark failed (%d): %v", i, err)
		}
	}
	before, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get before retry: %v", err)
	}
	if before.RetryCount != 3 {
		t.Fatalf("test setup: retry_count = %d, want 3", before.RetryCount)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get after retry: %v", err)
	}
	if after.RetryCount != 0 {
		t.Errorf("retry_count after manual retry = %d, want 0 (operator's fix must restore a full retry budget)", after.RetryCount)
	}
	if after.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("sync_status after manual retry = %q, want PENDING_CLOUD_PUSH", after.SyncStatus)
	}
}

// TestSyncRetryLeavesLastAttemptAtUntouched covers finding K: a manual retry
// must not bump last_attempt_at, or ListRemoteSyncStateByStatus's
// oldest-attempt-first claim ordering sends the row an operator just
// explicitly asked to retry to the BACK of the queue -- behind every row the
// automatic ResetRemoteSyncStateFailed recovery already reset (which leaves
// last_attempt_at alone). This is the property that makes the two retry
// paths for the same transition agree.
func TestSyncRetryLeavesLastAttemptAtUntouched(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry-attempt-at.jpg"), "uuid-sync-retry-attempt-at")

	oldAttempt := time.Now().Add(-1 * time.Hour).Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom", oldAttempt)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get after retry: %v", err)
	}
	if !after.LastAttemptAt.Valid || after.LastAttemptAt.Int64 != oldAttempt {
		t.Errorf("last_attempt_at after manual retry = %+v, want unchanged at %d -- a manual retry must claim promptly, not sort behind rows the automatic recovery already reset",
			after.LastAttemptAt, oldAttempt)
	}
	if after.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("sync_status after manual retry = %q, want PENDING_CLOUD_PUSH", after.SyncStatus)
	}
}

func TestSyncRetrySkipsInFlightAndQueued(t *testing.T) {
	t.Parallel()
	// A PUSHING (in-flight) or PENDING_CLOUD_PUSH (already queued) row must
	// never be regressed by a manual retry -- only PUSH_FAILED rows are
	// re-claimed. The remote CHECK constraint allows only IMMICH /
	// GOOGLE_PHOTOS, so use a separate node to hold these statuses.
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "inflight.jpg"), "uuid-sync-inflight")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSHING", "", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PENDING_CLOUD_PUSH", "", now)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 0 {
		t.Errorf("requeued = %d, want 0 (PUSHING/PENDING rows are never re-claimed)", out.Requeued)
	}

	rows, err := database.Reader.ListRemoteSyncStateByNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("list sync state: %v", err)
	}
	byRemote := map[string]sqlcgen.RemoteSyncState{}
	for _, r := range rows {
		byRemote[r.Remote] = r
	}
	if imm, ok := byRemote["IMMICH"]; !ok || imm.SyncStatus != "PUSHING" {
		t.Errorf("IMMICH should stay PUSHING (in flight): %+v", imm)
	}
	if gp, ok := byRemote["GOOGLE_PHOTOS"]; !ok || gp.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("GOOGLE_PHOTOS should stay PENDING_CLOUD_PUSH (already queued): %+v", gp)
	}
}

func TestSyncRetryArchived404(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "archived.jpg"), "uuid-sync-archived")
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(context.Background(), node.ID)
	})
	if err != nil {
		t.Fatalf("archive node: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for ARCHIVED node", rr.Code)
	}
}

func TestSyncRetryNoRowsRequeuesZero(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "norows.jpg"), "uuid-sync-norows")

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 0 {
		t.Errorf("requeued = %d, want 0 for a node with no remote_sync_state rows", out.Requeued)
	}

	rrGet := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync-status", nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("sync-status status = %d, body = %s", rrGet.Code, rrGet.Body.String())
	}
	var got struct {
		Sync []syncStateDTO `json:"sync"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Sync == nil || len(got.Sync) != 0 {
		t.Errorf("sync array = %+v, want empty", got.Sync)
	}
}

func TestSyncRetryRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/1/sync/retry", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for non-admin on sync/retry", rr.Code)
	}
}
