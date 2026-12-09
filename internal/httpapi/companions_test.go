package httpapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A DJI clip's .srt (and an .lrf) hangs off its video by a PROXY_OF edge. It
// is a companion: the asset list, its total and the map show the video once.
// An .srt with no live pairing -- no edge, or a REJECTED one -- is an
// ordinary asset and stays listed.
func TestCompanionNodesFoldedIntoTheirVideo(t *testing.T) {
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	ctx := t.Context()

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "companions", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		seq := 0
		mk := func(name, ext, state string) error {
			seq++
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "0198aaaa-0000-7000-8000-00000000000" + string(rune('0'+seq)),
				StorageLocationID: loc.ID, FilePath: "/storage/" + name, FileName: name, FileExt: ext,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: state,
			})
			if err != nil {
				return err
			}
			ids[name] = n.ID
			// Every node is located, so the points route sees each of them.
			_, err = q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: n.ID, Lat: 22.2696 + float64(seq)*0.001, Lon: 114.154, Source: "exif", GeocoderVersion: 1,
				CountryCode: "HK", Country: "Hong Kong", City: "Hong Kong",
			})
			return err
		}
		for _, f := range [][3]string{
			{"DJI_0001.MP4", "mp4", "ACTIVE"}, {"DJI_0001.SRT", "srt", "ACTIVE"}, {"DJI_0001.LRF", "lrf", "ACTIVE"},
			{"DJI_0002.MP4", "mp4", "ACTIVE"}, {"DJI_0002.SRT", "srt", "ACTIVE"}, // pairing rejected
			{"DJI_0003.SRT", "srt", "ACTIVE"},                                     // orphan, no edge
			{"DJI_0004.SRT", "srt", "TRASHED"},                                    // trashed companion of a live video
			{"DJI_0006.SRT", "srt", "MISSING"},                                    // vanished companion: not live, so not folded
			{"DJI_0005.MP4", "mp4", "TRASHED"}, {"DJI_0005.SRT", "srt", "ACTIVE"}, // companion of a trashed video
		} {
			if err := mk(f[0], f[1], f[2]); err != nil {
				return err
			}
		}
		edge := func(src, dst, state string) (int64, error) {
			e, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
				SourceNodeID: ids[src], TargetNodeID: ids[dst], RelationshipType: "PROXY_OF",
				Confidence: 0.9, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: state,
			})
			return e.ID, err
		}
		if _, err := edge("DJI_0001.MP4", "DJI_0001.SRT", "AUTO_ACCEPTED"); err != nil {
			return err
		}
		if _, err := edge("DJI_0001.MP4", "DJI_0001.LRF", "NEEDS_REVIEW"); err != nil {
			return err
		}
		if _, err := edge("DJI_0001.MP4", "DJI_0004.SRT", "AUTO_ACCEPTED"); err != nil {
			return err
		}
		if _, err := edge("DJI_0005.MP4", "DJI_0005.SRT", "AUTO_ACCEPTED"); err != nil {
			return err
		}
		if _, err := edge("DJI_0001.MP4", "DJI_0006.SRT", "AUTO_ACCEPTED"); err != nil {
			return err
		}
		rejected, err := edge("DJI_0002.MP4", "DJI_0002.SRT", "NEEDS_REVIEW")
		if err != nil {
			return err
		}
		_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID: rejected, ReviewedBy: sql.NullString{String: "admin", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))

	get := func(path string, out any) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), out))
	}
	names := func(path string) ([]string, int64) {
		var body struct {
			Assets []struct {
				FileName string `json:"fileName"`
			} `json:"assets"`
			Total int64 `json:"total"`
		}
		get(path, &body)
		var out []string
		for _, a := range body.Assets {
			out = append(out, a.FileName)
		}
		return out, body.Total
	}
	want := []string{"DJI_0001.MP4", "DJI_0002.MP4", "DJI_0002.SRT", "DJI_0003.SRT", "DJI_0006.SRT"}

	// Unfiltered list and its total (CountMediaNodesSearch).
	got, total := names("/api/v1/assets?limit=50")
	assert.ElementsMatch(t, want, got)
	assert.Equal(t, int64(len(want)), total)

	// A structural filter takes the ListMediaNodesFiltered / CountMediaNodesFiltered path.
	got, total = names("/api/v1/assets?limit=50&graphStatus=UNLINKED")
	assert.ElementsMatch(t, want, got)
	assert.Equal(t, int64(len(want)), total)

	// The trash view lists a trashed companion even though its edge is still
	// active, so it can be restored or purged.
	got, total = names("/api/v1/assets?limit=50&lifecycleState=TRASHED")
	assert.ElementsMatch(t, []string{"DJI_0004.SRT", "DJI_0005.MP4"}, got)
	assert.Equal(t, int64(2), total)

	// The MISSING diagnostic view lists the vanished companion too.
	got, _ = names("/api/v1/assets?limit=50&lifecycleState=MISSING")
	assert.Equal(t, []string{"DJI_0006.SRT"}, got)

	// A search must not resurface the folded companions.
	got, total = names("/api/v1/assets?limit=50&q=DJI_0001")
	assert.Equal(t, []string{"DJI_0001.MP4"}, got)
	assert.Equal(t, int64(1), total)

	// Map and facets agree with the list: a companion of a trashed video
	// stays hidden too, and a trashed companion is not a live asset.
	// Map: one pin per listed asset, none for the folded .srt/.lrf.
	var pts []locationPointDTO
	get("/api/v1/locations/points?bbox=114,22,115,23&zoom=18", &pts)
	var pinned int64
	for _, p := range pts {
		pinned += p.Count
	}
	assert.Equal(t, int64(len(want)), pinned)

	var facets ListLocationsOutput
	get("/api/v1/locations", &facets.Body)
	require.Len(t, facets.Body.Countries, 1)
	assert.Equal(t, int64(len(want)), facets.Body.Countries[0].Count)
	require.Len(t, facets.Body.Cities, 1)
	assert.Equal(t, int64(len(want)), facets.Body.Cities[0].Count)
}
