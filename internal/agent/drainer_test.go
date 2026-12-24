package agent_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type testEnv struct {
	db           *db.DB
	guard        *storage.Guard
	staging      string
	exports      string
	archive      string
	locID1       int64
	locID2       int64
	locID3       int64
	locIDVirtual int64
	virtualRoot  string
}

func setupTestDB(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	// A real temp-file DB, not ":memory:": a bare ":memory:" DSN gives every
	// SQLite connection its own isolated, empty database (no cache=shared),
	// so db.DB's reader pool -- a separate *sql.DB from the writer, up to
	// readerConns connections -- would never see anything the writer
	// commits. graph.Engine.ResolveAndCommit reads exclusively through the
	// reader pool (internal/graph/lookup.go), so any test exercising it
	// (WithEngine) needs a DB the reader pool can actually see. Matches
	// internal/httpapi's test harness (fullTestServer), which already uses
	// a temp file for the same reason.
	database, err := db.Open(context.Background(), filepath.Join(root, "agent_test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	staging := filepath.Join(root, "staging")
	exports := filepath.Join(root, "exports")
	archive := filepath.Join(root, "archive")
	for _, d := range []string{staging, exports, archive} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}

	resStaging, err := filepath.EvalSymlinks(staging)
	require.NoError(t, err)
	resExports, err := filepath.EvalSymlinks(exports)
	require.NoError(t, err)
	resArchive, err := filepath.EvalSymlinks(archive)
	require.NoError(t, err)

	ctx := context.Background()
	var loc1, loc2, loc3, locVirtual sqlcgen.StorageLocation
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc1, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:     "local_staging",
			RootPath: resStaging,
			Tier:     "TIER0_LOCAL_STAGING",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc2, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:     "exports",
			RootPath: resExports,
			Tier:     "TIER2_EXPORTS",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc3, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:     "archive",
			RootPath: resArchive,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 1,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		// Virtual storage location for integration project nodes (Resolve,
		// Premiere, etc.). Root path is a conventional absolute path;
		// Guard resolves it lexically without filesystem I/O.
		locVirtual, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name:      "resolve-virtual",
			RootPath:  "/virtual/resolve",
			Tier:      "TIER0_LOCAL_STAGING",
			ReadOnly:  1,
			Prunable:  0,
			IsVirtual: 1,
		})
		return err
	})
	require.NoError(t, err)

	guard := storage.NewGuard([]storage.Location{
		{ID: loc1.ID, Name: "local_staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: loc2.ID, Name: "exports", RootPath: resExports, Tier: "TIER2_EXPORTS", ReadOnly: false},
		{ID: loc3.ID, Name: "archive", RootPath: resArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
		{ID: locVirtual.ID, Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "TIER0_LOCAL_STAGING", ReadOnly: true, IsVirtual: true},
	})

	return &testEnv{
		db:           database,
		guard:        guard,
		staging:      resStaging,
		exports:      resExports,
		archive:      resArchive,
		locID1:       loc1.ID,
		locID2:       loc2.ID,
		locID3:       loc3.ID,
		locIDVirtual: locVirtual.ID,
		virtualRoot:  "/virtual/resolve",
	}
}

// seedDeleteDefault gives each agent a pairing row with the given
// delete_default, which is what a scope-less EVENT_NODE_DELETED consults.
func seedDeleteDefault(t *testing.T, database *db.DB, value string, agentIDs ...string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range agentIDs {
			row, err := q.CreateDevicePairing(ctx, sqlcgen.CreateDevicePairingParams{
				AgentID: id, FriendlyLabel: id, CreatedAt: 1, CreatedBy: "test",
			})
			if err != nil {
				return err
			}
			if err := q.SetDevicePairingDeleteDefault(ctx, sqlcgen.SetDevicePairingDeleteDefaultParams{
				ID: row.ID, DeleteDefault: sql.NullString{String: value, Valid: true},
			}); err != nil {
				return err
			}
		}
		return nil
	}))
}

