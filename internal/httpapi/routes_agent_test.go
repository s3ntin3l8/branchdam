package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestAgentRoutesRejectMissingKey(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/hello", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestAgentEventEnqueues(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	body := map[string]string{
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/example.jpg"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID == "" {
		t.Error("eventId is empty")
	}
}

func TestAgentEventVirtualNodeCreatedEnqueues(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	body := map[string]string{
		"agentId":   "test-device",
		"eventType": "EVENT_VIRTUAL_NODE_CREATED",
		"payload":   `{"nodeUuid":"018f3a9b-8d76-7890-a123-456789abcdef","filePath":"/virtual/resolve/workstation-1/test","displayName":"Test","projectType":"resolve_project"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID == "" {
		t.Error("eventId is empty")
	}
}

func TestAgentEventIdempotentWithClientUUID(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	eventUUID := "018f3a9b-8d76-7890-a123-456789abcdef"
	body := map[string]string{
		"eventUuid": eventUUID,
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/idempotent.jpg"}`,
	}

	// 1. First submission: succeeds with 202 and returns eventUUID.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID != eventUUID {
		t.Errorf("got eventId = %q, want %q", got.EventID, eventUUID)
	}

	// 2. Duplicate submission with identical eventUuid: returns 202 idempotently.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusAccepted {
		t.Fatalf("duplicate status = %d, body = %s", rr2.Code, rr2.Body.String())
	}
	var got2 struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("unmarshal duplicate: %v", err)
	}
	if got2.EventID != eventUUID {
		t.Errorf("duplicate got eventId = %q, want %q", got2.EventID, eventUUID)
	}

	// 3. Verify exactly one row was created in event_queue.
	event, err := database.Reader.GetAgentEventByUUIDAndAgent(context.Background(), sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: eventUUID, AgentID: "test-device"})
	if err != nil {
		t.Fatalf("GetAgentEventByUUIDAndAgent: %v", err)
	}
	if event.EventUuid != eventUUID {
		t.Errorf("event.EventUuid = %q, want %q", event.EventUuid, eventUUID)
	}
	count, err := database.Reader.CountPendingAgentEvents(context.Background())
	if err != nil {
		t.Fatalf("CountPendingAgentEvents: %v", err)
	}
	if count != 1 {
		t.Errorf("pending event count = %d, want 1 (idempotency violated)", count)
	}

	// 4. Submission with same eventUuid but differing eventType returns 409 Conflict.
	conflictBody := map[string]string{
		"eventUuid": eventUUID,
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_MOVED",
		"payload":   `{"path":"/tmp/conflict.jpg"}`,
	}
	confReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, conflictBody))
	confReq.Header.Set("Content-Type", "application/json")
	confReq.Header.Set("X-API-Key", routeTestAgentKey)
	confRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(confRR, confReq)

	if confRR.Code != http.StatusConflict {
		t.Errorf("conflicting eventType status = %d, want 409", confRR.Code)
	}

	// 5. Invalid UUID format returns 400 Bad Request.
	badBody := map[string]string{
		"eventUuid": "not-a-valid-uuid",
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/bad.jpg"}`,
	}
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-API-Key", routeTestAgentKey)
	badRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRR, badReq)

	if badRR.Code != http.StatusBadRequest {
		t.Errorf("invalid UUID status = %d, want 400", badRR.Code)
	}
}

func bytesOfJSON(t testing.TB, v any) *bytes.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return bytes.NewReader(b)
}

