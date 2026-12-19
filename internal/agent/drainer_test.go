package agent_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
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
					return nil // node doesn't exist yet (e.g. insert-on-unknown rebase)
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

func TestDrainer_NodeCreated_And_Idempotency(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	fastHash := "0123456789abcdef"
	filePath := filepath.Join(env.staging, "raw_001.arw")
	sourcePathHash := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	payload := agent.NodeCreatedPayload{
		NodeUUID:          nodeUUID,
		StorageLocationID: env.locID1,
		FilePath:          filePath,
		FileName:          "raw_001.arw",
		FileExt:           ".arw",
		SizeBytes:         50000000,
		MtimeUnix:         time.Now().Unix(),
		FastHash:          &fastHash,
		SourcePathHash:    &sourcePathHash,
	}

	enqueueEvent(t, env.db, agent.EventNodeCreated, payload)

	// Process batch
	stats, err := drainer.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Verify node exists in database
	var node sqlcgen.MediaNode
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.GetMediaNodeByUUID(ctx, nodeUUID)
		return err
	})
	require.NoError(t, err)
	require.Equal(t, filePath, node.FilePath)
	require.Equal(t, "ACTIVE", node.LifecycleState)
	require.NotNil(t, node.SourcePathHash)
	require.Equal(t, sourcePathHash, *node.SourcePathHash)

	// Enqueue duplicate event with same nodeUUID -> verify idempotency
	enqueueEvent(t, env.db, agent.EventNodeCreated, payload)
	stats, err = drainer.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
}

// TestDrainer_NodeCreated_GPSMetadata proves a NodeCreatedPayload carrying
// gpsLatitude/gpsLongitude (#229) lands in node_metadata under
// source="exiftool" with exactly the key format
// internal/pipeline/commit.go's exifMetadata would have written for a
// scanned node -- Composite:GPSLatitude/Composite:GPSLongitude -- so
// downstream readers like httpapi's loadTagSet (which filters strictly on
// source=="exiftool") see an agent-ingested node's GPS point the same way
// they'd see a scanned one.
func TestDrainer_NodeCreated_GPSMetadata(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	filePath := filepath.Join(env.staging, "DJI_0001.MP4")
	lat := 30.335120
	lon := -81.655480
	payload := agent.NodeCreatedPayload{
		NodeUUID:     nodeUUID,
		FilePath:     filePath,
		FileName:     "DJI_0001.MP4",
		FileExt:      ".MP4",
		MtimeUnix:    time.Now().Unix(),
		GPSLatitude:  &lat,
		GPSLongitude: &lon,
	}

	enqueueEvent(t, env.db, agent.EventNodeCreated, payload)

	stats, err := drainer.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	var node sqlcgen.MediaNode
	var rows []sqlcgen.NodeMetadatum
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		rows, err = q.ListNodeMetadata(ctx, node.ID)
		return err
	})
	require.NoError(t, err)

	got := make(map[string]string, len(rows))
	for _, r := range rows {
		require.Equal(t, "exiftool", r.Source, "GPS rows must be written under source=exiftool to match a normal scan's exifMetadata convention")
		got[r.Key] = r.Value
	}
	require.Equal(t, "30.33512", got["Composite:GPSLatitude"])
	require.Equal(t, "-81.65548", got["Composite:GPSLongitude"])
}

