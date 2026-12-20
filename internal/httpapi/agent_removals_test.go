package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type removalsEnv struct {
	srv      *Server
	database *db.DB
	locID    int64
	pairSvc  *pairing.Service
	a, b, c  *pairing.Pairing // c is revoked
	keyA     string
	keyB     string
	n        int
}

func newRemovalsEnv(t *testing.T) *removalsEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, t.TempDir()+"/removals.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "virt", RootPath: "/virtual/removals", Tier: "TIER0_LOCAL_STAGING",
		})
		return err
	}))
	pairSvc := pairing.NewService(database, nil, nil, nil)
	srv := New(Deps{
		Config: &config.Config{},
		DB:     database,
		Guard: storage.NewGuard([]storage.Location{
			{ID: loc.ID, Name: "virt", RootPath: "/virtual/removals", Tier: "TIER0_LOCAL_STAGING", IsVirtual: true},
		}),
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",
		Pairing: pairSvc,
	})
	env := &removalsEnv{srv: srv, database: database, locID: loc.ID, pairSvc: pairSvc}
	mk := func(label string) (*pairing.Pairing, string) {
		p, k, err := pairSvc.CreatePairing(ctx, label, "test", 0, func(agentID, apiKey string) []byte { return []byte(agentID) })
		require.NoError(t, err)
		return p, k.Plaintext
	}
	env.a, env.keyA = mk("phone A")
	env.b, env.keyB = mk("workstation B")
	env.c, _ = mk("revoked C")
	_, err = pairSvc.RevokePairing(ctx, env.c.ID, "test")
	require.NoError(t, err)
	return env
}

// node inserts a live node held by device A (creator), B (alias) and the
// revoked C (alias). It returns the node and the uuids A and B know it by.
func (e *removalsEnv) node(t *testing.T) (sqlcgen.MediaNode, string, string) {
	t.Helper()
	ctx := context.Background()
	e.n++
	var node sqlcgen.MediaNode
	aliasB := fmt.Sprintf("00000000-0000-4000-8000-%012d", 9000+e.n)
	aliasC := fmt.Sprintf("00000000-0000-4000-8000-%012d", 9500+e.n)
	require.NoError(t, e.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          fmt.Sprintf("00000000-0000-4000-8000-%012d", 8000+e.n),
			StorageLocationID: e.locID,
			FilePath:          fmt.Sprintf("/virtual/removals/shot_%d.jpg", e.n),
			FileName:          fmt.Sprintf("shot_%d.jpg", e.n),
			FileExt:           "jpg",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: node.NodeUuid, AgentID: e.a.AgentID}); err != nil {
			return err
		}
		if err := q.InsertNodeUUIDAlias(ctx, sqlcgen.InsertNodeUUIDAliasParams{AliasUuid: aliasB, NodeUuid: node.NodeUuid, AgentID: e.b.AgentID}); err != nil {
			return err
		}
		return q.InsertNodeUUIDAlias(ctx, sqlcgen.InsertNodeUUIDAliasParams{AliasUuid: aliasC, NodeUuid: node.NodeUuid, AgentID: e.c.AgentID})
	}))
	return node, node.NodeUuid, aliasB
}

func (e *removalsEnv) trash(t *testing.T, id int64, body map[string]any) {
	t.Helper()
	rec := doAdmin(t, e.srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/trash", id), body)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
}

func (e *removalsEnv) rows(t *testing.T, nodeID int64) []sqlcgen.DeviceRemoval {
	t.Helper()
	rows, err := e.database.Reader.ListDeviceRemovalsForNode(context.Background(), nodeID)
	require.NoError(t, err)
	return rows
}

func (e *removalsEnv) list(t *testing.T, key, query string) AgentListRemovalsResult {
	t.Helper()
	rec := agentRequest(t, e.srv.Handler(), http.MethodGet, "/api/v1/agent/removals"+query, key, nil)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var res AgentListRemovalsResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	return res
}

func TestTrashRemoveFromDevices_QueuesCreatorAndAliasNotRevoked(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	node, creatorUUID, aliasUUID := e.node(t)

	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})

	rows := e.rows(t, node.ID)
	require.Len(t, rows, 2, "creator A and alias holder B; the revoked pairing C gets none")
	byAgent := map[string]sqlcgen.DeviceRemoval{}
	for _, r := range rows {
		byAgent[r.AgentID] = r
		assert.Equal(t, "pending", r.State)
		assert.False(t, r.ResolvedAt.Valid)
	}
	assert.Equal(t, creatorUUID, byAgent[e.a.AgentID].DeviceNodeUuid)
	assert.Equal(t, aliasUUID, byAgent[e.b.AgentID].DeviceNodeUuid)
	assert.NotContains(t, byAgent, e.c.AgentID)

	// Trashing again is idempotent and queues nothing new.
	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	assert.Len(t, e.rows(t, node.ID), 2)
}

