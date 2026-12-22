package httpapi

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// TestCatalogPickReachesTheCameraJPEG: a pick on the RAW follows an accepted
// CAMERA_PAIR edge to the camera's JPEG, as it did when that edge was a
// FINAL_EXPORT.
func TestCatalogPickReachesTheCameraJPEG(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	var raw, jpg int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "pair", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		seq := 0
		node := func(i int, ext string) int64 {
			if err != nil {
				return 0
			}
			seq++
			var n sqlcgen.MediaNode
			n, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198ffff-0000-7000-8000-%012d", 200+seq), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/A7R0%d.%s", i, ext), FileName: fmt.Sprintf("A7R0%d.%s", i, ext), FileExt: ext,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			return n.ID
		}
		raw, jpg = node(1, "arw"), node(1, "jpg")
		if err != nil {
			return err
		}
		system, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: raw, TargetNodeID: jpg, RelationshipType: "CAMERA_PAIR", Confidence: 0.9, Tier: 2, ReviewState: "AUTO_ACCEPTED", Resolver: "filename_stem", EvidenceJson: "{}"}); err != nil {
			return err
		}
		if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: raw, Tag: "pick", Source: "catalog", CreatedByUserID: system}); err != nil {
			return err
		}
		_, err = tags.RefreshLineageTx(ctx, q)
		return err
	}))
	row, err := database.Reader.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: jpg, Tag: "pick"})
	require.NoError(t, err)
	require.Equal(t, "lineage", row.Source)
	require.Equal(t, raw, row.SourceNodeID.Int64)
}