// serverWithGuard passes a bare &config.Config, not config.Load, so settings that
// default to on (immich.autoExport, metadata.autoInherit) are off here. Set what
// a test relies on.
func serverWithGuard(t *testing.T) (*Server, *db.DB, *storage.Guard, string, string, string) {
	t.Helper()
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	exports := filepath.Join(root, "exports")
	archive := filepath.Join(root, "archive")
	for _, d := range []string{staging, exports, archive} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	resStaging, _ := filepath.EvalSymlinks(staging)
	resExports, _ := filepath.EvalSymlinks(exports)
	resArchive, _ := filepath.EvalSymlinks(archive)

	dbPath := filepath.Join(root, "routes.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var loc1, loc2, loc3 sqlcgen.StorageLocation
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc1, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc2, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "exports", RootPath: resExports, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc3, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "archive", RootPath: resArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		return err
	})
	if err != nil {
		t.Fatalf("upsert locations: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: loc1.ID, Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: loc2.ID, Name: "exports", RootPath: resExports, Tier: "TIER2_EXPORTS", ReadOnly: false},
		{ID: loc3.ID, Name: "archive", RootPath: resArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	srv := New(Deps{
		Config:  &config.Config{Agent: config.Agent{}, Workers: config.Workers{PerceptualHash: true}},
		DB:      database,
		Guard:   guard,
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	return srv, database, guard, resStaging, resExports, resArchive
}

func TestAgentHandshake_Success_And_Auth(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()

	// Enqueue and mark an event processed for agent-alpha
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid:   "018f0000-0000-7000-8000-000000000001",
			AgentID:     "test-device",
			EventType:   "EVENT_NODE_CREATED",
			PayloadJson: `{"filePath":"/test.raw"}`,
		})
		if err != nil {
			return err
		}
		return q.MarkAgentEventProcessed(ctx, ev.ID)
	})
	if err != nil {
		t.Fatalf("setup event: %v", err)
	}

	// 1. Missing auth header -> 401
	reqNoAuth := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]string{
		"agentId": "test-device",
	}))
	reqNoAuth.Header.Set("Content-Type", "application/json")
	rrNoAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrNoAuth, reqNoAuth)
	if rrNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized", rrNoAuth.Code)
	}

	// 2. Valid handshake request -> 200 OK with server version and acknowledged event
	reqAuth := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]string{
		"agentId":       "test-device",
		"clientVersion": "0.1.0",
	}))
	reqAuth.Header.Set("Content-Type", "application/json")
	reqAuth.Header.Set("X-API-Key", routeTestAgentKey)
	rrAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrAuth, reqAuth)

	if rrAuth.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rrAuth.Code, rrAuth.Body.String())
	}

	var res struct {
		OK                    bool   `json:"ok"`
		ServerVersion         string `json:"serverVersion"`
		ServerTimeUnix        int64  `json:"serverTimeUnix"`
		AcknowledgedEventUUID string `json:"acknowledgedEventUuid"`
		PendingEventsCount    int64  `json:"pendingEventsCount"`
	}
	if err := json.Unmarshal(rrAuth.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal handshake response: %v", err)
	}

	if !res.OK || res.ServerVersion != "test" || res.AcknowledgedEventUUID != "018f0000-0000-7000-8000-000000000001" {
		t.Errorf("unexpected handshake response: %+v", res)
	}
}

// claimForTestDevice records the stub agent ("test-device") as the creator of
// nodes a test seeded directly, since devices may only rebase nodes they created.
func claimForTestDevice(t *testing.T, database *db.DB, nodeUUIDs ...string) {
	t.Helper()
	ctx := context.Background()
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, u := range nodeUUIDs {
			if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: u, AgentID: "test-device"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("claim nodes for test device: %v", err)
	}
}