func TestTrashRemoveFromDevices_FalseOrOmittedQueuesNothing(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	explicit, _, _ := e.node(t)
	omitted, _, _ := e.node(t)

	e.trash(t, explicit.ID, map[string]any{"keepExports": false, "removeFromDevices": false})
	e.trash(t, omitted.ID, map[string]any{"keepExports": false})

	assert.Empty(t, e.rows(t, explicit.ID))
	assert.Empty(t, e.rows(t, omitted.ID), "omitted follows trash.removeFromDevicesDefault, which is false")
}

func TestTrashRemoveFromDevices_OmittedFollowsSetting(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	e.srv.cfgProvider = staticConfigProvider{cfg: &config.Config{Trash: config.Trash{RemoveFromDevicesDefault: true}}}
	followed, _, _ := e.node(t)
	overridden, _, _ := e.node(t)

	e.trash(t, followed.ID, map[string]any{"keepExports": false})
	e.trash(t, overridden.ID, map[string]any{"keepExports": false, "removeFromDevices": false})

	assert.Len(t, e.rows(t, followed.ID), 2)
	assert.Empty(t, e.rows(t, overridden.ID), "an explicit false beats the default")
}

func TestTrashRemoveFromDevices_SkipsDeviceThatCausedTheTrash(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	ctx := context.Background()
	node, _, _ := e.node(t)

	// Device A's own event trashed the node (the drainer records that right
	// after TrashAssetTx); only the other holder is asked to remove its copy.
	require.NoError(t, e.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := pipeline.TrashAssetTx(ctx, q, e.srv.guard, slog.New(slog.DiscardHandler), node.ID, false); err != nil {
			return err
		}
		if err := q.SetNodeTrashedByAgent(ctx, sqlcgen.SetNodeTrashedByAgentParams{
			NodeID: node.ID, TrashedByAgentID: sql.NullString{String: e.a.AgentID, Valid: true},
		}); err != nil {
			return err
		}
		return pipeline.QueueDeviceRemovalsTx(ctx, q, []int64{node.ID})
	}))

	rows := e.rows(t, node.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, e.b.AgentID, rows[0].AgentID)
}

func TestAgentRemovals_ListAndAckAreScopedToCaller(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	node, creatorUUID, aliasUUID := e.node(t)
	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})

	aList := e.list(t, e.keyA, "")
	require.Len(t, aList.Items, 1)
	assert.Equal(t, creatorUUID, aList.Items[0].NodeUUID)
	assert.Equal(t, node.FileName, aList.Items[0].FileName)
	assert.NotZero(t, aList.Items[0].TrashedAt)
	assert.Equal(t, "", aList.NextCursor)
	bList := e.list(t, e.keyB, "")
	require.Len(t, bList.Items, 1)
	assert.Equal(t, aliasUUID, bList.Items[0].NodeUUID)

	// B tries to acknowledge A's removal and its own, plus an unknown id.
	rec := agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyB, map[string]any{
		"results": []map[string]any{
			{"id": aList.Items[0].ID, "result": "removed"},
			{"id": bList.Items[0].ID, "result": "declined"},
			{"id": 99999, "result": "removed"},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	var ack AgentAckRemovalsResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ack))
	assert.Equal(t, int64(1), ack.Recorded)
	assert.ElementsMatch(t, []int64{aList.Items[0].ID, 99999}, ack.Ignored)

	// A's row is untouched; B's is declined and gone from B's list.
	assert.Len(t, e.list(t, e.keyA, "").Items, 1)
	assert.Empty(t, e.list(t, e.keyB, "").Items)

	// A acknowledges its own: removed, with resolved_at stamped.
	rec = agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyA, map[string]any{
		"results": []map[string]any{{"id": aList.Items[0].ID, "result": "removed"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	states := map[string]string{}
	for _, r := range e.rows(t, node.ID) {
		states[r.AgentID] = r.State
		assert.True(t, r.ResolvedAt.Valid)
	}
	assert.Equal(t, "removed", states[e.a.AgentID])
	assert.Equal(t, "declined", states[e.b.AgentID])

	// A second ack of an already-resolved row is ignored, not re-recorded.
	rec = agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyA, map[string]any{
		"results": []map[string]any{{"id": aList.Items[0].ID, "result": "declined"}},
	})
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ack))
	assert.Equal(t, int64(0), ack.Recorded)
	assert.Equal(t, []int64{aList.Items[0].ID}, ack.Ignored)
	assert.Equal(t, "removed", e.rows(t, node.ID)[0].State)
}

