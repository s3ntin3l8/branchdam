package pipeline

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A video indexed by an earlier scan than the RAW it was shot with, under
// another name, is linked when the RAW arrives. The RAW sits in a second
// location, so its scan never touches the video.
func TestRunScanLinksHeuristicChildIndexedBeforeItsParent(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	rawRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var rawLoc sqlcgen.StorageLocation
	require.NoError(t, f.database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		rawLoc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "raw-" + t.Name(), RootPath: rawRoot, Tier: "TIER2_EXPORTS",
		})
		return err
	}))
	shot := func(path string) {
		writeFile(t, path, fmt.Sprintf(
			"EXIF:SerialNumber=OSMO-1\nEXIF:Model=DJI Pocket 3\nEXIF:DateTimeOriginal=2026:08:16 12:00:00\nFile:Comment=%s\n", path))
	}
	video := filepath.Join(f.root, "VID_9000.MP4")
	raw := filepath.Join(rawRoot, "IMG_0001.DNG")

	shot(video)
	f.scan()
	child := mustGetLiveNode(t, f.database, video)
	edges, err := f.database.Reader.ListEdgesByTarget(context.Background(), child.ID)
	require.NoError(t, err)
	require.Empty(t, edges)

	shot(raw)
	rawDeps := scanTestDeps(t, f.database, rawRoot, rawLoc.ID)
	rawDeps.Engine = f.deps.Engine
	id, err := RunScan(context.Background(), rawDeps,
		storage.Location{ID: rawLoc.ID, Name: rawLoc.Name, RootPath: rawRoot, Tier: rawLoc.Tier})
	require.NoError(t, err)
	require.Equal(t, "COMPLETED", waitJobDone(t, f.database, id).State)

	edges, err = f.database.Reader.ListEdgesByTarget(context.Background(), child.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	assert.Equal(t, "heuristic_spatial_temporal", edges[0].Resolver)
	assert.Equal(t, mustGetLiveNode(t, f.database, raw).ID, edges[0].SourceNodeID)
}
