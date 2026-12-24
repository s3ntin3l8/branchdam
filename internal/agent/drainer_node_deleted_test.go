package agent_test

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

type mockImmichScanner struct {
	scanned bool
}

func (m *mockImmichScanner) TriggerScan(ctx context.Context) error {
	m.scanned = true
	return nil
}

func TestDrainer_NodeDeleted_PurgesRemoteSyncStateAndTriggersImmichScan(t *testing.T) {
	env := setupTestDB(t)

	nodeUUID := uuid.New().String()
	var nodeID int64

	// Create node
	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: env.locID1,
			FilePath:          filepath.Join(env.staging, "delete_me.jpg"),
			FileName:          "delete_me.jpg",
			FileExt:           ".jpg",
			SizeBytes:         1024,
			MtimeUnix:         time.Now().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err == nil {
			nodeID = n.ID
		}
		return err
	})
	require.NoError(t, err)

	// Attach remote sync state
	err = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.UpsertRemoteSyncState(context.Background(), sqlcgen.UpsertRemoteSyncStateParams{
			NodeID:     nodeID,
			Remote:     "IMMICH",
			SyncStatus: "PUSHED",
		})
		return err
	})
	require.NoError(t, err)

	scanner := &mockImmichScanner{}
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default(), agent.WithImmichScanner(scanner))
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")

	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: nodeUUID,
	})

	stats, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.True(t, scanner.scanned)

	// Verify media_nodes lifecycle_state is TRASHED
	node, err := env.db.Reader.GetMediaNodeByID(context.Background(), nodeID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", node.LifecycleState)

	// Verify remote_sync_state is deleted
	syncRows, err := env.db.Reader.ListRemoteSyncStateByNode(context.Background(), nodeID)
	require.NoError(t, err)
	require.Empty(t, syncRows)
}

func TestDrainer_NodeDeleted_MovesToTrashAndUnlinksImmichExport(t *testing.T) {
	env := setupTestDB(t)
	scanner := &mockImmichScanner{}
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default(), agent.WithImmichScanner(scanner))
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")

	// Setup physical files on disk
	masterFile := filepath.Join(env.staging, "2026", "08", "IMG_0042.JPG")
	exportFile := filepath.Join(env.exports, "immich", "2026", "08", "IMG_0042.JPG")
	require.NoError(t, os.MkdirAll(filepath.Dir(masterFile), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(exportFile), 0o755))
	require.NoError(t, os.WriteFile(masterFile, []byte("master image bytes"), 0o644))
	require.NoError(t, os.WriteFile(exportFile, []byte("export image bytes"), 0o644))

	masterUUID := uuid.New().String()
	exportUUID := uuid.New().String()

	var (
		masterNodeID int64
		exportNodeID int64
	)
	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		mn, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          masterUUID,
			StorageLocationID: env.locID1,
			FilePath:          masterFile,
			FileName:          "IMG_0042.JPG",
			FileExt:           ".JPG",
			SizeBytes:         18,
			MtimeUnix:         time.Now().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		masterNodeID = mn.ID

		en, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          exportUUID,
			StorageLocationID: env.locID2,
			FilePath:          exportFile,
			FileName:          "IMG_0042.JPG",
			FileExt:           ".JPG",
			SizeBytes:         18,
			MtimeUnix:         time.Now().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		exportNodeID = en.ID

		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     masterNodeID,
			TargetNodeID:     exportNodeID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       1.0,
			Tier:             1,
			Resolver:         "immich_export",
			EvidenceJson:     `{"reason":"immich_export"}`,
			ReviewState:      "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}

		_, err = q.UpsertRemoteSyncState(context.Background(), sqlcgen.UpsertRemoteSyncStateParams{
			NodeID:     masterNodeID,
			Remote:     "IMMICH",
			SyncStatus: "PUSHED",
		})
		if err != nil {
			return err
		}

		_, err = q.UpsertRemoteSyncState(context.Background(), sqlcgen.UpsertRemoteSyncStateParams{
			NodeID:     exportNodeID,
			Remote:     "IMMICH",
			SyncStatus: "PUSHED",
		})
		return err
	})
	require.NoError(t, err)

	// Process EVENT_NODE_DELETED for the master node
	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: masterUUID,
	})

	stats, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.True(t, scanner.scanned, "Immich library rescan should be triggered")

	// 1. Master file at original path is gone
	_, statErr := os.Stat(masterFile)
	require.True(t, os.IsNotExist(statErr), "original master file should no longer exist at original path")

	// 2. Master file moved to .trash/<relPath>.<nodeUUID>.<ext>
	trashPath := filepath.Join(env.staging, ".trash", "2026", "08", "IMG_0042."+masterUUID+".JPG")
	trashData, err := os.ReadFile(trashPath)
	require.NoError(t, err, "master file must be safely moved into .trash buffer")
	require.Equal(t, []byte("master image bytes"), trashData)

	// 3. Export file is removed from disk immediately
	_, expStatErr := os.Stat(exportFile)
	require.True(t, os.IsNotExist(expStatErr), "Immich export file must be removed from disk immediately")

	// 4. DB nodes are marked TRASHED
	mNode, err := env.db.Reader.GetMediaNodeByID(context.Background(), masterNodeID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", mNode.LifecycleState)

	eNode, err := env.db.Reader.GetMediaNodeByID(context.Background(), exportNodeID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", eNode.LifecycleState)

	// 5. Remote sync state for both is deleted
	mSync, err := env.db.Reader.ListRemoteSyncStateByNode(context.Background(), masterNodeID)
	require.NoError(t, err)
	require.Empty(t, mSync)

	eSync, err := env.db.Reader.ListRemoteSyncStateByNode(context.Background(), exportNodeID)
	require.NoError(t, err)
	require.Empty(t, eSync)
}

func TestDrainer_NodeDeleted_AvoidsOverwritingExistingTrashFile(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")

	// Pre-create an unrelated file at the canonical .trash/<rel> path so we
	// can verify the trash routine does NOT clobber it: the new scheme is
	// .trash/<rel>.<node_uuid>.<ext>, so the pre-existing file's name does
	// not include the second node's UUID.
	trashPath := filepath.Join(env.staging, ".trash", "IMG_9999.JPG")
	require.NoError(t, os.MkdirAll(filepath.Dir(trashPath), 0o755))
	require.NoError(t, os.WriteFile(trashPath, []byte("unrelated trash file"), 0o644))

	// Now create a new master file at the same original path
	masterFile := filepath.Join(env.staging, "IMG_9999.JPG")
	require.NoError(t, os.WriteFile(masterFile, []byte("second deleted version"), 0o644))

	masterUUID := uuid.New().String()
	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          masterUUID,
			StorageLocationID: env.locID1,
			FilePath:          masterFile,
			FileName:          "IMG_9999.JPG",
			FileExt:           ".JPG",
			SizeBytes:         22,
			MtimeUnix:         time.Now().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	require.NoError(t, err)

	// Delete the second master node
	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: masterUUID,
	})

	stats, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	// The pre-existing trash file is untouched
	origTrashData, err := os.ReadFile(trashPath)
	require.NoError(t, err)
	require.Equal(t, []byte("unrelated trash file"), origTrashData)

	// The new node's trash copy lives at .trash/<rel>.<uuid>.<ext>, distinct
	// from any other node that might have trashed the same rel path.
	uuidTrashPath := filepath.Join(env.staging, ".trash", "IMG_9999."+masterUUID+".JPG")
	uuidData, err := os.ReadFile(uuidTrashPath)
	require.NoError(t, err, "second deleted file should be saved under uuid-suffixed name")
	require.Equal(t, []byte("second deleted version"), uuidData)
}