func TestAgentRemovals_AckRejectsUnknownResultAndAuth(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	rec := agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyA, map[string]any{
		"results": []map[string]any{{"id": 1, "result": "cancelled"}},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	for _, path := range []string{"/api/v1/agent/removals"} {
		rec := agentRequest(t, e.srv.Handler(), http.MethodGet, path, "", nil)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}
	rec = agentRequest(t, e.srv.Handler(), http.MethodGet, "/api/v1/agent/removals?limit=0", e.keyA, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAgentRemovals_Pagination(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	for range 3 {
		node, _, _ := e.node(t)
		e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	}
	first := e.list(t, e.keyA, "?limit=2")
	require.Len(t, first.Items, 2)
	require.NotEmpty(t, first.NextCursor)
	second := e.list(t, e.keyA, "?limit=2&cursor="+first.NextCursor)
	require.Len(t, second.Items, 1)
	assert.Equal(t, "", second.NextCursor)
	assert.NotEqual(t, first.Items[1].ID, second.Items[0].ID)
}

func TestRestoreCancelsPendingRemovals(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	node, _, _ := e.node(t)
	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	require.Len(t, e.list(t, e.keyA, "").Items, 1)

	// B already removed its copy before the restore: that stays "removed".
	bList := e.list(t, e.keyB, "")
	rec := agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyB, map[string]any{
		"results": []map[string]any{{"id": bList.Items[0].ID, "result": "removed"}},
	})
	require.Equal(t, http.StatusOK, rec.Code)

	rec = doAdmin(t, e.srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	assert.Empty(t, e.list(t, e.keyA, "").Items, "a restore withdraws the pending removal")
	states := map[string]string{}
	for _, r := range e.rows(t, node.ID) {
		states[r.AgentID] = r.State
	}
	assert.Equal(t, "cancelled", states[e.a.AgentID])
	assert.Equal(t, "removed", states[e.b.AgentID])

	// A trash after the restore queues a fresh removal for A.
	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	assert.Len(t, e.list(t, e.keyA, "").Items, 1)
}

func TestAgentHandshake_ReportsPendingRemovalsCount(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	handshake := func(p *pairing.Pairing, key string) int64 {
		rec := agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/handshake", key, map[string]any{"agentId": p.AgentID})
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var hs struct {
			PendingRemovalsCount int64 `json:"pendingRemovalsCount"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hs))
		return hs.PendingRemovalsCount
	}
	assert.Equal(t, int64(0), handshake(e.a, e.keyA))

	node, _, _ := e.node(t)
	e.trash(t, node.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	other, _, _ := e.node(t)
	e.trash(t, other.ID, map[string]any{"keepExports": false, "removeFromDevices": true})

	assert.Equal(t, int64(2), handshake(e.a, e.keyA))
	assert.Equal(t, int64(2), handshake(e.b, e.keyB))

	list := e.list(t, e.keyA, "")
	agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/removals/ack", e.keyA, map[string]any{
		"results": []map[string]any{{"id": list.Items[0].ID, "result": "not_found"}},
	})
	assert.Equal(t, int64(1), handshake(e.a, e.keyA))
	assert.Equal(t, int64(2), handshake(e.b, e.keyB))
}

func TestRestoreCancelsPendingRemovalsOfCascadedExport(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	ctx := context.Background()
	master, _, _ := e.node(t)
	exp, _, _ := e.node(t)
	_, err := e.database.ExecInTx(ctx, "UPDATE media_nodes SET file_path = '' WHERE id = ?", exp.ID)
	require.NoError(t, err)
	require.NoError(t, e.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		// The virtual test location has no bytes to move, and the cascade
		// skips virtual exports; a path-less export is logically trashed.
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: exp.ID, RelationshipType: "FINAL_EXPORT",
			Confidence: 0.95, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	e.trash(t, master.ID, map[string]any{"keepExports": false, "removeFromDevices": true})
	require.NotEmpty(t, e.rows(t, exp.ID), "the cascaded export queues removals too")

	rec := doAdmin(t, e.srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", master.ID), nil)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	got, err := e.database.Reader.GetMediaNodeByID(ctx, exp.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", got.LifecycleState)
	for _, r := range e.rows(t, exp.ID) {
		assert.NotEqual(t, "pending", r.State, "agent %s", r.AgentID)
	}
	assert.Empty(t, e.list(t, e.keyA, "").Items)
}
