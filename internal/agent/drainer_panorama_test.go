package agent_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
)

// An agent edge onto a stitched panorama is an anchor: the drainer resolves
// the panorama again after the commit, so graph.PanoramaFramesResolver
// proposes the other source frames without a rescan.
func TestDrainer_EdgeAttachedToPanoramaProposesFrames(t *testing.T) {
	env := setupTestDB(t)
	engine := graph.NewEngine(env.db, nil, graph.PanoramaFramesResolver{})
	drainer := agent.NewDrainer(env.db, env.guard, nil, agent.WithEngine(engine))
	ctx := context.Background()

	names := []string{"DJI_0007_D.JPG", "DJI_0008_D.JPG", "DJI_0009_D.JPG", "DJI_0008_D_PANORAMA.tiff"}
	uuids := make([]string, len(names))
	for i, n := range names {
		uuids[i] = uuid.New().String()
		enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
			NodeUUID: uuids[i], FilePath: filepath.Join(env.staging, n),
		})
	}
	_, err := drainer.DrainAll(ctx)
	require.NoError(t, err)

	// Same camera, a few seconds apart (the capture time and serial come from
	// the file's metadata in production).
	const base = 1_787_000_000
	for i, off := range []int64{-4, 0, 4, 0} {
		_, err := env.db.ExecInTx(ctx,
			`UPDATE media_nodes SET camera_serial = 'SN1', captured_at_unix = ? WHERE node_uuid = ?`, base+off, uuids[i])
		require.NoError(t, err)
	}

	enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
		SourceNodeUUID: uuids[1], TargetNodeUUID: uuids[3],
		RelationshipType: "DERIVED_FROM", Confidence: 0.9, Tier: 2, Resolver: "luminar_catalog",
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)

	pano, err := env.db.Reader.GetMediaNodeByUUID(ctx, uuids[3])
	require.NoError(t, err)
	edges, err := env.db.Reader.ListEdgesByTarget(ctx, pano.ID)
	require.NoError(t, err)
	got := map[string]sqlcgen.MediaEdge{}
	for _, e := range edges {
		src, err := env.db.Reader.GetMediaNodeByID(ctx, e.SourceNodeID)
		require.NoError(t, err)
		got[src.FileName] = e
	}
	require.Len(t, got, 3)
	for _, name := range []string{"DJI_0007_D.JPG", "DJI_0009_D.JPG"} {
		e, ok := got[name]
		require.True(t, ok, name)
		require.Equal(t, "panorama_frames", e.Resolver)
		require.Equal(t, "NEEDS_REVIEW", e.ReviewState)
		require.Equal(t, 0.80, e.Confidence)
	}
}