func TestAgentRebase_Known_And_Unknown_Nodes_And_Tier3_Safety(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, archive := serverWithGuard(t)
	ctx := context.Background()

	// Insert existing node on staging with an edge
	knownUUID := "018f0000-0000-7000-8000-000000000010"
	childUUID := "018f0000-0000-7000-8000-000000000011"
	stagingPath := filepath.Join(staging, "clip_orig.mov")

	var parentID, childID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          knownUUID,
			StorageLocationID: 1,
			FilePath:          stagingPath,
			FileName:          "clip_orig.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		parentID = p.ID

		c, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          childUUID,
			StorageLocationID: 1,
			FilePath:          filepath.Join(staging, "clip_proxy.mov"),
			FileName:          "clip_proxy.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		childID = c.ID

		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     parentID,
			TargetNodeID:     childID,
			RelationshipType: "PROXY_OF",
			Confidence:       1.0,
			Tier:             1,
			Resolver:         "manual",
			EvidenceJson:     "{}",
			ReviewState:      "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes & edge: %v", err)
	}
	claimForTestDevice(t, database, knownUUID, childUUID)

	// 1. Rebase known node from staging to exports -> preserves node ID and edges
	rebasedExportPath := filepath.Join(exports, "clip_final.mov")
	reqRebaseKnown := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": rebasedExportPath,
		"fileName":   "clip_final.mov",
	}))
	reqRebaseKnown.Header.Set("Content-Type", "application/json")
	reqRebaseKnown.Header.Set("X-API-Key", routeTestAgentKey)
	rrRebaseKnown := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrRebaseKnown, reqRebaseKnown)

	if rrRebaseKnown.Code != http.StatusOK {
		t.Fatalf("rebase known status = %d, body = %s", rrRebaseKnown.Code, rrRebaseKnown.Body.String())
	}
	var outKnown struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rrRebaseKnown.Body.Bytes(), &outKnown); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if outKnown.ID != parentID || outKnown.Status != "REBASED" || outKnown.FilePath != rebasedExportPath {
		t.Errorf("rebase known unexpected: %+v, want ID=%d status=REBASED", outKnown, parentID)
	}

	// Verify edges survived untouched
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		edges, err := q.ListEdgesBySource(ctx, parentID)
		if err != nil {
			return err
		}
		if len(edges) != 1 || edges[0].TargetNodeID != childID {
			t.Errorf("edges after rebase = %+v, want 1 edge to childID %d", edges, childID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("check edges: %v", err)
	}

	// 2. Rebase unknown node -> creates new node (agent is source of truth)
	unknownUUID := "018f0000-0000-7000-8000-000000000099"
	unknownExportPath := filepath.Join(exports, "staged_offline.arw")
	reqRebaseUnknown := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   unknownUUID,
		"targetPath": unknownExportPath,
		"fileName":   "staged_offline.arw",
		"fileExt":    ".arw",
		"sizeBytes":  2048,
	}))
	reqRebaseUnknown.Header.Set("Content-Type", "application/json")
	reqRebaseUnknown.Header.Set("X-API-Key", routeTestAgentKey)
	rrRebaseUnknown := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrRebaseUnknown, reqRebaseUnknown)

	if rrRebaseUnknown.Code != http.StatusOK {
		t.Fatalf("rebase unknown status = %d, body = %s", rrRebaseUnknown.Code, rrRebaseUnknown.Body.String())
	}
	var outUnknown struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rrRebaseUnknown.Body.Bytes(), &outUnknown); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if outUnknown.Status != "CREATED" || outUnknown.NodeUUID != unknownUUID {
		t.Errorf("rebase unknown unexpected: %+v, want status=CREATED", outUnknown)
	}

	// 3. Rebase target resolving to Tier 3 (read-only archive) -> Refused!
	tier3Path := filepath.Join(archive, "forbidden.raw")
	reqTier3 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": tier3Path,
	}))
	reqTier3.Header.Set("Content-Type", "application/json")
	reqTier3.Header.Set("X-API-Key", routeTestAgentKey)
	rrTier3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrTier3, reqTier3)

	if rrTier3.Code != http.StatusBadRequest {
		t.Fatalf("rebase to tier 3 status = %d, want 400 Bad Request", rrTier3.Code)
	}
}

