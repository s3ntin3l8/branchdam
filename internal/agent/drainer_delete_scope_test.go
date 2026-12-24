package agent_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// createDeviceNode has agentID create a node through the real drainer and
// returns its uuid.
func createDeviceNode(t *testing.T, env *testEnv, drainer *agent.Drainer, agentID, name string) string {
	t.Helper()
	nodeUUID := uuid.New().String()
	path := filepath.Join(env.staging, name)
	require.NoError(t, os.WriteFile(path, []byte(name), 0o644))
	enqueueEventAs(t, env.db, agentID, agent.EventNodeCreated, agent.NodeCreatedPayload{NodeUUID: nodeUUID, FilePath: path})
	stats, err := drainer.DrainAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	return nodeUUID
}

func auditEvents(t *testing.T, database *db.DB, event string) []audit.Entry {
	t.Helper()
	entries, _, err := audit.NewService(database, nil).ListActivity(context.Background(), audit.Filter{}, 50, 0)
	require.NoError(t, err)
	var out []audit.Entry
	for _, e := range entries {
		if e.Event == event {
			out = append(out, e)
		}
	}
	return out
}

func trashedBy(t *testing.T, database *db.DB, nodeID int64) sql.NullString {
	t.Helper()
	row, err := database.Reader.GetNodeTrashTime(context.Background(), nodeID)
	require.NoError(t, err)
	return row.TrashedByAgentID
}

func requireAppliedAudit(t *testing.T, database *db.DB, agentID string, nodeID int64) {
	t.Helper()
	var found bool
	for _, e := range auditEvents(t, database, audit.EventAgentDeleteApplied) {
		if e.ResourceID.String != strconv.FormatInt(nodeID, 10) {
			continue
		}
		found = true
		require.Equal(t, agentID, e.ActorName)
		var details map[string]any
		require.NoError(t, json.Unmarshal([]byte(e.DetailsJSON), &details))
		require.Equal(t, agentID, details["agentId"])
		require.EqualValues(t, nodeID, details["assetId"])
	}
	require.True(t, found, "agent.deletion_applied for node %d", nodeID)
}

func TestDrainer_NodeDeletedScopeEverywhere(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()
	// Whatever the default says, an explicit scope wins.
	seedDeleteDefault(t, env.db, "ignore", "phone-1", "phone-2")

	t.Run("owned node", func(t *testing.T) {
		nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "owned.jpg")
		enqueueEventAs(t, env.db, "phone-1", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: agent.DeleteScopeEverywhere})
		stats, err := drainer.DrainAll(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, stats.Processed)
		node := nodeState(t, env.db, nodeUUID)
		require.Equal(t, "TRASHED", node.LifecycleState)
		require.Equal(t, sql.NullString{String: "phone-1", Valid: true}, trashedBy(t, env.db, node.ID))
		requireAppliedAudit(t, env.db, "phone-1", node.ID)
	})

	t.Run("node another device created", func(t *testing.T) {
		nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "theirs.jpg")
		enqueueEventAs(t, env.db, "phone-2", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: agent.DeleteScopeEverywhere})
		stats, err := drainer.DrainAll(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, stats.Processed)
		node := nodeState(t, env.db, nodeUUID)
		require.Equal(t, "TRASHED", node.LifecycleState)
		require.Equal(t, sql.NullString{String: "phone-2", Valid: true}, trashedBy(t, env.db, node.ID))
		requireAppliedAudit(t, env.db, "phone-2", node.ID)
	})

	t.Run("canonical node behind an alias uuid", func(t *testing.T) {
		hash := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		canonical := uuid.New().String()
		enqueueEventAs(t, env.db, "phone-1", agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: canonical, FilePath: filepath.Join(env.staging, "canon.dng"), FullHash: &hash,
		})
		aliasUUID := uuid.New().String()
		enqueueEventAs(t, env.db, "phone-2", agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: aliasUUID, FilePath: filepath.Join(env.staging, "dup.dng"), FullHash: &hash,
		})
		stats, err := drainer.DrainAll(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, stats.Processed)

		enqueueEventAs(t, env.db, "phone-2", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: aliasUUID, Scope: agent.DeleteScopeEverywhere})
		stats, err = drainer.DrainAll(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, stats.Processed)
		node := nodeState(t, env.db, canonical)
		require.Equal(t, "TRASHED", node.LifecycleState)
		require.Equal(t, sql.NullString{String: "phone-2", Valid: true}, trashedBy(t, env.db, node.ID))
		requireAppliedAudit(t, env.db, "phone-2", node.ID)
	})
}