// TestDrainer_NodeCreated_NoGPS_WritesNoMetadata proves a payload with no
// GPS fields set (the common case: most agent-ingested files aren't
// geotagged) writes zero node_metadata rows -- writeGPSMetadata must not
// write empty/placeholder rows when the payload simply omits GPS.
func TestDrainer_NodeCreated_NoGPS_WritesNoMetadata(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default())
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	filePath := filepath.Join(env.staging, "raw_002.arw")
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID,
		FilePath: filePath,
	})

	stats, err := drainer.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	var node sqlcgen.MediaNode
	var rows []sqlcgen.NodeMetadatum
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		rows, err = q.ListNodeMetadata(ctx, node.ID)
		return err
	})
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestDrainer_EdgeAttached(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	srcUUID := uuid.New().String()
	tgtUUID := uuid.New().String()

	// Enqueue parent and child nodes
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: srcUUID, FilePath: filepath.Join(env.staging, "parent.raw"),
	})
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: tgtUUID, FilePath: filepath.Join(env.staging, "child.jpg"),
	})

	// Enqueue edge
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID:   srcUUID,
		TargetNodeUUID:   tgtUUID,
		RelationshipType: "DERIVED_FROM",
		Confidence:       0.95,
		Tier:             2,
		Resolver:         "xmp",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Verify edge exists
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		src, err := q.GetMediaNodeByUUID(ctx, srcUUID)
		if err != nil {
			return err
		}
		edges, err := q.ListEdgesBySource(ctx, src.ID)
		if err != nil {
			return err
		}
		require.Len(t, edges, 1)
		require.Equal(t, "DERIVED_FROM", edges[0].RelationshipType)
		require.Equal(t, 0.95, edges[0].Confidence)
		require.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)

		tgt, err := q.GetMediaNodeByUUID(ctx, tgtUUID)
		if err != nil {
			return err
		}
		require.Equal(t, "LINKED", tgt.GraphStatus)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_EdgeAttached_ConfidenceGatesReviewState(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	makeNodes := func() (string, string) {
		src, tgt := uuid.New().String(), uuid.New().String()
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: src, FilePath: filepath.Join(env.staging, src+".raw"),
		})
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: tgt, FilePath: filepath.Join(env.staging, tgt+".jpg"),
		})
		return src, tgt
	}

	// Tier 2 at 0.80: below the 0.90 Tier 1/2 auto-accept threshold -> NEEDS_REVIEW, not AUTO_ACCEPTED.
	srcA, tgtA := makeNodes()
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: srcA, TargetNodeUUID: tgtA, RelationshipType: "DERIVED_FROM",
		Confidence: 0.80, Tier: 2,
	})

	// Same tier at 0.95 -> AUTO_ACCEPTED.
	srcB, tgtB := makeNodes()
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: srcB, TargetNodeUUID: tgtB, RelationshipType: "DERIVED_FROM",
		Confidence: 0.95, Tier: 2,
	})

	// Omitted confidence -> FAILED, not a free 1.0 auto-accept.
	srcC, tgtC := makeNodes()
	noConfEvent := enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: srcC, TargetNodeUUID: tgtC, RelationshipType: "DERIVED_FROM",
	})

	// Agent asserting a human review decision -> FAILED, naming the field.
	srcD, tgtD := makeNodes()
	humanStateEvent := enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: srcD, TargetNodeUUID: tgtD, RelationshipType: "DERIVED_FROM",
		Confidence: 0.95, Tier: 1, ReviewState: "CONFIRMED",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 10, stats.Processed) // 8 node creates + 2 successful edges
	require.Equal(t, 2, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		srcNodeA, err := q.GetMediaNodeByUUID(ctx, srcA)
		require.NoError(t, err)
		edgesA, err := q.ListEdgesBySource(ctx, srcNodeA.ID)
		require.NoError(t, err)
		require.Len(t, edgesA, 1)
		require.Equal(t, "NEEDS_REVIEW", edgesA[0].ReviewState)

		srcNodeB, err := q.GetMediaNodeByUUID(ctx, srcB)
		require.NoError(t, err)
		edgesB, err := q.ListEdgesBySource(ctx, srcNodeB.ID)
		require.NoError(t, err)
		require.Len(t, edgesB, 1)
		require.Equal(t, "AUTO_ACCEPTED", edgesB[0].ReviewState)

		evC, err := q.GetAgentEventByUUID(ctx, noConfEvent.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "FAILED", evC.Status)
		require.True(t, evC.ErrorLog.Valid)
		require.Contains(t, evC.ErrorLog.String, "confidence")

		evD, err := q.GetAgentEventByUUID(ctx, humanStateEvent.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "FAILED", evD.Status)
		require.True(t, evD.ErrorLog.Valid)
		require.Contains(t, evD.ErrorLog.String, "reviewState")
		return nil
	})
	require.NoError(t, err)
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
		ev, err := q.GetAgentEventByUUID(ctx, badEvent.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "malformed")

		// Verify good event was processed
		evGood, err := q.GetAgentEventByUUID(ctx, goodEvent.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, tier3Event.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, moveEvent.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, rebaseEvent.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, moveEvent.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, rebaseEvent.EventUuid)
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