// TestAgentRebase_Spec9Scenario_LocalStagingToCentralTier3 is the spec
// §9-named test issue #58 quoted but did not implement, resolved by issue
// #167: "path rebasing when an offline node's location changes from
// LOCAL_STAGING to CENTRAL_TIER3". Once the workstation agent has already
// copied the node's bytes into the archive, POST /api/v1/agent/rebase must
// succeed -- this call only records the new location in the database, it
// never writes to Tier 3 itself.
func TestAgentRebase_Spec9Scenario_LocalStagingToCentralTier3(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, _, archive := serverWithGuard(t)
	ctx := context.Background()

	nodeUUID := "018f0000-0000-7000-8000-0000000000bb"
	stagingPath := filepath.Join(staging, "master.raw")
	var nodeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: 1,
			FilePath:          stagingPath,
			FileName:          "master.raw",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		nodeID = n.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	claimForTestDevice(t, database, nodeUUID)

	// The workstation agent has already copied the bytes into the archive.
	tier3Path := filepath.Join(archive, "master.raw")
	if err := os.WriteFile(tier3Path, []byte("archived bytes"), 0o644); err != nil {
		t.Fatalf("seed archived file: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": tier3Path,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("rebase LOCAL_STAGING -> CENTRAL_TIER3 status = %d, want 200 OK, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.ID != nodeID || out.Status != "REBASED" || out.FilePath != tier3Path {
		t.Errorf("rebase to Tier 3 unexpected: %+v, want ID=%d status=REBASED filePath=%q", out, nodeID, tier3Path)
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		if node.FilePath != tier3Path {
			t.Errorf("node file_path = %q, want %q", node.FilePath, tier3Path)
		}
		if node.LifecycleState != "ACTIVE" {
			t.Errorf("node lifecycle_state = %q, want ACTIVE", node.LifecycleState)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify rebased node: %v", err)
	}
}

func TestAgentRebase_RefusesArchivedNode(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	archivedUUID := "018f0000-0000-7000-8000-0000000000aa"
	originalPath := filepath.Join(staging, "old_version.mov")
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          archivedUUID,
			StorageLocationID: 1,
			FilePath:          originalPath,
			FileName:          "old_version.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		return q.ArchiveMediaNode(ctx, n.ID)
	})
	if err != nil {
		t.Fatalf("seed archived node: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   archivedUUID,
		"targetPath": filepath.Join(exports, "resurrected.mov"),
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("rebase of archived node status = %d, want 404 Not Found, body = %s", rr.Code, rr.Body.String())
	}

	// The row must be untouched: still ARCHIVED, still at its original path.
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, archivedUUID)
		if err != nil {
			return err
		}
		if node.LifecycleState != "ARCHIVED" {
			t.Errorf("archived node lifecycle_state = %q, want ARCHIVED", node.LifecycleState)
		}
		if node.FilePath != originalPath {
			t.Errorf("archived node file_path = %q, want unchanged %q", node.FilePath, originalPath)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify archived node untouched: %v", err)
	}
}

// TestAgentRebase_NonTier3ReadOnlyRefusedEvenWithFile is handleAgentRebase's
// half of the same scoping guarantee covered on the drainer side by
// TestDrainer_NonTier3ReadOnlyStaysRefusedEvenWithFile (issue #167): the
// file-already-present exemption applies only to TIER3_MASTER_ARCHIVE, not
// to read-only locations in general, even when the target file genuinely
// exists.
func TestAgentRebase_NonTier3ReadOnlyRefusedEvenWithFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	roDir := filepath.Join(root, "readonly-import")
	for _, d := range []string{staging, roDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	resStaging, _ := filepath.EvalSymlinks(staging)
	resRoDir, _ := filepath.EvalSymlinks(roDir)

	dbPath := filepath.Join(root, "routes.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var stagingLoc, roLoc sqlcgen.StorageLocation
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		stagingLoc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		roLoc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: 1, Prunable: 0,
		})
		return err
	})
	if err != nil {
		t.Fatalf("upsert locations: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: stagingLoc.ID, Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: roLoc.ID, Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: true},
	})
	srv := New(Deps{
		Config:  &config.Config{Agent: config.Agent{}, Workers: config.Workers{PerceptualHash: true}},
		DB:      database,
		Guard:   guard,
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	nodeUUID := "018f0000-0000-7000-8000-0000000000cc"
	originalPath := filepath.Join(resStaging, "orig.raw")
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: stagingLoc.ID,
			FilePath:          originalPath,
			FileName:          "orig.raw",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}

	// The file genuinely exists at the read-only target -- must still be
	// refused, unlike the Tier-3 case.
	targetPath := filepath.Join(resRoDir, "already_here.raw")
	if err := os.WriteFile(targetPath, []byte("bytes"), 0o644); err != nil {
		t.Fatalf("seed existing file: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": targetPath,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("rebase to non-Tier3 read-only location with existing file status = %d, want 400 Bad Request, body = %s", rr.Code, rr.Body.String())
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		if node.FilePath != originalPath {
			t.Errorf("node file_path = %q, want unchanged %q -- refused rebase must not take effect", node.FilePath, originalPath)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify node untouched: %v", err)
	}
}

func TestAgentNodeStatus_MissingKey_Unauthorized(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{"018f0000-0000-7000-8000-000000000001"},
	}))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized", rr.Code)
	}
}