func TestDrainer_NodeDeletedScopeHereKeepsNode(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()
	// Even a "trash" default does not apply to an explicit "here".
	seedDeleteDefault(t, env.db, "trash", "phone-1", "phone-2")

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "keep.jpg")
	before := nodeState(t, env.db, nodeUUID)
	enqueueEventAs(t, env.db, "phone-1", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: agent.DeleteScopeHere})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, before, nodeState(t, env.db, nodeUUID))
	require.Len(t, auditEvents(t, env.db, audit.EventAgentDeleteIgnored), 1)
	require.Empty(t, auditEvents(t, env.db, audit.EventAgentDeleteApplied))
}

func TestDrainer_NodeDeletedMalformedScope(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "x.jpg")
	eventUUID := enqueueEventAs(t, env.db, "phone-1", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: "everything"})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Failed)
	ev, err := env.db.Reader.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: eventUUID, AgentID: "phone-1"})
	require.NoError(t, err)
	require.Equal(t, "FAILED", ev.Status)
	require.Contains(t, ev.ErrorLog.String, agent.ErrMalformedPayload.Error())
	require.Equal(t, "ACTIVE", nodeState(t, env.db, nodeUUID).LifecycleState)
}

func TestDrainer_NodeDeletedWithoutScopeUsesPairingDefault(t *testing.T) {
	for _, tc := range []struct {
		def     string
		trashed bool
	}{{"trash", true}, {"ignore", false}, {"ask", false}} {
		t.Run(tc.def, func(t *testing.T) {
			env := setupTestDB(t)
			drainer := agent.NewDrainer(env.db, env.guard, nil)
			ctx := context.Background()
			seedDeleteDefault(t, env.db, tc.def, "phone-1", "phone-2")

			nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "legacy.jpg")
			enqueueEventAs(t, env.db, "phone-1", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID})
			stats, err := drainer.DrainAll(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, stats.Processed)
			node := nodeState(t, env.db, nodeUUID)
			if tc.trashed {
				require.Equal(t, "TRASHED", node.LifecycleState)
				require.Equal(t, sql.NullString{String: "phone-1", Valid: true}, trashedBy(t, env.db, node.ID))
				requireAppliedAudit(t, env.db, "phone-1", node.ID)
			} else {
				require.Equal(t, "ACTIVE", node.LifecycleState)
				require.Len(t, auditEvents(t, env.db, audit.EventAgentDeleteIgnored), 1)
			}

			// Another device's node is refused on this path, whatever the default.
			other := createDeviceNode(t, env, drainer, "phone-1", "other.jpg")
			enqueueEventAs(t, env.db, "phone-2", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: other})
			stats, err = drainer.DrainAll(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, stats.Failed)
			require.Equal(t, "ACTIVE", nodeState(t, env.db, other).LifecycleState)
		})
	}
}

// A web trash is not attributed to a device, even when a device trashed the
// same node earlier and the node was restored in between.
func TestDrainer_NodeDeletedAlreadyTrashedKeepsAttribution(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "web.jpg")
	node := nodeState(t, env.db, nodeUUID)
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.MarkNodeTrashed(ctx, node.ID); err != nil {
			return err
		}
		return q.RecordNodeTrashedAt(ctx, sqlcgen.RecordNodeTrashedAtParams{NodeID: node.ID, TrashedAt: sql.NullInt64{Int64: 5, Valid: true}})
	}))
	enqueueEventAs(t, env.db, "phone-1", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: agent.DeleteScopeEverywhere})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.False(t, trashedBy(t, env.db, node.ID).Valid)
}

