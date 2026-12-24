package agent_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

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

		origin, err := q.GetNodeOrigin(ctx, node.ID)
		require.NoError(t, err)
		require.Equal(t, "agent-test", origin.AgentID.String)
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