func TestDrainer_EdgeAttached_SelfLoopFails(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "self.raw"),
	})
	// Attach self-loop edge (source == target). WouldCreateCycle catches
	// this before CreateMediaEdge is ever called -- a node is trivially its
	// own descendant in the recursive CTE's anchor row -- so this exercises
	// the cycle guard, not the schema's separate source<>target CHECK.
	selfLoopEvent := enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID:   nodeUUID,
		TargetNodeUUID:   nodeUUID,
		RelationshipType: "DERIVED_FROM",
		Confidence:       0.95,
		Tier:             1,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 1, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUID(ctx, selfLoopEvent.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "cycle")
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
		ev, err := q.GetAgentEventByUUID(ctx, event.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, event.EventUuid)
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
		ev, err := q.GetAgentEventByUUID(ctx, event.EventUuid)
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
			ev, err := q.GetAgentEventByUUID(ctx, evUUID)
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

func TestDrainer_EdgeAttached_MultiHopCycleRefused(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	a, b, c, d := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	for _, u := range []string{a, b, c, d} {
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: u, FilePath: filepath.Join(env.staging, u+".raw"),
		})
	}
	// A -> B -> C, both legitimate.
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: a, TargetNodeUUID: b, RelationshipType: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
	})
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: b, TargetNodeUUID: c, RelationshipType: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
	})
	// C -> A would close the cycle A->B->C->A -- must be refused.
	cycleEvent := enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: c, TargetNodeUUID: a, RelationshipType: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
	})
	// Positive control in the same fixture: A -> D is unrelated to the
	// cycle and must still succeed. Without this, a fully-inverted
	// parent/child mapping in the cycle check would also make this test
	// pass (every edge refused), masking the bug.
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: a, TargetNodeUUID: d, RelationshipType: "DERIVED_FROM", Confidence: 0.95, Tier: 1,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 7, stats.Processed) // 4 node creates + A->B, B->C, A->D
	require.Equal(t, 1, stats.Failed)    // C->A

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.GetAgentEventByUUID(ctx, cycleEvent.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "cycle")

		nodeC, err := q.GetMediaNodeByUUID(ctx, c)
		require.NoError(t, err)
		edgesFromC, err := q.ListEdgesBySource(ctx, nodeC.ID)
		require.NoError(t, err)
		require.Empty(t, edgesFromC, "the refused C->A edge must not have been created")

		nodeA, err := q.GetMediaNodeByUUID(ctx, a)
		require.NoError(t, err)
		edgesFromA, err := q.ListEdgesBySource(ctx, nodeA.ID)
		require.NoError(t, err)
		require.Len(t, edgesFromA, 2, "A->B and A->D (the positive control) must both have succeeded")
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
			ev, err := q.GetAgentEventByUUID(ctx, evUUID)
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