func deviceDelete(t *testing.T, env *testEnv, drainer *agent.Drainer, agentID, nodeUUID string) {
	t.Helper()
	enqueueEventAs(t, env.db, agentID, agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: agent.DeleteScopeEverywhere})
	stats, err := drainer.DrainAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
}

func deviceRestore(t *testing.T, env *testEnv, drainer *agent.Drainer, agentID, nodeUUID string) {
	t.Helper()
	enqueueEventAs(t, env.db, agentID, agent.EventNodeRestored, agent.NodeRestoredPayload{NodeUUID: nodeUUID})
	stats, err := drainer.DrainAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
}

// requireRestoreAudit expects exactly one entry of event for nodeID by agentID
// and returns its reason ("" when absent).
func requireRestoreAudit(t *testing.T, database *db.DB, event, agentID string, nodeID int64) string {
	t.Helper()
	var reasons []string
	for _, e := range auditEvents(t, database, event) {
		if e.ResourceID.String != strconv.FormatInt(nodeID, 10) {
			continue
		}
		require.Equal(t, agentID, e.ActorName)
		var details map[string]any
		require.NoError(t, json.Unmarshal([]byte(e.DetailsJSON), &details))
		require.Equal(t, agentID, details["agentId"])
		require.EqualValues(t, nodeID, details["assetId"])
		reason, _ := details["reason"].(string)
		reasons = append(reasons, reason)
	}
	require.Len(t, reasons, 1, "%s for node %d", event, nodeID)
	return reasons[0]
}

func TestDrainer_NodeRestoredByTrashingDevice(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "back.jpg")
	node := nodeState(t, env.db, nodeUUID)
	deviceDelete(t, env, drainer, "phone-1", nodeUUID)
	require.Equal(t, "TRASHED", nodeState(t, env.db, nodeUUID).LifecycleState)

	deviceRestore(t, env, drainer, "phone-1", nodeUUID)

	restored := nodeState(t, env.db, nodeUUID)
	require.Equal(t, "ACTIVE", restored.LifecycleState)
	require.FileExists(t, restored.FilePath)
	require.False(t, trashedBy(t, env.db, node.ID).Valid)
	require.Empty(t, requireRestoreAudit(t, env.db, audit.EventAgentRestoreApplied, "phone-1", node.ID))
	require.Empty(t, auditEvents(t, env.db, audit.EventAgentRestoreIgnored))
}

func TestDrainer_NodeRestoredByOtherDeviceIgnored(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "mine.jpg")
	node := nodeState(t, env.db, nodeUUID)
	deviceDelete(t, env, drainer, "phone-1", nodeUUID)

	deviceRestore(t, env, drainer, "phone-2", nodeUUID)

	require.Equal(t, "TRASHED", nodeState(t, env.db, nodeUUID).LifecycleState)
	require.Equal(t, sql.NullString{String: "phone-1", Valid: true}, trashedBy(t, env.db, node.ID))
	require.Equal(t, "trashed_by_other", requireRestoreAudit(t, env.db, audit.EventAgentRestoreIgnored, "phone-2", node.ID))
	require.Empty(t, auditEvents(t, env.db, audit.EventAgentRestoreApplied))
}

func TestDrainer_NodeRestoredAfterWebTrashIgnored(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "web.jpg")
	node := nodeState(t, env.db, nodeUUID)
	_, err := pipeline.TrashAssetQueueRemovals(ctx, env.db, env.guard, nil, node.ID, false, false)
	require.NoError(t, err)

	deviceRestore(t, env, drainer, "phone-1", nodeUUID)

	require.Equal(t, "TRASHED", nodeState(t, env.db, nodeUUID).LifecycleState)
	require.Equal(t, "trashed_by_other", requireRestoreAudit(t, env.db, audit.EventAgentRestoreIgnored, "phone-1", node.ID))
}

