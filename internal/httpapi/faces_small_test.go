package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

// TestFaceClustersHideSmall: hideSmall leaves out only unnamed people whose
// one face is lower than smallFaceHeight, and changes nothing when unset.
func TestFaceClustersHideSmall(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	// Person 1 once and small; 2 once at the limit; 3 twice, both small;
	// 4 once and small but named; 5 once, small and hidden.
	const small = 0.04
	appearances := []struct {
		person int
		height float64
	}{{1, small}, {2, smallFaceHeight}, {3, small}, {3, small}, {4, small}, {5, small}}
	clusters := map[int]int64{}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, ap := range appearances {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("00000000-0000-4000-8000-0000000003%02d", i), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/archive/s%d.mov", i), FileName: fmt.Sprintf("s%d.mov", i), FileExt: "mov",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			track := faceTrack(ap.person)
			track.BestBox = faces.NormBox{X1: 0.1, Y1: 0, X2: 0.2, Y2: ap.height}
			_, apps, err := new(faces.Worker).RescanTx(ctx, q, n.ID, []faces.Track{track}, "buffalo_l", 0.6)
			if err != nil {
				return err
			}
			a, err := q.GetFaceAppearance(ctx, apps[0])
			if err != nil {
				return err
			}
			clusters[ap.person] = a.ClusterID.Int64
		}
		if err := q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{
			ID: clusters[4], PersonName: sql.NullString{String: "Cleo", Valid: true},
		}); err != nil {
			return err
		}
		_, err = q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: clusters[5], Hidden: 1})
		return err
	})
	require.NoError(t, err)

	type out struct {
		Clusters      []faceClusterDTO `json:"clusters"`
		Total         int64            `json:"total"`
		SmallSeenOnce int64            `json:"smallSeenOnce"`
	}
	check := func(query string, smallSeenOnce int64, people ...int) {
		t.Helper()
		got := getJSON[out](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?"+query, cookie, nil))
		var ids, want []int64
		for _, c := range got.Clusters {
			ids = append(ids, c.ID)
		}
		for _, p := range people {
			want = append(want, clusters[p])
		}
		assert.ElementsMatch(t, want, ids, query)
		assert.Equal(t, int64(len(people)), got.Total, query)
		assert.Equal(t, smallSeenOnce, got.SmallSeenOnce, query)
	}

	check("minAppearances=1&hideSmall=true", 1, 2, 3, 4)
	check("minAppearances=1", 1, 1, 2, 3, 4)
	check("minAppearances=1&hideSmall=true&includeHidden=true", 2, 2, 3, 4)
	check("minAppearances=1&hideSmall=true&hidden=true", 1)
	check("minAppearances=1&hideSmall=true&named=yes", 0, 4)
	// The default minAppearances already leaves out everyone seen once.
	check("hideSmall=true", 0, 3, 4)
}