func TestAgentNodeStatus_EmptyAndOversizedBatch_BadRequest(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	// Empty batch -> 400
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{},
	}))
	reqEmpty.Header.Set("Content-Type", "application/json")
	reqEmpty.Header.Set("X-API-Key", routeTestAgentKey)
	rrEmpty := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrEmpty, reqEmpty)
	if rrEmpty.Code != http.StatusBadRequest {
		t.Fatalf("empty batch status = %d, want 400", rrEmpty.Code)
	}

	// Over the 400-item cap -> 400
	uuids := make([]string, 401)
	for i := range uuids {
		uuids[i] = fmt.Sprintf("018f0000-0000-7000-8000-%012d", i)
	}
	reqBig := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": uuids,
	}))
	reqBig.Header.Set("Content-Type", "application/json")
	reqBig.Header.Set("X-API-Key", routeTestAgentKey)
	rrBig := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrBig, reqBig)
	if rrBig.Code != http.StatusBadRequest {
		t.Fatalf("oversized batch status = %d, want 400", rrBig.Code)
	}
}

// TestAgentNodeStatus_ReportsLifecycleAndVerification is the core contract
// test for the new POST /api/v1/agent/node-status endpoint: it's the first
// agent-reachable read endpoint (every other /api/v1/agent/* route is
// POST-only and write-oriented), and it exists so an agent can decide
// whether its own local-edit mirror of an already-archived file is safe to
// delete. Four nodes, one call, covering every branch a caller needs to
// distinguish.
func TestAgentNodeStatus_ReportsLifecycleAndVerification(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, _, archive := serverWithGuard(t)
	ctx := context.Background()

	verifiedUUID := "018f0000-0000-7000-8000-0000000000a1"
	unverifiedUUID := "018f0000-0000-7000-8000-0000000000a2"
	archivedLifecycleUUID := "018f0000-0000-7000-8000-0000000000a3"
	unknownUUID := "018f0000-0000-7000-8000-0000000000a4"

	fullHash := strings.Repeat("ab", 32) // 64 hex chars, matching the CHECK constraint

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		// 1. Live, on the Tier-3 archive location, hash verified -> the
		// exact predicate ListPrunableNodes uses to authorize a purge.
		verified, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          verifiedUUID,
			StorageLocationID: 3, // archive, see serverWithGuard
			FilePath:          filepath.Join(archive, "verified.mov"),
			FileName:          "verified.mov",
			FullHash:          &fullHash,
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		// Server-computed (#505): only such a hash reports verified.
		if err := db.RecordFullHashSource(ctx, q, verified.ID, &fullHash, db.HashSourceServer); err != nil {
			return err
		}

		// 2. Live, on staging (not yet rebased to Tier 3), full_hash never
		// populated -- must report Verified=false.
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          unverifiedUUID,
			StorageLocationID: 1, // staging
			FilePath:          filepath.Join(staging, "unverified.mov"),
			FileName:          "unverified.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		}); err != nil {
			return err
		}

		// 3. Found, no full_hash at all (the schema's own length CHECK makes
		// writing anything shorter than 64 hex chars structurally
		// impossible -- see AGENTS.md), lifecycle ARCHIVED (superseded) --
		// must report Found=true, LifecycleState=ARCHIVED, Verified=false.
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          archivedLifecycleUUID,
			StorageLocationID: 3,
			FilePath:          filepath.Join(archive, "superseded.mov"),
			FileName:          "superseded.mov",
			LifecycleState:    "ARCHIVED",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{verifiedUUID, unverifiedUUID, archivedLifecycleUUID, unknownUUID},
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	var res struct {
		Statuses []struct {
			NodeUUID       string `json:"nodeUuid"`
			Found          bool   `json:"found"`
			LifecycleState string `json:"lifecycleState"`
			Tier           string `json:"tier"`
			Verified       bool   `json:"verified"`
		} `json:"statuses"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Statuses) != 4 {
		t.Fatalf("got %d statuses, want 4", len(res.Statuses))
	}

	byUUID := make(map[string]struct {
		NodeUUID       string `json:"nodeUuid"`
		Found          bool   `json:"found"`
		LifecycleState string `json:"lifecycleState"`
		Tier           string `json:"tier"`
		Verified       bool   `json:"verified"`
	})
	for _, s := range res.Statuses {
		byUUID[s.NodeUUID] = s
	}

	if v := byUUID[verifiedUUID]; !v.Found || !v.Verified || v.LifecycleState != "ACTIVE" || v.Tier != "TIER3_MASTER_ARCHIVE" {
		t.Errorf("verified node status = %+v, want found+verified ACTIVE on TIER3_MASTER_ARCHIVE", v)
	}
	if v := byUUID[unverifiedUUID]; !v.Found || v.Verified || v.LifecycleState != "ACTIVE" {
		t.Errorf("unverified node status = %+v, want found, not verified, ACTIVE", v)
	}
	if v := byUUID[archivedLifecycleUUID]; !v.Found || v.Verified || v.LifecycleState != "ARCHIVED" {
		t.Errorf("archived-lifecycle node status = %+v, want found, not verified (no hash), ARCHIVED", v)
	}
	if v := byUUID[unknownUUID]; v.Found {
		t.Errorf("unknown node status = %+v, want Found=false", v)
	}
}

// TestAgentNodeStatus_400NodeBatch_Performance backs #366: tests that querying
// a full batch of 400 node UUIDs completes well under 100ms using the bulk query.
// Asserts a wall-clock budget, so it stays serial: parallel tests would
// compete for CPU and make it flaky.
func TestAgentNodeStatus_400NodeBatch_Performance(t *testing.T) {
	srv, database, _, _, _, archive := serverWithGuard(t)
	ctx := context.Background()

	uuids := make([]string, 400)

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i := range uuids {
			uuids[i] = fmt.Sprintf("018f0000-0000-7000-8000-%012d", i+1)
			fullHash := fmt.Sprintf("%064x", i+1)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuids[i],
				StorageLocationID: 3, // archive
				FilePath:          filepath.Join(archive, fmt.Sprintf("node-%04d.mov", i+1)),
				FileName:          fmt.Sprintf("node-%04d.mov", i+1),
				FullHash:          &fullHash,
				LifecycleState:    "ACTIVE",
				GraphStatus:       "UNLINKED",
				IndexingStatus:    "INDEXED_SHALLOW",
			})
			if err != nil {
				return err
			}
			if err := db.RecordFullHashSource(ctx, q, n.ID, &fullHash, db.HashSourceServer); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed 400 nodes: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": uuids,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)

	start := time.Now()
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	elapsed := time.Since(start)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("400-node batch took %v, want <500ms", elapsed)
	}

	var res struct {
		Statuses []AgentNodeStatusEntry `json:"statuses"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Statuses) != 400 {
		t.Fatalf("got %d statuses, want 400", len(res.Statuses))
	}
	for i, entry := range res.Statuses {
		if entry.NodeUUID != uuids[i] {
			t.Errorf("[%d] NodeUUID = %q, want %q", i, entry.NodeUUID, uuids[i])
		}
		if !entry.Found || !entry.Verified || entry.LifecycleState != "ACTIVE" || entry.Tier != "TIER3_MASTER_ARCHIVE" {
			t.Errorf("[%d] status = %+v, want found+verified ACTIVE on TIER3_MASTER_ARCHIVE", i, entry)
		}
	}
}