// TestDrainer_WithEngineResolvesAgentCreatedNode is issue #166's third
// acceptance criterion: an agent-created node must not sit graph_status
// UNLINKED forever. FilenameStemResolver (a real, already-shipped Tier-2
// resolver) is enough to prove the hook actually runs: two nodes sharing a
// filename stem produce a NEEDS_REVIEW candidate at base confidence 0.60,
// below the 0.90 auto-accept threshold, so the resulting graph_status is
// deterministic without needing to control capture time/camera/directory
// boosts.
func TestDrainer_WithEngineResolvesAgentCreatedNode(t *testing.T) {
	env := setupTestDB(t)
	engine := graph.NewEngine(env.db, nil, graph.FilenameStemResolver{})
	drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithEngine(engine))
	ctx := context.Background()

	parentUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: parentUUID, FilePath: filepath.Join(env.staging, "IMG_0001.raw"),
		FilenameStem: strPtr("IMG_0001"),
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	childUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: childUUID, FilePath: filepath.Join(env.exports, "IMG_0001.jpg"),
		FilenameStem: strPtr("IMG_0001"),
	})
	stats, err = drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		child, err := q.GetMediaNodeByUUID(ctx, childUUID)
		require.NoError(t, err)
		require.Equal(t, "NEEDS_REVIEW", child.GraphStatus, "the FilenameStemResolver candidate must have been resolved and committed, not left UNLINKED")

		parent, err := q.GetMediaNodeByUUID(ctx, parentUUID)
		require.NoError(t, err)
		edges, err := q.ListEdgesBySource(ctx, parent.ID)
		require.NoError(t, err)
		require.Len(t, edges, 1)
		require.Equal(t, "filename_stem", edges[0].Resolver)
		require.Equal(t, child.ID, edges[0].TargetNodeID)
		return nil
	})
	require.NoError(t, err)
}

// TestDrainer_WithoutEngineLeavesNodeUnlinked is the regression check for
// the above: a Drainer built without WithEngine (every pre-existing
// NewDrainer call site, including every other test in this file) must
// behave exactly as before -- no resolution attempted, node stays UNLINKED.
func TestDrainer_WithoutEngineLeavesNodeUnlinked(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	uuidA := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuidA, FilePath: filepath.Join(env.staging, "IMG_0002.raw"),
		FilenameStem: strPtr("IMG_0002"),
	})
	uuidB := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuidB, FilePath: filepath.Join(env.exports, "IMG_0002.jpg"),
		FilenameStem: strPtr("IMG_0002"),
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stats.Processed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, uuidB)
		require.NoError(t, err)
		require.Equal(t, "UNLINKED", node.GraphStatus)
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
		got, err := q.GetAgentEventByUUID(context.Background(), ev.EventUuid)
		require.NoError(t, err)
		require.Equal(t, "PROCESSED", got.Status)
		return nil
	})
	require.NoError(t, err)
}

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

func strPtr(s string) *string { return &s }

func TestDrainer_NodeCreated_ContentDedup_SkipsDuplicateHash(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)

	hash := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	uuid1 := "018d3b2f-7630-7e50-9844-3d96e9592471"
	uuid2 := "018d3b2f-7630-7e50-9844-3d96e9592472"

	file1 := filepath.Join(env.staging, "file1.jpg")
	file2 := filepath.Join(env.staging, "file2.jpg")
	require.NoError(t, os.WriteFile(file1, []byte("hello"), 0o644))
	require.NoError(t, os.WriteFile(file2, []byte("hello"), 0o644))

	// First event: should insert node1
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid1,
		FilePath: file1,
		FullHash: &hash,
	})

	stats1, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats1.Processed)

	// Second event with same full_hash but different UUID and path: should be skipped
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid2,
		FilePath: file2,
		FullHash: &hash,
	})

	stats2, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats2.Processed)

	// Verify node1 exists and node2 was not created
	var node1 sqlcgen.MediaNode
	var err1, err2 error
	_ = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		node1, err1 = q.GetMediaNodeByUUID(context.Background(), uuid1)
		_, err2 = q.GetMediaNodeByUUID(context.Background(), uuid2)
		return nil
	})
	require.NoError(t, err1)
	require.Equal(t, uuid1, node1.NodeUuid)
	require.ErrorIs(t, err2, sql.ErrNoRows)
}