func enqueueEvent(t *testing.T, database *db.DB, eventType string, payload any) sqlcgen.EnqueueAgentEventRow {
	t.Helper()
	ctx := context.Background()
	eventUUID := uuid.New().String()

	var payloadStr string
	switch p := payload.(type) {
	case string:
		payloadStr = p
	default:
		b, err := json.Marshal(p)
		require.NoError(t, err)
		payloadStr = string(b)
	}

	// The mechanics tests below build nodes directly (bypassing
	// EVENT_NODE_CREATED) and then act on them as "agent-test". Devices may
	// only act on nodes they created, so register that creator here for the
	// event types that require ownership. Ownership itself is covered by
	// ownership_drainer_test.go, which uses enqueueEventAs.
	switch eventType {
	case agent.EventNodeMoved, agent.EventNodeDeleted, agent.EventPathRebased:
		var ref struct {
			NodeUUID string `json:"nodeUuid"`
		}
		if json.Unmarshal([]byte(payloadStr), &ref) == nil && ref.NodeUUID != "" {
			require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
				if _, err := q.GetNodeCreator(ctx, ref.NodeUUID); err == nil {
					return nil
				}
				if _, err := q.GetMediaNodeByUUID(ctx, ref.NodeUUID); err != nil {
					return nil //nolint:nilerr // node doesn't exist yet (e.g. insert-on-unknown rebase)
				}
				return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: ref.NodeUUID, AgentID: "agent-test"})
			}))
		}
	}

	var row sqlcgen.EnqueueAgentEventRow
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		row, err = q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid:   eventUUID,
			AgentID:     "agent-test",
			EventType:   eventType,
			PayloadJson: payloadStr,
		})
		return err
	})
	require.NoError(t, err)
	return row
}

func TestDrainer_NodeMoved_And_Deleted(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	seedDeleteDefault(t, env.db, "trash", "agent-test", "phone-1", "phone-2", "workstation-1")
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "initial.mov"),
	})

	// Move node
	newPath := filepath.Join(env.staging, "renamed.mov")
	enqueueEvent(t, env.db, agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID:    nodeUUID,
		NewFilePath: newPath,
		NewFileName: "renamed.mov",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.Processed)

	// Verify path updated
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.Equal(t, newPath, node.FilePath)
		require.Equal(t, "ACTIVE", node.LifecycleState)
		return nil
	})
	require.NoError(t, err)

	// Delete node
	enqueueEvent(t, env.db, agent.EventNodeDeleted, agent.NodeDeletedPayload{
		NodeUUID: nodeUUID,
	})

	stats, err = drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	// Verify lifecycle_state is TRASHED (not removed from DB)
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.Equal(t, "TRASHED", node.LifecycleState)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_PathRebased_Known_And_Unknown_Node(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Scenario 1: Known node rebased from staging to exports
	knownUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: knownUUID, FilePath: filepath.Join(env.staging, "clip1.mov"),
	})
	rebasedPath1 := filepath.Join(env.exports, "clip1.mov")
	enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       knownUUID,
		TargetFilePath: rebasedPath1,
	})

	// Scenario 2: Unknown node rebased (agent source of truth)
	unknownUUID := uuid.New().String()
	fastHash := "1122334455667788"
	rebasedPath2 := filepath.Join(env.exports, "clip2_direct.mov")
	enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       unknownUUID,
		TargetFilePath: rebasedPath2,
		FastHash:       &fastHash,
		SizeBytes:      1024,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node1, err := q.GetMediaNodeByUUID(ctx, knownUUID)
		require.NoError(t, err)
		require.Equal(t, rebasedPath1, node1.FilePath)
		require.Equal(t, env.locID2, node1.StorageLocationID)

		node2, err := q.GetMediaNodeByUUID(ctx, unknownUUID)
		require.NoError(t, err)
		require.Equal(t, rebasedPath2, node2.FilePath)
		require.Equal(t, "ACTIVE", node2.LifecycleState)

		origin, err := q.GetNodeOrigin(ctx, node2.ID)
		require.NoError(t, err)
		require.Equal(t, "agent-test", origin.AgentID.String)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_PoisonPill_And_MalformedPayload(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Enqueue malformed JSON
	badEvent := enqueueEvent(t, env.db, agent.EventNodeCreated, "{invalid-json")

	// Enqueue good event behind it
	goodUUID := uuid.New().String()
	goodPath := filepath.Join(env.staging, "good.jpg")
	goodEvent := enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: goodUUID, FilePath: goodPath,
	})

	// Process queue
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 1, stats.Failed)

	// Verify bad event is marked FAILED with error_log
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: badEvent.EventUuid, AgentID: badEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "malformed")

		// Verify good event was processed
		evGood, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: goodEvent.EventUuid, AgentID: goodEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PROCESSED", evGood.Status)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_RefuseTier3Rebase(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	// The file-not-yet-present case is deliberately transient (retries,
	// not an immediate fatal failure -- see ErrArchiveFileNotYetPresent's
	// doc comment), so pin maxRetries=1 to reach a terminal FAILED state
	// within this test's single DrainAll call.
	drainer.SetMaxRetries(1)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "master.raw"),
	})
	// Issue #167: a Tier 3 target is refused unless the file already exists
	// there. This target is never created on disk, so it must still be
	// refused -- see TestDrainer_PathRebased_Tier3WhenFileAlreadyArchived
	// for the success case.
	tier3Path := filepath.Join(env.archive, "master.raw")
	tier3Event := enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       nodeUUID,
		TargetFilePath: tier3Path,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 1, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: tier3Event.EventUuid, AgentID: tier3Event.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "read-only")
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_RefuseTier3NodeMoved(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	// See TestDrainer_RefuseTier3Rebase: file-not-yet-present is transient.
	drainer.SetMaxRetries(1)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "clip.mov"),
	})
	// Same as TestDrainer_RefuseTier3Rebase: refused because the file was
	// never created on disk at the Tier 3 target, not because Tier 3 is
	// categorically off-limits (issue #167).
	tier3Path := filepath.Join(env.archive, "clip.mov")
	moveEvent := enqueueEvent(t, env.db, agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID:    nodeUUID,
		NewFilePath: tier3Path,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 1, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: moveEvent.EventUuid, AgentID: moveEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "read-only")
		return nil
	})
	require.NoError(t, err)
}

