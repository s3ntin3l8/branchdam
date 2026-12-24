package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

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

		evC, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: noConfEvent.EventUuid, AgentID: noConfEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", evC.Status)
		require.True(t, evC.ErrorLog.Valid)
		require.Contains(t, evC.ErrorLog.String, "confidence")

		evD, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: humanStateEvent.EventUuid, AgentID: humanStateEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", evD.Status)
		require.True(t, evD.ErrorLog.Valid)
		require.Contains(t, evD.ErrorLog.String, "reviewState")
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
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: selfLoopEvent.EventUuid, AgentID: selfLoopEvent.AgentID})
		require.NoError(t, err)
		require.Equal(t, "FAILED", ev.Status)
		require.True(t, ev.ErrorLog.Valid)
		require.Contains(t, ev.ErrorLog.String, "cycle")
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
		ev, err := q.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: cycleEvent.EventUuid, AgentID: cycleEvent.AgentID})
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

func strPtr(s string) *string { return &s }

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

// The phone sends its in-camera RAW+JPEG pair as DERIVED_FROM with resolver
// android_camera_pair. The server stores it as CAMERA_PAIR, which prune never
// counts; every other DERIVED_FROM edge keeps its type.
func TestDrainer_EdgeAttached_AndroidCameraPairStoredAsCameraPair(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	attach := func(resolver string) (string, string) {
		src, tgt := uuid.New().String(), uuid.New().String()
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: src, FilePath: filepath.Join(env.staging, src+".dng"),
		})
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: tgt, FilePath: filepath.Join(env.staging, tgt+".jpg"),
		})
		enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
			SourceNodeUUID: src, TargetNodeUUID: tgt, RelationshipType: "DERIVED_FROM",
			Confidence: 1.0, Tier: 1, Resolver: resolver,
		})
		return src, tgt
	}
	pairSrc, _ := attach(graph.AndroidCameraPairResolver)
	otherSrc, _ := attach("xmp")

	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)

	typeOf := func(srcUUID string) string {
		var got string
		require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			src, err := q.GetMediaNodeByUUID(ctx, srcUUID)
			if err != nil {
				return err
			}
			edges, err := q.ListEdgesBySource(ctx, src.ID)
			if err != nil {
				return err
			}
			require.Len(t, edges, 1)
			got = edges[0].RelationshipType
			return nil
		}))
		return got
	}
	require.Equal(t, "CAMERA_PAIR", typeOf(pairSrc))
	require.Equal(t, "DERIVED_FROM", typeOf(otherSrc))
}