func TestDrainer_NodeCreated_ContentDedup_AllowsReingestAfterArchive(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)

	hash := "a1b2c3d4e5f60123456789abcdef0123456789abcdef0123456789abcdef0123"
	uuid1 := "018d3b2f-7630-7e50-9844-3d96e9592481"
	uuid2 := "018d3b2f-7630-7e50-9844-3d96e9592482"

	file1 := filepath.Join(env.staging, "reingest1.jpg")
	file2 := filepath.Join(env.staging, "reingest2.jpg")
	require.NoError(t, os.WriteFile(file1, []byte("data"), 0o644))
	require.NoError(t, os.WriteFile(file2, []byte("data"), 0o644))

	// Insert node1 and drain it
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid1,
		FilePath: file1,
		FullHash: &hash,
	})
	stats1, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats1.Processed)

	// Archive node1
	err = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(context.Background(), uuid1)
		if err != nil {
			return err
		}
		return q.ArchiveMediaNode(context.Background(), n.ID)
	})
	require.NoError(t, err)

	// Re-ingest with same full_hash: should create node2
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid2,
		FilePath: file2,
		FullHash: &hash,
	})
	stats2, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats2.Processed)

	// Both should exist, node1 ARCHIVED, node2 ACTIVE
	_ = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n1, err1 := q.GetMediaNodeByUUID(context.Background(), uuid1)
		require.NoError(t, err1)
		require.Equal(t, "ARCHIVED", n1.LifecycleState)

		n2, err2 := q.GetMediaNodeByUUID(context.Background(), uuid2)
		require.NoError(t, err2)
		require.Equal(t, "ACTIVE", n2.LifecycleState)
		return nil
	})
}

func TestDrainer_NodeCreated_ContentDedup_AllowsReingestAfterMissing(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)

	hash := "b1b2c3d4e5f60123456789abcdef0123456789abcdef0123456789abcdef0123"
	uuid1 := "018d3b2f-7630-7e50-9844-3d96e9592491"
	uuid2 := "018d3b2f-7630-7e50-9844-3d96e9592492"

	file1 := filepath.Join(env.staging, "missing1.jpg")
	file2 := filepath.Join(env.staging, "missing2.jpg")
	require.NoError(t, os.WriteFile(file1, []byte("data"), 0o644))
	require.NoError(t, os.WriteFile(file2, []byte("data"), 0o644))

	// Insert node1 and drain it
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid1,
		FilePath: file1,
		FullHash: &hash,
	})
	stats1, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats1.Processed)

	// Mark node1 as MISSING (e.g. file vanished from storage)
	err = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(context.Background(), uuid1)
		if err != nil {
			return err
		}
		return q.MarkNodeMissing(context.Background(), n.ID)
	})
	require.NoError(t, err)

	// Re-ingest with same full_hash: should create node2 rather than deduping against MISSING node
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: uuid2,
		FilePath: file2,
		FullHash: &hash,
	})
	stats2, err := drainer.ProcessPending(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, stats2.Processed)

	// Both should exist, node1 MISSING, node2 ACTIVE
	_ = env.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n1, err1 := q.GetMediaNodeByUUID(context.Background(), uuid1)
		require.NoError(t, err1)
		require.Equal(t, "MISSING", n1.LifecycleState)

		n2, err2 := q.GetMediaNodeByUUID(context.Background(), uuid2)
		require.NoError(t, err2)
		require.Equal(t, "ACTIVE", n2.LifecycleState)
		return nil
	})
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
			processed, err := env.db.Reader.GetAgentEventByUUID(ctx, ev.EventUuid)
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

// --- Virtual Node Created tests ---