// TestDrainer_PathRebased_Tier3WhenFileAlreadyArchived is the spec
// §9-named scenario (issue #167, resolving the contradiction in #58): once
// the workstation agent has already copied a node's bytes into the Tier 3
// archive itself, a EVENT_PATH_REBASED for that node_uuid must succeed --
// branchDAM only records the new location in the database, it never writes
// to the archive.
func TestDrainer_PathRebased_Tier3WhenFileAlreadyArchived(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "master.raw"),
	})

	// The workstation agent has already placed the bytes in the archive.
	tier3Path := filepath.Join(env.archive, "master.raw")
	require.NoError(t, os.WriteFile(tier3Path, []byte("archived bytes"), 0o644))

	rebaseEvent := enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       nodeUUID,
		TargetFilePath: tier3Path,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.Processed) // node create + rebase
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: rebaseEvent.EventUuid, AgentID: rebaseEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PROCESSED", ev.Status)

		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.Equal(t, tier3Path, node.FilePath)
		require.Equal(t, env.locID3, node.StorageLocationID)
		require.Equal(t, "ACTIVE", node.LifecycleState)
		return nil
	})
	require.NoError(t, err)
}

// TestDrainer_NodeMoved_Tier3WhenFileAlreadyArchived mirrors
// TestDrainer_PathRebased_Tier3WhenFileAlreadyArchived for EVENT_NODE_MOVED.
func TestDrainer_NodeMoved_Tier3WhenFileAlreadyArchived(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "clip.mov"),
	})

	tier3Path := filepath.Join(env.archive, "clip.mov")
	require.NoError(t, os.WriteFile(tier3Path, []byte("archived bytes"), 0o644))

	moveEvent := enqueueEvent(t, env.db, agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID:    nodeUUID,
		NewFilePath: tier3Path,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: moveEvent.EventUuid, AgentID: moveEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PROCESSED", ev.Status)

		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.Equal(t, tier3Path, node.FilePath)
		require.Equal(t, env.locID3, node.StorageLocationID)
		return nil
	})
	require.NoError(t, err)
}