func TestDrainer_NodeDeleted_Tier3Master(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			ctx := context.Background()
			env := setupTestDB(t)
			scanner := &mockImmichScanner{}
			drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithImmichScanner(scanner))
			if enabled {
				seedDeleteDefault(t, env.db, "trash", "agent-test")
			} else {
				seedDeleteDefault(t, env.db, "ask", "agent-test")
			}

			filePath := filepath.Join(env.archive, "RAW_0099.ARW")
			data := []byte("tier 3 protected raw bytes")
			require.NoError(t, os.WriteFile(filePath, data, 0o644))
			nodeUUID := uuid.New().String()
			require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid:          nodeUUID,
					StorageLocationID: env.locID3,
					FilePath:          filePath,
					FileName:          filepath.Base(filePath),
					FileExt:           ".ARW",
					SizeBytes:         int64(len(data)),
					IndexingStatus:    "INDEXED_FULL",
					GraphStatus:       "UNLINKED",
					LifecycleState:    "ACTIVE",
				})
				return err
			}))
			before := nodeState(t, env.db, nodeUUID)

			ev := enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID})
			stats, err := drainer.DrainAll(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, stats.Processed)
			require.Zero(t, stats.Failed)
			processed, err := env.db.Reader.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: ev.EventUuid, AgentID: ev.AgentID})
			require.NoError(t, err)
			require.Equal(t, "PROCESSED", processed.Status)
			require.Zero(t, processed.RetryCount)

			node := nodeState(t, env.db, nodeUUID)
			got, err := os.ReadFile(filePath)
			require.NoError(t, err)
			require.Equal(t, data, got)
			require.NoDirExists(t, filepath.Join(env.archive, ".trash"))

			entries, total, err := audit.NewService(env.db, nil).ListActivity(ctx, audit.Filter{}, 10, 0)
			require.NoError(t, err)
			if enabled {
				require.Equal(t, "TRASHED", node.LifecycleState)
				require.True(t, scanner.scanned)
				require.EqualValues(t, 1, total)
				require.Equal(t, audit.EventAgentDeleteApplied, entries[0].Event)
			} else {
				require.Equal(t, before, node)
				require.False(t, scanner.scanned)
				require.EqualValues(t, 1, total)
				require.Len(t, entries, 1)
				entry := entries[0]
				require.Equal(t, audit.EventAgentDeleteIgnored, entry.Event)
				require.Equal(t, audit.ActorKindMachine, entry.ActorKind)
				require.Equal(t, "agent-test", entry.ActorName)
				require.Equal(t, "asset", entry.ResourceType)
				require.Equal(t, sql.NullString{String: strconv.FormatInt(node.ID, 10), Valid: true}, entry.ResourceID)
			}
		})
	}
}