func TestDrainer_VirtualNodeCreated_BasicFlow(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	virtualUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    virtualUUID,
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
		ProjectType: "resolve_project",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, virtualUUID)
		require.NoError(t, err)
		require.Equal(t, "/virtual/resolve/My%20Documentary", node.FilePath)
		require.Equal(t, "Resolve: My Documentary", node.FileName)
		require.Equal(t, env.locIDVirtual, node.StorageLocationID)
		require.Equal(t, "INDEXED_SHALLOW", node.IndexingStatus)
		require.Equal(t, "UNLINKED", node.GraphStatus)
		require.Equal(t, "ACTIVE", node.LifecycleState)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_VirtualNodeCreated_Idempotent(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	virtualUUID := uuid.New().String()
	payload := agent.VirtualNodeCreated{
		NodeUUID:    virtualUUID,
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
		ProjectType: "resolve_project",
	}

	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, payload)
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Enqueue same event again - should be a no-op.
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, payload)
	stats, err = drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_EdgeAttached(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Create a real media node.
	mediaUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: mediaUUID,
		FilePath: filepath.Join(env.staging, "scene1.mov"),
	})

	// Create the virtual project node.
	virtualUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    virtualUUID,
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
		ProjectType: "resolve_project",
	})

	// Attach an edge from the media node to the virtual project node.
	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID:   mediaUUID,
		TargetNodeUUID:   virtualUUID,
		RelationshipType: "PROJECT_SIDECAR",
		Confidence:       1.00,
		Tier:             1,
		Resolver:         "resolve_project_db",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		mediaNode, err := q.GetMediaNodeByUUID(ctx, mediaUUID)
		require.NoError(t, err)
		virtualNode, err := q.GetMediaNodeByUUID(ctx, virtualUUID)
		require.NoError(t, err)

		edges, err := q.ListEdgesByTarget(ctx, virtualNode.ID)
		require.NoError(t, err)
		require.Len(t, edges, 1)
		require.Equal(t, mediaNode.ID, edges[0].SourceNodeID)
		require.Equal(t, virtualNode.ID, edges[0].TargetNodeID)
		require.Equal(t, "PROJECT_SIDECAR", edges[0].RelationshipType)
		return nil
	})
	require.NoError(t, err)
}

