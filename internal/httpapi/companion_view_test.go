package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Runs one fixture through every surface that hides companion files, so a
// surface that drifts from the companion_nodes view's rule fails here. The
// two rules differ on purpose: the asset list and the smart-search ids fold a
// companion only while a parent is live, the map and location facets hide it
// whatever its parent's state.
func TestCompanionRuleAcrossSurfaces(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	ctx := t.Context()

	ids := map[string]int64{}
	names := map[int64]string{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "companion-view", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		place, err := q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{
			Name: "harbour", Lat: 22.3, Lon: 114.2, RadiusM: 100, CreatedByUserID: adminID,
		})
		if err != nil {
			return err
		}
		seq := 0
		for _, f := range [][3]string{
			{"VID.MP4", "mp4", "ACTIVE"},
			{"VID.SRT", "srt", "ACTIVE"},
			{"VID.LRF", "lrf", "ACTIVE"},
			{"VID.xmp", "xmp", "ACTIVE"},
			{"VID.AAC", "aac", "ACTIVE"},
			{"VID_GONE.SRT", "srt", "MISSING"},
			{"ALONE.aac", "aac", "ACTIVE"},
			// .aac derived from a still is not a companion.
			{"STILL.JPG", "jpg", "ACTIVE"},
			{"STILL.aac", "aac", "ACTIVE"},
			// Companions whose parent is trashed.
			{"TRASHED.MP4", "mp4", "TRASHED"},
			{"TRASHED.SRT", "srt", "ACTIVE"},
			{"TRASHED.xmp", "xmp", "ACTIVE"},
			// A live parent on a non-companion edge does not keep it folded.
			{"TRASHED.AAC", "aac", "ACTIVE"},
			// Rejected and inactive edges make no companion.
			{"REJECTED.SRT", "srt", "ACTIVE"},
			{"INACTIVE.SRT", "srt", "ACTIVE"},
		} {
			seq++
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198bbbb-0000-7000-8000-%012d", seq),
				StorageLocationID: loc.ID, FilePath: "/storage/" + f[0], FileName: f[0], FileExt: f[1],
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: f[2],
				CameraMake: sql.NullString{String: "DJI", Valid: true},
			})
			if err != nil {
				return err
			}
			ids[f[0]], names[n.ID] = n.ID, f[0]
			// Far enough apart that each node is its own map point.
			if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: n.ID, Lat: 22.0 + float64(seq)*0.01, Lon: 114.2, Source: "exif", GeocoderVersion: 1,
				CountryCode: "HK", Country: "Hong Kong", City: "Hong Kong",
			}); err != nil {
				return err
			}
			if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: n.ID, PlaceID: place.ID}); err != nil {
				return err
			}
		}
		for _, e := range [][4]string{
			{"VID.MP4", "VID.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"VID.MP4", "VID.LRF", "PROXY_OF", "NEEDS_REVIEW"},
			{"VID.MP4", "VID.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"VID.MP4", "VID.AAC", "DERIVED_FROM", "AUTO_ACCEPTED"},
			{"VID.MP4", "VID_GONE.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"STILL.JPG", "STILL.aac", "DERIVED_FROM", "AUTO_ACCEPTED"},
			{"TRASHED.MP4", "TRASHED.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"TRASHED.MP4", "TRASHED.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"TRASHED.MP4", "TRASHED.AAC", "DERIVED_FROM", "AUTO_ACCEPTED"},
			{"VID.MP4", "TRASHED.AAC", "DUPLICATE_OF", "AUTO_ACCEPTED"},
			{"VID.MP4", "REJECTED.SRT", "PROXY_OF", "NEEDS_REVIEW"},
			{"VID.MP4", "INACTIVE.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
		} {
			resolver := "filename_stem"
			if e[1] == "INACTIVE.SRT" {
				resolver = "resolve_project_db"
			}
			edge, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
				SourceNodeID: ids[e[0]], TargetNodeID: ids[e[1]], RelationshipType: e[2],
				Confidence: 0.9, Tier: 2, Resolver: resolver, EvidenceJson: "{}", ReviewState: e[3],
			})
			if err != nil {
				return err
			}
			switch e[1] {
			case "REJECTED.SRT":
				if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID: edge.ID, ReviewedBy: sql.NullString{String: "admin", Valid: true},
					ReviewSource: sql.NullString{String: "human", Valid: true},
				}); err != nil {
					return err
				}
			case "INACTIVE.SRT":
				// The query only touches resolve_project_db edges.
				if err := q.InactivateResolveEdge(ctx, edge.ID); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	get := func(t *testing.T, path string, out any) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), out))
	}
	nameList := func(nodeIDs []int64) []string {
		out := make([]string, 0, len(nodeIDs))
		for _, id := range nodeIDs {
			out = append(out, names[id])
		}
		return out
	}
	list := func(query string) func(*testing.T, bool) []string {
		return func(t *testing.T, include bool) []string {
			var body struct {
				Assets []assetDTO `json:"assets"`
				Total  int64      `json:"total"`
			}
			get(t, fmt.Sprintf("/api/v1/assets?limit=50&stack=false&includeCompanions=%t%s", include, query), &body)
			out := make([]string, 0, len(body.Assets))
			for _, a := range body.Assets {
				out = append(out, a.FileName)
			}
			assert.Equal(t, int64(len(out)), body.Total, "total")
			return out
		}
	}

	folded := []string{"VID.SRT", "VID.LRF", "VID.xmp", "VID.AAC"}
	// Listed by the asset list without includeCompanions, trashed node aside.
	unfolded := []string{
		"VID.MP4", "VID_GONE.SRT", "ALONE.aac", "STILL.JPG", "STILL.aac",
		"TRASHED.SRT", "TRASHED.xmp", "TRASHED.AAC", "REJECTED.SRT", "INACTIVE.SRT",
	}
	all := append(append([]string{}, unfolded...), folded...)
	// VID_GONE.SRT is MISSING, which the default list includes and which
	// never folds. The map hides orphaned companions too.
	pinned := []string{
		"VID.MP4", "VID_GONE.SRT", "ALONE.aac", "STILL.JPG", "STILL.aac",
		"REJECTED.SRT", "INACTIVE.SRT",
	}

	cases := []struct {
		surface       string
		run           func(*testing.T, bool) []string
		without, with []string
	}{
		{"asset list", list(""), unfolded, all},
		{"asset list filtered", list("&graphStatus=UNLINKED"), unfolded, all},
		{"asset list search", list("&q=VID"), []string{"VID.MP4", "VID_GONE.SRT"},
			append([]string{"VID.MP4", "VID_GONE.SRT"}, folded...)},
		{"smart-search ids", func(t *testing.T, include bool) []string {
			got, err := database.Reader.ListMediaNodeIDsSearch(ctx, sqlcgen.ListMediaNodeIDsSearchParams{IncludeCompanions: include})
			require.NoError(t, err)
			return nameList(got)
		}, unfolded, all},
		{"smart-search ids filtered", func(t *testing.T, include bool) []string {
			got, err := database.Reader.ListMediaNodeIDsFiltered(ctx, sqlcgen.ListMediaNodeIDsFilteredParams{
				IncludeCompanions: include, GraphStatus: sql.NullString{String: `["UNLINKED"]`, Valid: true},
			})
			require.NoError(t, err)
			return nameList(got)
		}, unfolded, all},
		{"map points", func(t *testing.T, include bool) []string {
			var pts []locationPointDTO
			get(t, fmt.Sprintf("/api/v1/locations/points?bbox=114,21,115,23&zoom=18&includeCompanions=%t", include), &pts)
			out := make([]string, 0, len(pts))
			for _, p := range pts {
				require.NotNil(t, p.AssetID, "every point must be a single asset")
				out = append(out, names[*p.AssetID])
			}
			return out
		}, pinned, pinned},
	}
	for _, c := range cases {
		t.Run(c.surface, func(t *testing.T) {
			assert.ElementsMatch(t, c.without, c.run(t, false), "without includeCompanions")
			assert.ElementsMatch(t, c.with, c.run(t, true), "with includeCompanions")
		})
	}

	t.Run("facets", func(t *testing.T) {
		for _, include := range []bool{false, true} {
			var loc ListLocationsOutput
			get(t, fmt.Sprintf("/api/v1/locations?includeCompanions=%t", include), &loc.Body)
			require.Len(t, loc.Body.Countries, 1)
			require.Len(t, loc.Body.Cities, 1)
			require.Len(t, loc.Body.Places, 1)
			assert.Equal(t, int64(len(pinned)), loc.Body.Countries[0].Count)
			assert.Equal(t, int64(len(pinned)), loc.Body.Cities[0].Count)
			assert.Equal(t, int64(len(pinned)), loc.Body.Places[0].Count)

			// Camera facets have no companion rule at all.
			var cam AssetFacetsOutput
			get(t, fmt.Sprintf("/api/v1/assets/facets?includeCompanions=%t", include), &cam.Body)
			assert.Equal(t, []string{"DJI"}, cam.Body.CameraMakes)
		}
	})

	// The companion queries behind orphan flags, trash/restore cascades and
	// version collisions share the rule.
	t.Run("orphaned ids", func(t *testing.T) {
		var all []int64
		for _, id := range ids {
			all = append(all, id)
		}
		raw, err := json.Marshal(all)
		require.NoError(t, err)
		got, err := database.Reader.ListOrphanedCompanionIDs(ctx, string(raw))
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"TRASHED.SRT", "TRASHED.xmp", "TRASHED.AAC"}, nameList(got))
	})
	t.Run("companions of node", func(t *testing.T) {
		got, err := database.Reader.ListCompanionsOfNode(ctx, ids["VID.MP4"])
		require.NoError(t, err)
		out := make([]string, 0, len(got))
		for _, n := range got {
			out = append(out, n.FileName)
		}
		assert.ElementsMatch(t, append([]string{"VID_GONE.SRT"}, folded...), out)
		require.NotEmpty(t, out)
		assert.Equal(t, "VID.AAC", out[len(out)-1], ".aac is processed last")
	})
	t.Run("other live parent", func(t *testing.T) {
		for _, c := range []struct {
			companion, exclude string
			want               bool
		}{
			{"VID.SRT", "VID.MP4", false},
			{"VID.SRT", "STILL.JPG", true},
			{"TRASHED.AAC", "TRASHED.MP4", false},
			{"STILL.aac", "VID.MP4", false},
		} {
			got, err := database.Reader.HasOtherLiveCompanionParent(ctx, sqlcgen.HasOtherLiveCompanionParentParams{
				CompanionID: ids[c.companion], ExcludeParentID: ids[c.exclude],
			})
			require.NoError(t, err)
			assert.Equal(t, c.want, got, "%s excluding %s", c.companion, c.exclude)
		}
	})
	t.Run("companion edges to copy", func(t *testing.T) {
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			edges, err := q.ListCompanionEdgesToCopy(ctx, ids["VID.MP4"])
			if err != nil {
				return err
			}
			got := make([]string, 0, len(edges))
			for _, e := range edges {
				got = append(got, names[e.TargetNodeID])
			}
			// REJECTED edges are carried over, inactive ones are not.
			assert.ElementsMatch(t, append([]string{"VID_GONE.SRT", "REJECTED.SRT"}, folded...), got)
			return nil
		}))
	})
}