// TestDrainer_NonTier3ReadOnlyStaysRefusedEvenWithFile is issue #167's
// scoping guarantee: the file-already-present exemption applies ONLY to
// TIER3_MASTER_ARCHIVE, never to any other read-only location, even when
// the target file genuinely exists there. Without this test, a future
// change accidentally widening resolveRebaseTarget's Tier-3 check (e.g.
// dropping the loc.Tier != "TIER3_MASTER_ARCHIVE" guard, or a typo in the
// tier string literal) would go uncaught -- every other read-only fixture
// in this file is Tier 3, so none of them can distinguish "refused because
// Tier 3 and file missing" from "refused because read-only, full stop".
func TestDrainer_NonTier3ReadOnlyStaysRefusedEvenWithFile(t *testing.T) {
	env := setupTestDB(t)
	ctx := context.Background()

	// A read-only location that is NOT Tier 3 -- the schema permits this
	// (only Tier 3 is required to be read-only, not the reverse).
	roDir := filepath.Join(t.TempDir(), "readonly-import")
	require.NoError(t, os.MkdirAll(roDir, 0o755))
	resRoDir, err := filepath.EvalSymlinks(roDir)
	require.NoError(t, err)

	var roLoc sqlcgen.StorageLocation
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		roLoc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: 1, Prunable: 0,
		})
		return err
	})
	require.NoError(t, err)

	guard := storage.NewGuard([]storage.Location{
		{ID: env.locID1, Name: "local_staging", RootPath: env.staging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: roLoc.ID, Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: true},
	})
	drainer := agent.NewDrainer(env.db, guard, nil)
	drainer.SetMaxRetries(1) // this refusal is fatal, but pin it anyway for a deterministic single-pass assertion

	// The file genuinely exists -- this must still be refused, unlike the
	// Tier-3 case, which would allow it.
	targetPath := filepath.Join(resRoDir, "already_here.raw")
	require.NoError(t, os.WriteFile(targetPath, []byte("bytes"), 0o644))

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "orig.raw"),
	})
	rebaseEvent := enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       nodeUUID,
		TargetFilePath: targetPath,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 1, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: rebaseEvent.EventUuid, AgentID: rebaseEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "read-only")

		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.NotEqual(t, targetPath, node.FilePath, "the refused rebase must not have taken effect")
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_RetryPersistenceAcrossInvocations(t *testing.T) {
	env := setupTestDB(t)
	clock := newFakeClock()
	drainer1 := agent.NewDrainer(env.db, env.guard, nil, agent.WithClock(clock.Now))
	drainer1.SetMaxRetries(3)
	ctx := context.Background()

	// Enqueue a node moved event with unknown node UUID -> transient error (lookup node for move)
	unknownUUID := uuid.New().String()
	event := enqueueEvent(t, env.db, agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID:    unknownUUID,
		NewFilePath: filepath.Join(env.staging, "nonexistent.mov"),
	})

	// Pass 1: drainer1 runs ProcessPending once -> failure is transient, increments retry_count in DB to 1
	stats1, err := drainer1.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 0, stats1.Processed)
	require.Equal(t, 0, stats1.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: event.EventUuid, AgentID: event.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PENDING", ev.Status)
		require.Equal(t, int64(1), ev.RetryCount)
		require.True(t, ev.ErrorLog.Valid)
		require.Equal(t, clock.Now().Add(agent.RetryDelay(1)).Unix(), ev.NextAttemptAt)
		return nil
	})
	require.NoError(t, err)

	// Simulate restart: create a new Drainer instance with empty in-memory
	// state. The deferral lives in the DB, so it survives the restart.
	drainer2 := agent.NewDrainer(env.db, env.guard, nil, agent.WithClock(clock.Now))
	drainer2.SetMaxRetries(3)

	clock.Advance(agent.RetryDelay(1))

	// Pass 2: drainer2 runs ProcessPending -> retry_count becomes 2
	stats2, err := drainer2.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 0, stats2.Processed)
	require.Equal(t, 0, stats2.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: event.EventUuid, AgentID: event.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PENDING", ev.Status)
		require.Equal(t, int64(2), ev.RetryCount)
		return nil
	})
	require.NoError(t, err)

	clock.Advance(agent.RetryDelay(2))

	// Pass 3: drainer2 runs ProcessPending -> attempts reaches 3 >= maxRetries -> marks FAILED
	stats3, err := drainer2.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 0, stats3.Processed)
	require.Equal(t, 1, stats3.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: event.EventUuid, AgentID: event.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_RefuseArchivedNodeRebase(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Create a node, then archive it directly (as the pipeline's
	// version-collision path would on a real re-scan) without a
	// superseding successor -- ArchiveMediaNode alone is enough to
	// reproduce an ARCHIVED node with a stale node_uuid an agent might
	// still be holding.
	archivedUUID := uuid.New().String()
	var archivedID int64
	err := env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          archivedUUID,
			StorageLocationID: env.locID1,
			FilePath:          filepath.Join(env.staging, "old_version.mov"),
			FileName:          "old_version.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		archivedID = n.ID
		return q.ArchiveMediaNode(ctx, n.ID)
	})
	require.NoError(t, err)

	moveEvent := enqueueEvent(t, env.db, agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID:    archivedUUID,
		NewFilePath: filepath.Join(env.exports, "resurrected_via_move.mov"),
	})
	rebaseEvent := enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       archivedUUID,
		TargetFilePath: filepath.Join(env.exports, "resurrected_via_rebase.mov"),
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Processed)
	require.Equal(t, 2, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, evUUID := range []string{moveEvent.EventUuid, rebaseEvent.EventUuid} {
			ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: evUUID, AgentID: "agent-test"})
			require.NoError(t, err)
			require.Equal(t, "FAILED", ev.Status)
			require.True(t, ev.ErrorLog.Valid)
			require.Contains(t, ev.ErrorLog.String, "archived")
		}

		// The row itself must be untouched: still ARCHIVED, still at its
		// original path -- not resurrected to ACTIVE at either target.
		node, err := q.GetMediaNodeByUUID(ctx, archivedUUID)
		require.NoError(t, err)
		require.Equal(t, archivedID, node.ID)
		require.Equal(t, "ARCHIVED", node.LifecycleState)
		require.Equal(t, filepath.Join(env.staging, "old_version.mov"), node.FilePath)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_UnresolvableStorageLocationRefused(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	outsidePath := filepath.Join(t.TempDir(), "not_under_any_root.mov")

	// No payload storageLocationId at all.
	noIDUUID := uuid.New().String()
	noIDEvent := enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: noIDUUID, FilePath: outsidePath,
	})

	// A payload storageLocationId pointing at a real (Tier 3, read-only)
	// location must NOT let the node in via that ID -- Resolve(FilePath) is
	// the only source of truth, and Resolve fails for an out-of-root path
	// regardless of what storageLocationId claims.
	withIDUUID := uuid.New().String()
	withIDEvent := enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: withIDUUID, FilePath: outsidePath, StorageLocationID: env.locID3,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Processed)
	require.Equal(t, 2, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, evUUID := range []string{noIDEvent.EventUuid, withIDEvent.EventUuid} {
			ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: evUUID, AgentID: "agent-test"})
			require.NoError(t, err)
			require.Equal(t, "FAILED", ev.Status)
		}
		for _, nodeUUID := range []string{noIDUUID, withIDUUID} {
			_, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
			require.ErrorIs(t, err, sql.ErrNoRows, "neither node should have been created, and certainly not at location id 1")
		}
		return nil
	})
	require.NoError(t, err)
}