func TestDrainer_VirtualNodeCreated_MissingFilePath(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	virtualUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    virtualUUID,
		FilePath:    "",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Processed)
	require.Equal(t, 1, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_MissingNodeUUID(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    "",
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Processed)
	require.Equal(t, 1, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_NonVirtualPath(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// A path that resolves to a physical storage location, not a virtual one.
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    filepath.Join(env.staging, "fake.mov"),
		DisplayName: "Fake",
		ProjectType: "resolve_project",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Processed)
	require.Equal(t, 1, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_InvalidProjectType(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Unknown projectType is logged as a warning but the node is still
	// created — the value is metadata-only and shouldn't force version lockstep.
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
		ProjectType: "unknown_project_type",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_EmptyProjectType(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// Empty ProjectType is allowed (backward compat).
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
		ProjectType: "",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_PersistsEvidenceJSON(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	evidence := json.RawMessage(`{"timelineNames":"Master, YouTube","clipCount":5}`)
	nodeUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:     nodeUUID,
		FilePath:     "/virtual/resolve/My%20Documentary",
		DisplayName:  "Resolve: My Documentary",
		ProjectType:  "resolve_project",
		EvidenceJSON: evidence,
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Verify evidence was persisted with source derived from projectType.
	// Use InTx with sqlcgen queries to read through the writer pool.
	var source, key, value string
	err = env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		metas, err := q.ListNodeMetadata(ctx, node.ID)
		if err != nil {
			return err
		}
		if len(metas) == 0 {
			t.Errorf("no metadata found for node %d (uuid=%s)", node.ID, nodeUUID)
			return nil
		}
		source = metas[0].Source
		key = metas[0].Key
		value = metas[0].Value
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "resolve_project_evidence", source)
	require.Equal(t, "evidence_json", key)
	require.Contains(t, value, "timelineNames")
}

func TestDrainer_VirtualNodeCreated_DuplicateFilePath_Idempotent(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// First event creates the node — agent-test sends its own scoped path.
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/agent-test/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Second event with same filePath but different nodeUUID —
	// same agent, so it should be an idempotent reuse.
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/agent-test/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err = drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)
}

func TestDrainer_VirtualNodeCreated_DuplicateFilePath_CrossAgent(t *testing.T) {
	// Cross-agent collision cannot be reproduced end-to-end through the
	// event queue because file_path has a global UNIQUE constraint, and
	// enqueueEvent hardcodes the agentID. The collision handler's
	// classification logic is unit-tested via TestExtractPathAgentSegment
	// and the live reuse paths via the Idempotent and LegacyUnscoped tests.
	t.Skip("covered by TestExtractPathAgentSegment; see Idempotent and LegacyUnscoped for end-to-end reuse paths")
}

func TestDrainer_VirtualNodeCreated_DuplicateFilePath_LegacyUnscoped(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	// First event creates a node at a legacy unscoped path
	// (no <agentID> segment).
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)

	// Same event replayed — path has no agent segment, so collision
	// is treated as same-agent reuse (not ErrCrossAgentCollision).
	enqueueEvent(t, env.db, agent.EventVirtualNodeCreated, agent.VirtualNodeCreated{
		NodeUUID:    uuid.New().String(),
		FilePath:    "/virtual/resolve/My%20Documentary",
		DisplayName: "Resolve: My Documentary",
	})

	stats, err = drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)
}

func TestDrainer_AgentNodeLinkedWhenMasterScannedLater(t *testing.T) {
	env := setupTestDB(t)
	engine := graph.NewEngine(env.db, nil, graph.FilenameStemResolver{})
	drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithEngine(engine))
	ctx := context.Background()

	// 1. Agent creates an export node before the master exists in the catalog.
	childUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID:     childUUID,
		FilePath:     filepath.Join(env.exports, "IMG_0099.jpg"),
		FilenameStem: strPtr("img_0099"),
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)

	childBefore, err := env.db.Reader.GetMediaNodeByUUID(ctx, childUUID)
	require.NoError(t, err)
	require.Equal(t, "UNLINKED", childBefore.GraphStatus)

	// 2. Later, the master arrives via a scan on the archive location.
	masterPath := filepath.Join(env.archive, "IMG_0099.cr2")
	require.NoError(t, os.WriteFile(masterPath, []byte("raw master bytes"), 0o644))

	pool := workers.New[string](2, 16)
	poolCtx, cancelPool := context.WithCancel(ctx)
	t.Cleanup(cancelPool)
	pool.Run(poolCtx)

	jobID, err := pipeline.RunScan(ctx, pipeline.ScanDeps{
		DB:             env.db,
		Guard:          env.guard,
		Prober:         probe.New(),
		Pool:           pool,
		Engine:         engine,
		FullHashPolicy: "never",
	}, storage.Location{
		ID:       env.locID3,
		Name:     "archive",
		RootPath: env.archive,
		Tier:     "TIER3_MASTER_ARCHIVE",
		ReadOnly: true,
	})
	require.NoError(t, err)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := env.db.Reader.GetScanJob(ctx, jobID)
		require.NoError(t, err)
		if job.State == "COMPLETED" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	childAfter, err := env.db.Reader.GetMediaNodeByUUID(ctx, childUUID)
	require.NoError(t, err)
	require.NotEqual(t, "UNLINKED", childAfter.GraphStatus)

	master, err := env.db.Reader.GetLiveNodeByPath(ctx, masterPath)
	require.NoError(t, err)
	edges, err := env.db.Reader.ListEdgesByTarget(ctx, childAfter.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	require.Equal(t, master.ID, edges[0].SourceNodeID)
	require.Equal(t, "filename_stem", edges[0].Resolver)
}

func TestDrainer_ReverseResolutionOnMasterCreated(t *testing.T) {
	env := setupTestDB(t)
	engine := graph.NewEngine(env.db, nil, graph.FilenameStemResolver{})
	drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithEngine(engine))
	ctx := context.Background()

	// Child created first -> UNLINKED.
	childUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID:     childUUID,
		FilePath:     filepath.Join(env.exports, "IMG_0100.jpg"),
		FilenameStem: strPtr("img_0100"),
	})
	_, err := drainer.DrainAll(ctx)
	require.NoError(t, err)

	childBefore, err := env.db.Reader.GetMediaNodeByUUID(ctx, childUUID)
	require.NoError(t, err)
	require.Equal(t, "UNLINKED", childBefore.GraphStatus)

	// Master arrives via agent -> ResolveDependents links the child.
	masterUUID := uuid.New().String()
	enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID:     masterUUID,
		FilePath:     filepath.Join(env.staging, "IMG_0100.cr2"),
		FilenameStem: strPtr("img_0100"),
	})
	_, err = drainer.DrainAll(ctx)
	require.NoError(t, err)

	childAfter, err := env.db.Reader.GetMediaNodeByUUID(ctx, childUUID)
	require.NoError(t, err)
	require.NotEqual(t, "UNLINKED", childAfter.GraphStatus)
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