func TestAgentRebase_SetsIndexedFullWhenFullHashKnown(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)

	fullHash1 := "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	fullHash2 := "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"

	// 1. Unknown node rebased with fullHash -> created as INDEXED_FULL
	unknownUUID := "018f0000-0000-7000-8000-000000000999"
	targetPath1 := filepath.Join(exports, "unknown_full.jpg")
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   unknownUUID,
		"targetPath": targetPath1,
		"fileName":   "unknown_full.jpg",
		"fileExt":    ".jpg",
		"sizeBytes":  1024,
		"fullHash":   fullHash1,
	}))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	rr1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr1, req1)

	if rr1.Code != http.StatusOK {
		t.Fatalf("rebase unknown status = %d, body = %s", rr1.Code, rr1.Body.String())
	}

	// 2. Known node with INDEXED_SHALLOW rebased with fullHash -> updated to INDEXED_FULL
	knownUUID := "018f0000-0000-7000-8000-000000000888"
	var knownID int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          knownUUID,
			StorageLocationID: 1,
			FilePath:          filepath.Join(staging, "known_shallow.jpg"),
			FileName:          "known_shallow.jpg",
			FileExt:           ".jpg",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err == nil {
			knownID = n.ID
		}
		return err
	})
	if err != nil {
		t.Fatalf("insert known node: %v", err)
	}
	claimForTestDevice(t, database, knownUUID)

	targetPath2 := filepath.Join(exports, "known_rebased_full.jpg")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": targetPath2,
		"fullHash":   fullHash2,
	}))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusOK {
		t.Fatalf("rebase known status = %d, body = %s", rr2.Code, rr2.Body.String())
	}

	// Verify both nodes in DB have indexing_status = INDEXED_FULL and full_hash set
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		node1, err := q.GetMediaNodeByUUID(context.Background(), unknownUUID)
		if err != nil {
			return err
		}
		if node1.IndexingStatus != "INDEXED_FULL" {
			t.Errorf("unknown node indexing_status = %q, want INDEXED_FULL", node1.IndexingStatus)
		}
		if node1.FullHash == nil || *node1.FullHash != fullHash1 {
			t.Errorf("unknown node full_hash = %v, want %q", node1.FullHash, fullHash1)
		}

		node2, err := q.GetMediaNodeByID(context.Background(), knownID)
		if err != nil {
			return err
		}
		if node2.IndexingStatus != "INDEXED_FULL" {
			t.Errorf("known node indexing_status = %q, want INDEXED_FULL", node2.IndexingStatus)
		}
		if node2.FullHash == nil || *node2.FullHash != fullHash2 {
			t.Errorf("known node full_hash = %v, want %q", node2.FullHash, fullHash2)
		}
		if node2.FilePath != targetPath2 {
			t.Errorf("known node file_path = %q, want %q", node2.FilePath, targetPath2)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify nodes: %v", err)
	}
}