func TestDrainer_NodeRestoredNotTrashedAndArchivedIgnored(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	activeUUID := createDeviceNode(t, env, drainer, "phone-1", "active.jpg")
	active := nodeState(t, env.db, activeUUID)
	deviceRestore(t, env, drainer, "phone-1", activeUUID)
	require.Equal(t, "ACTIVE", nodeState(t, env.db, activeUUID).LifecycleState)
	require.Equal(t, "not_trashed", requireRestoreAudit(t, env.db, audit.EventAgentRestoreIgnored, "phone-1", active.ID))

	archivedUUID := createDeviceNode(t, env, drainer, "phone-1", "archived.jpg")
	archived := nodeState(t, env.db, archivedUUID)
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, archived.ID) }))
	deviceRestore(t, env, drainer, "phone-1", archivedUUID)
	require.Equal(t, "ARCHIVED", nodeState(t, env.db, archivedUUID).LifecycleState)
	require.Equal(t, "archived", requireRestoreAudit(t, env.db, audit.EventAgentRestoreIgnored, "phone-1", archived.ID))
}

func TestDrainer_NodeRestoredViaAliasRestoresCanonical(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	hash := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	canonical := uuid.New().String()
	canonPath := filepath.Join(env.staging, "canon2.dng")
	require.NoError(t, os.WriteFile(canonPath, []byte("canon2"), 0o644))
	enqueueEventAs(t, env.db, "phone-1", agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: canonical, FilePath: canonPath, FullHash: &hash,
	})
	aliasUUID := uuid.New().String()
	enqueueEventAs(t, env.db, "phone-2", agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: aliasUUID, FilePath: filepath.Join(env.staging, "dup2.dng"), FullHash: &hash,
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.Processed)

	// phone-2 trashes through its alias, then restores through it.
	deviceDelete(t, env, drainer, "phone-2", aliasUUID)
	node := nodeState(t, env.db, canonical)
	require.Equal(t, "TRASHED", node.LifecycleState)

	deviceRestore(t, env, drainer, "phone-2", aliasUUID)

	require.Equal(t, "ACTIVE", nodeState(t, env.db, canonical).LifecycleState)
	require.FileExists(t, canonPath)
	require.Empty(t, requireRestoreAudit(t, env.db, audit.EventAgentRestoreApplied, "phone-2", node.ID))
}

// A restore whose cascaded export cannot come back (its original path is
// occupied again while its .trash/ copy exists) fails AFTER the master was
// restored inside the event's transaction. That must roll back -- master
// still TRASHED, file still in .trash/ -- not commit as an "ignored" restore.
func TestDrainer_NodeRestoredExportCollisionRollsBack(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := createDeviceNode(t, env, drainer, "phone-1", "master.jpg")
	master := nodeState(t, env.db, nodeUUID)

	exportPath := filepath.Join(env.exports, "export.jpg")
	require.NoError(t, os.WriteFile(exportPath, []byte("export"), 0o644))
	var export sqlcgen.MediaNode
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		export, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.New().String(), StorageLocationID: env.locID2, FilePath: exportPath, FileName: "export.jpg",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: export.ID, RelationshipType: "FINAL_EXPORT",
			Confidence: 0.8, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	deviceDelete(t, env, drainer, "phone-1", nodeUUID)
	require.Equal(t, "TRASHED", nodeState(t, env.db, nodeUUID).LifecycleState)
	require.NoFileExists(t, exportPath, "the export must have been cascaded into .trash/")

	// Something re-creates the export's original path: both copies exist.
	require.NoError(t, os.WriteFile(exportPath, []byte("new"), 0o644))

	enqueueEventAs(t, env.db, "phone-1", agent.EventNodeRestored, agent.NodeRestoredPayload{NodeUUID: nodeUUID})
	_, err := drainer.DrainAll(ctx)
	require.NoError(t, err)

	require.Equal(t, "TRASHED", nodeState(t, env.db, nodeUUID).LifecycleState, "a half-applied restore must roll back")
	require.NoFileExists(t, master.FilePath, "the master file must be back in .trash/")
	require.Empty(t, auditEvents(t, env.db, audit.EventAgentRestoreApplied))
	require.Empty(t, auditEvents(t, env.db, audit.EventAgentRestoreIgnored))
}