func TestDrainer_ContentDedup_MatchesAPreRewriteHash(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	hash := strings.Repeat("a", 64)
	uuid1 := "018d3b2f-7630-7e50-9844-3d96e9592481"
	file1 := filepath.Join(env.staging, "file1.jpg")
	require.NoError(t, os.WriteFile(file1, []byte("hello"), 0o644))

	process := func(eventType string, payload any) {
		t.Helper()
		enqueueEvent(t, env.db, eventType, payload)
		stats, err := drainer.ProcessPending(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, 1, stats.Processed)
	}
	process(agent.EventNodeCreated, agent.NodeCreatedPayload{NodeUUID: uuid1, FilePath: file1, FullHash: &hash})

	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, uuid1)
		if err != nil {
			return err
		}
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: node.ID, SizeBytes: 6, MtimeUnix: node.MtimeUnix + 1,
		})
	}))

	created := "018d3b2f-7630-7e50-9844-3d96e9592482"
	process(agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: created, FilePath: filepath.Join(env.staging, "file2.jpg"), FullHash: &hash,
	})
	rebased := "018d3b2f-7630-7e50-9844-3d96e9592483"
	process(agent.EventPathRebased, agent.PathRebasedPayload{
		NodeUUID: rebased, TargetFilePath: filepath.Join(env.staging, "file3.jpg"), FullHash: &hash,
	})

	for _, alias := range []string{created, rebased} {
		node, aliased, err := agent.LookupNodeByUUID(ctx, env.db.Reader, "agent-test", alias)
		if errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s: no node and no alias", alias)
		}
		require.NoError(t, err)
		assert.True(t, aliased, alias)
		assert.Equal(t, uuid1, node.NodeUuid, alias)
	}
}

// A device payload carries no camera make: only a user entry (any make) renames
// its model, the file's own value is kept in internal:camera_model_raw, and a
// model nothing maps stores no raw row.
func TestDrainer_NodeCreated_CameraName(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, slog.Default(), agent.WithCameraNames(func() *cameramodel.Names {
		return cameramodel.New([]config.CameraName{{Camera: "X100V", Name: "Fuji X100V"}})
	}))
	ctx := context.Background()

	create := func(name, model string) string {
		nodeUUID := uuid.New().String()
		cm := model
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, name), FileName: name, FileExt: ".JPG",
			MtimeUnix: time.Now().Unix(), CameraModel: &cm,
		})
		return nodeUUID
	}
	renamed, unmapped, dji := create("a.JPG", " X100V "), create("b.JPG", "Canon EOS R5"), create("c.DNG", "PP-101")
	stats, err := drainer.ProcessPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 3, stats.Processed)

	check := func(nodeUUID, wantModel, wantRaw string) {
		t.Helper()
		node, err := env.db.Reader.GetMediaNodeByUUID(ctx, nodeUUID)
		require.NoError(t, err)
		require.Equal(t, wantModel, node.CameraModel.String)
		rows, err := env.db.Reader.ListNodeMetadata(ctx, node.ID)
		require.NoError(t, err)
		raw := ""
		for _, r := range rows {
			if r.Source == "internal" && r.Key == cameramodel.RawKey {
				raw = r.Value
			}
		}
		require.Equal(t, wantRaw, raw)
	}
	check(renamed, "Fuji X100V", "X100V")
	check(unmapped, "Canon EOS R5", "")
	check(dji, "PP-101", "") // no make on the payload, so no built-in DJI default
}
