package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func resolveSnapshotServer(t *testing.T) (*Server, *db.DB, string, string) {
	t.Helper()
	return resolveSnapshotServerAt(t, filepath.Join(t.TempDir(), "resolve.db"))
}

func resolveSnapshotServerAt(t *testing.T, dbPath string) (*Server, *db.DB, string, string) {
	t.Helper()
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	var virtualID, mediaID int64
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		v, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: 1,
		})
		if err != nil {
			return err
		}
		virtualID = v.ID
		m, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mediaID = m.ID
		_, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018f0000-0000-7000-8000-000000000101", StorageLocationID: mediaID,
			FilePath: "/storage/media/a.mov", FileName: "a.mov", FileExt: "mov",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database,
		Guard: storage.NewGuard([]storage.Location{
			{ID: virtualID, Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: true},
			{ID: mediaID, Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS"},
		}),

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	return srv, database, "018f0000-0000-7000-8000-000000000102", "018f0000-0000-7000-8000-000000000101"
}

func postResolveSnapshot(t testing.TB, srv *Server, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/resolve-snapshot", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func resolveSnapshotBody(timelineUUID, sourceUUID, path, clipName string) map[string]any {
	evidence := map[string]any{"mediaFilePath": path, "timelineId": "tl1", "clipName": clipName}
	return map[string]any{
		"agentId": "test-device", "scopeId": strings.Repeat("a", 64),
		"timelines": []map[string]any{{
			"timelineId": "tl1", "nodeUuid": timelineUUID,
			"filePath":    "/virtual/resolve/" + timelineUUID,
			"displayName": "Resolve: Master", "evidenceJson": map[string]any{"timelineName": "Master"},
		}},
		"memberships": []map[string]any{{
			"timelineId": "tl1", "mediaFilePath": path,
			"sourceNodeUuid": sourceUUID, "evidenceJson": evidence,
		}},
	}
}

func TestResolveSnapshotCreateRefreshAndSoftDetach(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"created":1`) {
		t.Fatalf("initial snapshot = %d %s", rr.Code, rr.Body.String())
	}
	ctx := context.Background()
	target, err := database.Reader.GetMediaNodeByUUID(ctx, targetUUID)
	if err != nil {
		t.Fatal(err)
	}
	assertOrigin(t, database, targetUUID, "", routeTestDevice)
	metadata, err := database.Reader.ListNodeMetadata(ctx, target.ID)
	if err != nil || len(metadata) != 1 || metadata[0].Source != "resolve_snapshot_evidence" {
		t.Fatalf("snapshot metadata slot = %+v, %v", metadata, err)
	}
	edges, err := database.Reader.ListEdgesByTarget(ctx, target.ID)
	if err != nil || len(edges) != 1 {
		t.Fatalf("initial edges = %d, %v", len(edges), err)
	}
	firstID := edges[0].ID
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unchanged":1`) {
		t.Fatalf("unchanged snapshot = %d %s", rr.Code, rr.Body.String())
	}
	member := body["memberships"].([]map[string]any)[0]
	member["evidenceJson"].(map[string]any)["clipName"] = "edited"
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"refreshed":1`) {
		t.Fatalf("edited snapshot = %d %s", rr.Code, rr.Body.String())
	}
	updated, err := database.Reader.GetMediaEdge(ctx, firstID)
	if err != nil || !strings.Contains(updated.EvidenceJson, "edited") {
		t.Fatalf("updated edge = %+v, %v", updated, err)
	}
	body["memberships"] = []map[string]any{}
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"removed":1`) {
		t.Fatalf("removed snapshot = %d %s", rr.Code, rr.Body.String())
	}
	retained, err := database.Reader.GetMediaEdge(ctx, firstID)
	if err != nil || retained.IsActive != 0 {
		t.Fatalf("retained inactive edge = %+v, %v", retained, err)
	}
	edges, err = database.Reader.ListEdgesByTarget(ctx, target.ID)
	if err != nil || len(edges) != 0 {
		t.Fatalf("active edges after removal = %d, %v", len(edges), err)
	}
}