func TestDrainer_NodeDeleted_ImmichExportInReadOnlyTier_RefusedByGuard(t *testing.T) {
	env := setupTestDB(t)

	// Setup a master in writable staging, and an export located in read-only archive
	masterFile := filepath.Join(env.staging, "master.jpg")
	exportFile := filepath.Join(env.archive, "export_in_readonly.jpg")
	require.NoError(t, os.WriteFile(masterFile, []byte("master"), 0o644))
	require.NoError(t, os.WriteFile(exportFile, []byte("export in ro"), 0o644))

	masterUUID := uuid.New().String()
	exportUUID := uuid.New().String()
	var masterID, exportID int64

	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		mn, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          masterUUID,
			StorageLocationID: env.locID1,
			FilePath:          masterFile,
			FileName:          "master.jpg",
			FileExt:           ".jpg",
			LifecycleState:    "ACTIVE",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
		})
		if err != nil {
			return err
		}
		masterID = mn.ID

		en, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          exportUUID,
			StorageLocationID: env.locID3, // ReadOnly tier
			FilePath:          exportFile,
			FileName:          "export_in_readonly.jpg",
			FileExt:           ".jpg",
			LifecycleState:    "ACTIVE",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "LINKED",
		})
		if err != nil {
			return err
		}
		exportID = en.ID

		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     masterID,
			TargetNodeID:     exportID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       1.0,
			Tier:             1,
			Resolver:         "immich_export",
			EvidenceJson:     `{}`,
			ReviewState:      "AUTO_ACCEPTED",
		})
		return err
	})
	require.NoError(t, err)

	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")

	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: masterUUID,
	})

	stats, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	// Master was trashed and marked TRASHED
	mNode, err := env.db.Reader.GetMediaNodeByID(context.Background(), masterID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", mNode.LifecycleState)

	// Read-only export file is preserved on disk because Guard rejected the deletion
	data, err := os.ReadFile(exportFile)
	require.NoError(t, err, "export file in read-only tier must not be deleted by Guard")
	require.Equal(t, []byte("export in ro"), data)

	// Export node in DB remains ACTIVE
	eNode, err := env.db.Reader.GetMediaNodeByID(context.Background(), exportID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", eNode.LifecycleState)
}

func TestDrainer_NodeDeleted_CascadesToCompanions(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")

	masterFile := filepath.Join(env.staging, "2026", "08", "DJI_0001.MP4")
	srtFile := filepath.Join(env.staging, "2026", "08", "DJI_0001.SRT")
	require.NoError(t, os.MkdirAll(filepath.Dir(masterFile), 0o755))
	require.NoError(t, os.WriteFile(masterFile, []byte("mp4 bytes"), 0o644))
	require.NoError(t, os.WriteFile(srtFile, []byte("srt bytes"), 0o644))

	masterUUID := uuid.New().String()
	srtUUID := uuid.New().String()
	var masterNodeID, srtNodeID int64

	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		mn, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: masterUUID, StorageLocationID: env.locID1, FilePath: masterFile,
			FileName: "DJI_0001.MP4", FileExt: ".MP4", SizeBytes: 9, MtimeUnix: time.Now().Unix(),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		masterNodeID = mn.ID

		sn, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: srtUUID, StorageLocationID: env.locID1, FilePath: srtFile,
			FileName: "DJI_0001.SRT", FileExt: ".SRT", SizeBytes: 9, MtimeUnix: time.Now().Unix(),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		srtNodeID = sn.ID

		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: masterNodeID, TargetNodeID: srtNodeID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	require.NoError(t, err)

	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: masterUUID,
	})

	stats, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	_, statErr := os.Stat(srtFile)
	require.True(t, os.IsNotExist(statErr), "companion .SRT should be moved out of original path")
	srtTrash := filepath.Join(env.staging, ".trash", "2026", "08", "DJI_0001."+srtUUID+".SRT")
	require.FileExists(t, srtTrash)

	gotSrt, err := env.db.Reader.GetMediaNodeByID(context.Background(), srtNodeID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)

	open, err := env.db.Reader.ListOpenTrashCascadeExports(context.Background(), masterNodeID)
	require.NoError(t, err)
	require.Equal(t, []int64{srtNodeID}, open)
}