// TestDrainer_StartWaitProcessesInBackground is issue #166's first two
// acceptance criteria together: Start runs a background loop that picks up
// a newly enqueued event without an explicit DrainAll/ProcessPending call,
// and nudges after doing so; Wait joins cleanly once ctx is cancelled.
func TestDrainer_StartWaitProcessesInBackground(t *testing.T) {
	env := setupTestDB(t)
	nudged := make(chan struct{}, 1)
	drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithNudge(func() {
		select {
		case nudged <- struct{}{}:
		default:
		}
	}))

	ctx, cancel := context.WithCancel(context.Background())
	ev := enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid.New().String(), FilePath: filepath.Join(env.staging, "background.raw"),
	})

	drainer.Start(ctx, 10*time.Millisecond)

	select {
	case <-nudged:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the background drain loop to process the event and nudge")
	}

	cancel()
	waited := make(chan struct{})
	go func() {
		drainer.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait() did not return after ctx was cancelled")
	}

	err := env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		got, err := q.GetAgentEventByUUIDAndAgent(context.Background(), sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: ev.EventUuid, AgentID: ev.AgentID})
		require.NoError(t, err)
		require.Equal(t, "PROCESSED", got.Status)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_PathRebased_KnownAndUnknown_SetsIndexedFullWhenFullHashKnown(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	fullHash1 := "1111111111111111111111111111111111111111111111111111111111111111"
	fullHash2 := "2222222222222222222222222222222222222222222222222222222222222222"

	// 1. Unknown node rebased with FullHash -> inserted as INDEXED_FULL
	unknownUUID := uuid.New().String()
	unknownPath := filepath.Join(env.exports, "unknown_with_hash.arw")
	enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       unknownUUID,
		TargetFilePath: unknownPath,
		FullHash:       &fullHash1,
		SizeBytes:      1024,
	})

	// 2. Known node with INDEXED_SHALLOW rebased with FullHash -> updated to INDEXED_FULL
	knownUUID := uuid.New().String()
	knownPath := filepath.Join(env.staging, "known_shallow.arw")
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: knownUUID,
		FilePath: knownPath,
	})

	rebasedPath := filepath.Join(env.exports, "known_rebased_full.arw")
	enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID:       knownUUID,
		TargetFilePath: rebasedPath,
		FullHash:       &fullHash2,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node1, err := q.GetMediaNodeByUUID(ctx, unknownUUID)
		require.NoError(t, err)
		require.Equal(t, "INDEXED_FULL", node1.IndexingStatus)
		require.NotNil(t, node1.FullHash)
		require.Equal(t, fullHash1, *node1.FullHash)

		node2, err := q.GetMediaNodeByUUID(ctx, knownUUID)
		require.NoError(t, err)
		require.Equal(t, "INDEXED_FULL", node2.IndexingStatus)
		require.NotNil(t, node2.FullHash)
		require.Equal(t, fullHash2, *node2.FullHash)
		require.Equal(t, rebasedPath, node2.FilePath)
		return nil
	})
	require.NoError(t, err)
}
