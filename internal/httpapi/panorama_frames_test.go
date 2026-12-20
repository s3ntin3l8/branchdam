package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/graph"
)

// Confirming the edge that anchors a stitched panorama resolves the panorama
// again, which proposes its other source frames for review.
func TestConfirmEdge_PanoramaAnchorProposesFrames(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	e.srv.engine = graph.NewEngine(e.db, nil, graph.PanoramaFramesResolver{})

	f7 := e.seedNode(t, "shoot/DJI_0007_D.JPG")
	f8 := e.seedNode(t, "shoot/DJI_0008_D.JPG")
	f9 := e.seedNode(t, "shoot/DJI_0009_D.JPG")
	pano := e.seedNode(t, "shoot/DJI_0008_D_PANORAMA.tiff")
	for i, n := range []int64{f7.ID, f8.ID, f9.ID, pano.ID} {
		_, err := e.db.ExecInTx(context.Background(),
			`UPDATE media_nodes SET camera_serial = 'SN1', captured_at_unix = ? WHERE id = ?`,
			rawPairBase+[]int64{-4, 0, 4, 0}[i], n)
		require.NoError(t, err)
	}
	e.edge(t, f8.ID, pano.ID, "DERIVED_FROM", "NEEDS_REVIEW")

	sources := func() map[string]string {
		edges, err := e.db.Reader.ListEdgesByTarget(context.Background(), pano.ID)
		require.NoError(t, err)
		out := map[string]string{}
		for _, ed := range edges {
			out[fmt.Sprint(ed.SourceNodeID)] = ed.ReviewState
		}
		return out
	}
	require.Len(t, sources(), 1)

	edges, err := e.db.Reader.ListEdgesByTarget(context.Background(), pano.ID)
	require.NoError(t, err)
	rr := e.post(t, fmt.Sprintf("/api/v1/edges/%d/confirm", edges[0].ID), map[string]any{})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	got := sources()
	assert.Equal(t, map[string]string{
		fmt.Sprint(f8.ID): "CONFIRMED",
		fmt.Sprint(f7.ID): "NEEDS_REVIEW",
		fmt.Sprint(f9.ID): "NEEDS_REVIEW",
	}, got)
}
