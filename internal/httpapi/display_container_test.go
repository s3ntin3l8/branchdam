package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// A HEIC without an EXIF orientation is shown and filtered by the one its
// container states; an EXIF orientation is otherwise the only one applied.
func TestListAssetsContainerOrientation(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "irotuser", false, "local")

	// Every file is stored 6000x4000. "" means no such row.
	assets := []struct {
		name, exif, container string
		portrait              bool
	}{
		{"irot", "", "6", true},
		{"zero", "0", "6", true},
		{"both", "6", "6", true},
		{"exifwins", "1", "6", false},
		{"plain", "", "", false},
	}

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "irot", RootPath: "/irot", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, a := range assets {
			file := a.name + ".heic"
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "irot-" + a.name, StorageLocationID: loc.ID, FilePath: "/irot/" + file, FileName: file,
				FileExt: ".heic", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			for _, m := range []sqlcgen.InsertNodeMetadataParams{
				{Source: "exiftool", Key: "width", Value: "6000"},
				{Source: "exiftool", Key: "height", Value: "4000"},
				{Source: "exiftool", Key: "EXIF:Orientation", Value: a.exif},
				{Source: "internal", Key: probe.ContainerOrientationMetadataKey, Value: a.container},
			} {
				if m.Value == "" {
					continue
				}
				m.NodeID = n.ID
				if err := q.InsertNodeMetadata(ctx, m); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	handler := srv.Handler()
	// graphStatus selects the filtered statement.
	for _, filter := range []string{"", "&graphStatus=UNLINKED"} {
		for _, orientation := range []string{"portrait", "landscape"} {
			query := "orientation=" + orientation + filter
			out := getJSON[struct {
				Assets []assetDTO `json:"assets"`
				Total  int        `json:"total"`
			}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, userCookie, nil))
			var got, want []string
			for _, a := range out.Assets {
				got = append(got, a.FileName)
				w, h := 6000, 4000
				if orientation == "portrait" {
					w, h = h, w
				}
				require.Equal(t, [2]int{w, h}, [2]int{a.DisplayWidth, a.DisplayHeight}, "%s %s", query, a.FileName)
			}
			for _, a := range assets {
				if a.portrait == (orientation == "portrait") {
					want = append(want, a.name+".heic")
				}
			}
			require.ElementsMatch(t, want, got, query)
			require.Equal(t, len(want), out.Total, query)
		}
	}
}