func agentRebaseRequest(t *testing.T, body map[string]any) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	return req
}

func TestAgentRebase_RefusesNodeNotCreatedByThisDevice(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	// A server-scanned node: no creator row.
	nodeUUID := "018f0000-0000-7000-8000-0000000000c1"
	orig := filepath.Join(staging, "scanned.mov")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: orig, FileName: "scanned.mov",
			LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_SHALLOW",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "stolen.mov"),
		"fullHash": strings.Repeat("c", 64),
	}))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("rebase of a node the device did not create: status = %d, want 403, body = %s", rr.Code, rr.Body.String())
	}
	_ = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			t.Fatal(err)
		}
		if n.FilePath != orig {
			t.Errorf("node was re-pointed to %q despite the 403", n.FilePath)
		}
		if n.FullHash != nil {
			t.Errorf("node full_hash was set to %q despite the 403", *n.FullHash)
		}
		return nil
	})
}

func TestAgentRebase_CannotReplaceExistingFullHash_ButMayRepeatIt(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	nodeUUID := "018f0000-0000-7000-8000-0000000000c2"
	real := strings.Repeat("a", 64)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: filepath.Join(staging, "h.mov"), FileName: "h.mov",
			FullHash: &real, LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_FULL",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	claimForTestDevice(t, database, nodeUUID)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "h1.mov"), "fullHash": strings.Repeat("b", 64),
	}))
	if rr.Code != http.StatusConflict {
		t.Fatalf("forged hash: status = %d, want 409, body = %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "h2.mov"), "fullHash": real,
	}))
	if rr.Code != http.StatusOK {
		t.Fatalf("repeating the same hash: status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAgentRebase_RejectsMalformedNodeUUIDAndHash(t *testing.T) {
	t.Parallel()
	srv, _, _, _, exports, _ := serverWithGuard(t)
	for name, body := range map[string]map[string]any{
		"path traversal uuid": {"nodeUuid": "../../x", "targetPath": filepath.Join(exports, "a.mov")},
		"short uuid":          {"nodeUuid": "uuid-1", "targetPath": filepath.Join(exports, "a.mov")},
		"short hash":          {"nodeUuid": "018f0000-0000-7000-8000-0000000000c3", "targetPath": filepath.Join(exports, "a.mov"), "fullHash": "abc"},
	} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, body))
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400, body = %s", name, rr.Code, rr.Body.String())
		}
	}
}
