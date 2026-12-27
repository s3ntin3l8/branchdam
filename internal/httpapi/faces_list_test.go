package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

type faceListOut struct {
	Clusters            []faceClusterDTO `json:"clusters"`
	BelowMinAppearances int64            `json:"belowMinAppearances"`
	Total               int64            `json:"total"`
}

// TestFaceClustersPaging: total ignores limit and offset, paging lists each
// person exactly once, and includeHidden puts hidden people last.
func TestFaceClustersPaging(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")

	// Person p appears in clips[p] clips. Persons 1-3 are named, and persons
	// 2, 5 and 6 are hidden. Persons 7 and 8 are unnamed and seen once.
	clips := map[int]int{1: 2, 2: 2, 3: 1, 4: 2, 5: 2, 6: 3, 7: 1, 8: 1, 9: 2}
	named := map[int]string{1: "Anna", 2: "Ben", 3: "Cleo"}
	hidden := map[int]bool{2: true, 5: true, 6: true}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "f", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		i := 0
		for p := 1; p <= len(clips); p++ {
			var cluster int64
			for range clips[p] {
				i++
				n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid: fmt.Sprintf("00000000-0000-4000-8000-0000000002%02d", i), StorageLocationID: loc.ID,
					FilePath: fmt.Sprintf("/archive/p%d.mov", i), FileName: fmt.Sprintf("p%d.mov", i), FileExt: "mov",
					IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				})
				if err != nil {
					return err
				}
				_, apps, err := new(faces.Worker).RescanTx(ctx, q, n.ID, []faces.Track{faceTrack(p)}, "buffalo_l", 0.6)
				if err != nil {
					return err
				}
				a, err := q.GetFaceAppearance(ctx, apps[0])
				if err != nil {
					return err
				}
				cluster = a.ClusterID.Int64
			}
			if name := named[p]; name != "" {
				if err := q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{
					ID: cluster, PersonName: sql.NullString{String: name, Valid: true},
				}); err != nil {
					return err
				}
			}
			if hidden[p] {
				if _, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: cluster, Hidden: 1}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	require.NoError(t, err)

	get := func(q url.Values) faceListOut {
		return getJSON[faceListOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?"+q.Encode(), cookie, nil))
	}
	// pages walks the list two at a time and checks total on every page.
	pages := func(filter string, total int) []faceClusterDTO {
		var all []faceClusterDTO
		seen := map[int64]bool{}
		for offset := 0; offset <= total; offset += 2 {
			q, err := url.ParseQuery(filter)
			require.NoError(t, err)
			q.Set("limit", "2")
			q.Set("offset", fmt.Sprint(offset))
			page := get(q)
			assert.Equal(t, int64(total), page.Total, "%s offset %d", filter, offset)
			assert.Len(t, page.Clusters, min(2, total-offset), "%s offset %d", filter, offset)
			for _, c := range page.Clusters {
				assert.False(t, seen[c.ID], "%s lists %d twice", filter, c.ID)
				seen[c.ID] = true
				all = append(all, c)
			}
		}
		assert.Len(t, all, total, filter)
		return all
	}

	pages("", 4)                     // Anna, Cleo, 4, 9
	pages("named=yes", 2)            // Anna, Cleo
	pages("named=no", 2)             // 4, 9
	pages("minAppearances=1", 6)     // plus 7, 8
	pages("hidden=true", 3)          // Ben, 5, 6
	pages("hidden=true&named=no", 2) // 5, 6
	pages("includeHidden=true&named=yes", 3)

	// Six visible people and three hidden.
	all := pages("includeHidden=true&minAppearances=1", 9)
	var gotHidden []bool
	for _, c := range all {
		gotHidden = append(gotHidden, c.Hidden)
	}
	assert.Equal(t, []bool{false, false, false, false, false, false, true, true, true}, gotHidden)
	boundary := get(url.Values{"includeHidden": {"true"}, "limit": {"3"}, "offset": {"3"}})
	require.Len(t, boundary.Clusters, 3)
	assert.False(t, boundary.Clusters[0].Hidden)
	assert.True(t, boundary.Clusters[1].Hidden)
	assert.Equal(t, int64(7), boundary.Total)
	assert.Equal(t, int64(2), boundary.BelowMinAppearances)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/faces/clusters?hidden=true&includeHidden=true", cookie, nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
}