func TestResolveSnapshotUnresolvedAndReviewedSafety(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\gone.mov", "original")
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("initial snapshot: %d %s", rr.Code, rr.Body.String())
	}
	target, _ := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID)
	edges, _ := database.Reader.ListEdgesByTarget(context.Background(), target.ID)
	edgeID := edges[0].ID
	member := body["memberships"].([]map[string]any)[0]
	delete(member, "sourceNodeUuid")
	delete(member, "evidenceJson")
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unresolved":1`) {
		t.Fatalf("unresolved snapshot: %d %s", rr.Code, rr.Body.String())
	}
	active, _ := database.Reader.GetMediaEdge(context.Background(), edgeID)
	if active.IsActive != 1 {
		t.Fatal("unresolved membership removed an existing edge")
	}
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{ID: edgeID, ReviewedBy: sql.NullString{String: "human", Valid: true}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	body["memberships"] = []map[string]any{}
	body["timelines"] = []map[string]any{}
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"reviewedConflicts":1`) {
		t.Fatalf("reviewed removal: %d %s", rr.Code, rr.Body.String())
	}
	retained, _ := database.Reader.GetMediaEdge(context.Background(), edgeID)
	if retained.IsActive != 1 || retained.ReviewState != "CONFIRMED" {
		t.Fatalf("human-reviewed edge changed: %+v", retained)
	}
}

func TestResolveSnapshotUnresolvedAliasProtectsExistingEdge(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	member := body["memberships"].([]map[string]any)[0]
	member["evidenceJson"].(map[string]any)["mediaFilePaths"] = []string{"D:\\a.mov", "D:\\alias.mov"}
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("initial alias snapshot: %d %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := database.Reader.ListEdgesByTarget(context.Background(), target.ID)
	if err != nil || len(edges) != 1 {
		t.Fatalf("initial alias edges = %d, %v", len(edges), err)
	}
	edgeID := edges[0].ID

	body["memberships"] = []map[string]any{{
		"timelineId": "tl1", "mediaFilePath": "D:\\alias.mov",
	}}
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unresolved":1`) {
		t.Fatalf("unresolved alias snapshot: %d %s", rr.Code, rr.Body.String())
	}
	protected, err := database.Reader.GetMediaEdge(context.Background(), edgeID)
	if err != nil || protected.IsActive != 1 {
		t.Fatalf("unresolved alias detached edge = %+v, %v", protected, err)
	}

	body["memberships"] = []map[string]any{{
		"timelineId": "tl1", "mediaFilePath": "D:\\unrelated.mov",
	}}
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"removed":1`) {
		t.Fatalf("unrelated unresolved snapshot: %d %s", rr.Code, rr.Body.String())
	}
	removed, err := database.Reader.GetMediaEdge(context.Background(), edgeID)
	if err != nil || removed.IsActive != 0 {
		t.Fatalf("unrelated unresolved path retained edge = %+v, %v", removed, err)
	}
}

func TestResolveSnapshotRollbackAndAgentIsolation(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	// Fails inside the transaction, after the timeline node was inserted.
	body["legacyTimelineNodeUuids"] = []string{"not-a-uuid"}
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d %s", rr.Code, rr.Body.String())
	}
	var conflict map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("conflict body is not JSON: %v (%s)", err, rr.Body.String())
	}
	if conflict["code"] != apierr.CodeSnapshotConflict {
		t.Fatalf("conflict code = %v, want %s (body %s)", conflict["code"], apierr.CodeSnapshotConflict, rr.Body.String())
	}
	if _, err := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID); err == nil {
		t.Fatal("failed snapshot committed its timeline node")
	}
	delete(body, "legacyTimelineNodeUuids")
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("initial agent snapshot = %d %s", rr.Code, rr.Body.String())
	}
	body["agentId"] = "agent-b"
	rr = postResolveSnapshot(t, srv, body)
	// Cross-agent claim: the agent auth chain rejects the mismatched
	// agentId at the middleware level (403 Forbidden) before the
	// handler can check for a source conflict (409).
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-agent claim status = %d %s", rr.Code, rr.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSnapshotSkipsTrashedAndUnknownSources(t *testing.T) {
	t.Parallel()
	const liveUUID = "018f0000-0000-7000-8000-000000000103"
	for _, tc := range []struct {
		name, sentUUID, lifecycle, path string
	}{
		{name: "trashed", lifecycle: "TRASHED", path: "D:\\a.mov"},
		// The edge's recorded paths do not include the member's: the node id
		// alone has to protect it.
		{name: "trashed under a new path", lifecycle: "TRASHED", path: "D:\\moved.mov"},
		{name: "missing", lifecycle: "MISSING", path: "D:\\a.mov"},
		{name: "unknown uuid", sentUUID: "018f0000-0000-7000-8000-000000000999", lifecycle: "ACTIVE", path: "D:\\a.mov"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
			ctx := context.Background()
			body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
			if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
				t.Fatalf("initial snapshot: %d %s", rr.Code, rr.Body.String())
			}
			target, err := database.Reader.GetMediaNodeByUUID(ctx, targetUUID)
			if err != nil {
				t.Fatal(err)
			}
			edges, err := database.Reader.ListEdgesByTarget(ctx, target.ID)
			if err != nil || len(edges) != 1 {
				t.Fatalf("initial edges = %d, %v", len(edges), err)
			}
			before, err := database.Reader.GetMediaEdge(ctx, edges[0].ID)
			if err != nil {
				t.Fatal(err)
			}

			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				source, err := q.GetMediaNodeByUUID(ctx, sourceUUID)
				if err != nil {
					return err
				}
				if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid: liveUUID, StorageLocationID: source.StorageLocationID,
					FilePath: "/storage/media/b.mov", FileName: "b.mov", FileExt: "mov",
					IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				}); err != nil {
					return err
				}
				switch tc.lifecycle {
				case "TRASHED":
					return q.MarkNodeTrashed(ctx, source.ID)
				case "MISSING":
					return q.MarkNodeMissing(ctx, source.ID)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			sent := tc.sentUUID
			if sent == "" {
				sent = sourceUUID
			}
			body = resolveSnapshotBody(targetUUID, sent, tc.path, "edited")
			body["memberships"] = append(body["memberships"].([]map[string]any), map[string]any{
				"timelineId": "tl1", "mediaFilePath": "D:\\b.mov", "sourceNodeUuid": liveUUID,
				"evidenceJson": map[string]any{"mediaFilePath": "D:\\b.mov", "timelineId": "tl1"},
			})
			rr := postResolveSnapshot(t, srv, body)
			var got ResolveSnapshotResult
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			want := ResolveSnapshotResult{Created: 1, Unresolved: 1}
			if rr.Code != http.StatusOK || got != want {
				t.Fatalf("snapshot = %d %s, want %+v", rr.Code, rr.Body.String(), want)
			}
			after, err := database.Reader.GetMediaEdge(ctx, before.ID)
			if err != nil || after != before {
				t.Fatalf("skipped source's edge changed: %+v -> %+v, %v", before, after, err)
			}
			edges, err = database.Reader.ListEdgesByTarget(ctx, target.ID)
			if err != nil || len(edges) != 2 {
				t.Fatalf("edges after snapshot = %d, %v", len(edges), err)
			}
		})
	}
}

func TestResolveSnapshotRejectsDuplicateResolvedSourceAliases(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\A.mov", "upper")
	body["memberships"] = append(body["memberships"].([]map[string]any), map[string]any{
		"timelineId": "tl1", "mediaFilePath": "D:\\a.mov", "sourceNodeUuid": sourceUUID,
		"evidenceJson": map[string]any{"mediaFilePath": "D:\\a.mov", "timelineId": "tl1", "clipName": "lower"},
	})
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "duplicate Resolve source membership") {
		t.Fatalf("duplicate source aliases = %d %s", rr.Code, rr.Body.String())
	}
	if _, err := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rejected alias snapshot committed timeline node: %v", err)
	}
}

func TestResolveSnapshotRejectsDuplicateTimelineNodeUUIDs(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	body["timelines"] = append(body["timelines"].([]map[string]any), map[string]any{
		"timelineId": "tl2", "nodeUuid": targetUUID,
		"filePath": "/virtual/resolve/" + targetUUID, "displayName": "Resolve: Duplicate",
		"evidenceJson": map[string]any{"timelineName": "Duplicate"},
	})
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "duplicate Resolve timeline nodeUuid") {
		t.Fatalf("duplicate timeline node UUID = %d %s", rr.Code, rr.Body.String())
	}
	if _, err := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rejected duplicate timeline committed node: %v", err)
	}
}

func TestResolveSnapshotEmptyDatabaseRetiresPriorTimelineEdges(t *testing.T) {
	t.Parallel()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("initial snapshot: %d %s", rr.Code, rr.Body.String())
	}
	body["timelines"] = []map[string]any{}
	body["memberships"] = []map[string]any{}
	rr := postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"removed":1`) {
		t.Fatalf("empty database snapshot: %d %s", rr.Code, rr.Body.String())
	}
	target, err := database.Reader.GetMediaNodeByUUID(context.Background(), targetUUID)
	if err != nil {
		t.Fatalf("empty snapshot removed the virtual timeline node: %v", err)
	}
	edges, err := database.Reader.ListEdgesByTarget(context.Background(), target.ID)
	if err != nil || len(edges) != 0 {
		t.Fatalf("old timeline active edges = %d, err = %v", len(edges), err)
	}
	body = resolveSnapshotBody(targetUUID, sourceUUID, "D:\\a.mov", "original")
	rr = postResolveSnapshot(t, srv, body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"refreshed":1`) {
		t.Fatalf("media return snapshot: %d %s", rr.Code, rr.Body.String())
	}
	edges, err = database.Reader.ListEdgesByTarget(context.Background(), target.ID)
	if err != nil || len(edges) != 1 || edges[0].IsActive != 1 {
		t.Fatalf("recovered timeline edges = %+v, err = %v", edges, err)
	}
}

func TestResolveSnapshotLinksTimelineToExistingMasterViaEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	srv.engine = graph.NewEngine(database, nil,
		graph.NewProjectSidecarResolver(nil, srv.guard),
		graph.XMPOriginalDocumentIDResolver{},
		graph.FilenameStemResolver{Guard: srv.guard},
		graph.HeuristicSpatialTemporalResolver{},
	)

	master, err := database.Reader.GetMediaNodeByUUID(ctx, sourceUUID)
	if err != nil {
		t.Fatal(err)
	}

	// Send snapshot with empty memberships so only ResolveAndCommit + evidence_reference can link it.
	body := map[string]any{
		"agentId": "test-device", "scopeId": strings.Repeat("b", 64),
		"timelines": []map[string]any{{
			"timelineId": "tl1", "nodeUuid": targetUUID,
			"filePath":     "/virtual/resolve/" + targetUUID,
			"displayName":  "Main Timeline",
			"evidenceJson": map[string]any{"mediaFilePaths": []string{"/workstation/a.mov"}},
		}},
		"memberships": []map[string]any{},
	}
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("initial snapshot = %d %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByUUID(ctx, targetUUID)
	if err != nil {
		t.Fatal(err)
	}
	if target.GraphStatus != "LINKED" {
		t.Fatalf("timeline graph_status = %q, want LINKED", target.GraphStatus)
	}
	edges, err := database.Reader.ListEdgesByTarget(ctx, target.ID)
	if err != nil || len(edges) != 1 || edges[0].SourceNodeID != master.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" || edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Fatalf("unexpected edges after initial snapshot: %+v (err=%v)", edges, err)
	}

	// Index a second master and re-send the same timeline (now non-inserted) with updated evidenceJson.
	var secondMaster sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		secondMaster, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018f0000-0000-7000-8000-000000000103", StorageLocationID: master.StorageLocationID,
			FilePath: "/storage/media/b.mov", FileName: "b.mov", FileExt: "mov",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	body["timelines"].([]map[string]any)[0]["evidenceJson"] = map[string]any{
		"mediaFilePaths": []string{"/workstation/a.mov", "/workstation/b.mov"},
	}
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("refresh snapshot = %d %s", rr.Code, rr.Body.String())
	}

	edges, err = database.Reader.ListEdgesByTarget(ctx, target.ID)
	if err != nil || len(edges) != 2 {
		t.Fatalf("edges after refresh snapshot = %d (%+v), want 2 (err=%v)", len(edges), edges, err)
	}
	foundSecond := false
	for _, e := range edges {
		if e.SourceNodeID == secondMaster.ID && e.RelationshipType == "PROJECT_SIDECAR" {
			foundSecond = true
		}
	}
	if !foundSecond {
		t.Fatalf("expected second master %d to be linked on refreshed timeline, got %+v", secondMaster.ID, edges)
	}
}

func TestResolveSnapshotMemberAlsoInTimelineEvidenceDoesNotCollide(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	srv.engine = graph.NewEngine(database, nil,
		graph.NewProjectSidecarResolver(nil, srv.guard),
		graph.XMPOriginalDocumentIDResolver{},
		graph.FilenameStemResolver{Guard: srv.guard},
		graph.HeuristicSpatialTemporalResolver{},
	)

	body := resolveSnapshotBody(targetUUID, sourceUUID, "/storage/media/a.mov", "clipA")
	body["timelines"].([]map[string]any)[0]["evidenceJson"] = map[string]any{
		"mediaFilePaths": []string{"/storage/media/a.mov"},
	}

	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"created":1`) {
		t.Fatalf("snapshot 1 = %d %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByUUID(ctx, targetUUID)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := database.Reader.ListResolveEdgesForTimeline(ctx, target.ID)
	if err != nil || len(edges) != 1 {
		t.Fatalf("edges after snapshot 1 = %+v (err=%v)", edges, err)
	}
	if edges[0].Resolver != "resolve_project_db" || edges[0].IsActive != 1 {
		t.Fatalf("edge after snapshot 1 = %+v, want resolver=resolve_project_db active=1", edges[0])
	}

	// Re-posting the identical snapshot must succeed and keep resolve_project_db ownership.
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unchanged":1`) {
		t.Fatalf("snapshot 2 = %d %s", rr.Code, rr.Body.String())
	}

	// Removing the membership while changing timeline evidenceJson to trigger forward
	// resolution must leave the inactivated resolve_project_db edge inactive.
	body["memberships"] = []map[string]any{}
	body["timelines"].([]map[string]any)[0]["evidenceJson"] = map[string]any{
		"mediaFilePaths": []string{"/storage/media/a.mov", "/storage/media/missing.mov"},
	}
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"removed":1`) {
		t.Fatalf("snapshot 3 = %d %s", rr.Code, rr.Body.String())
	}
	edges, err = database.Reader.ListResolveEdgesForTimeline(ctx, target.ID)
	if err != nil || len(edges) != 1 {
		t.Fatalf("edges after snapshot 3 = %+v (err=%v)", edges, err)
	}
	if edges[0].Resolver != "resolve_project_db" || edges[0].IsActive != 0 {
		t.Fatalf("edge after snapshot 3 = %+v, want resolver=resolve_project_db active=0", edges[0])
	}
}

func TestResolveSnapshotAdoptsExistingEvidenceReferenceEdge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, database, targetUUID, sourceUUID := resolveSnapshotServer(t)
	srv.engine = graph.NewEngine(database, nil,
		graph.NewProjectSidecarResolver(nil, srv.guard),
		graph.XMPOriginalDocumentIDResolver{},
		graph.FilenameStemResolver{Guard: srv.guard},
		graph.HeuristicSpatialTemporalResolver{},
	)

	// Snapshot 1 has no memberships, so evidence_reference creates the edge.
	body := resolveSnapshotBody(targetUUID, sourceUUID, "/storage/media/a.mov", "clipA")
	savedMemberships := body["memberships"]
	body["memberships"] = []map[string]any{}
	body["timelines"].([]map[string]any)[0]["evidenceJson"] = map[string]any{
		"mediaFilePaths": []string{"/storage/media/a.mov"},
	}
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK {
		t.Fatalf("snapshot 1 = %d %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByUUID(ctx, targetUUID)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := database.Reader.ListResolveEdgesForTimeline(ctx, target.ID)
	if err != nil || len(edges) != 1 || edges[0].Resolver != "evidence_reference" {
		t.Fatalf("edges after snapshot 1 = %+v (err=%v), want evidence_reference", edges, err)
	}

	// Snapshot 2 introduces the membership; reconcile must adopt it cleanly.
	body["memberships"] = savedMemberships
	if rr := postResolveSnapshot(t, srv, body); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"refreshed":1`) {
		t.Fatalf("snapshot 2 = %d %s", rr.Code, rr.Body.String())
	}
	edges, err = database.Reader.ListResolveEdgesForTimeline(ctx, target.ID)
	if err != nil || len(edges) != 1 || edges[0].Resolver != "resolve_project_db" || edges[0].IsActive != 1 {
		t.Fatalf("edges after snapshot 2 = %+v (err=%v), want active resolve_project_db", edges, err)
	}
}
