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

// Companions (.srt/.lrf via PROXY_OF, .xmp via PROJECT_SIDECAR) are folded out
// of the default asset list while they have at least one live (ACTIVE/HIDDEN)
// parent, and resurface with orphanedCompanion=true when all parents are
// MISSING, TRASHED or ARCHIVED. Map pins and location facets exclude all
// companions regardless of parent liveness.
func TestCompanionNodesFoldedIntoTheirVideo(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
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
				NodeUuid:          fmt.Sprintf("0198aaaa-0000-7000-8000-%012d", seq),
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
			// Folded under ACTIVE parent
			{"DJI_0001.MP4", "mp4", "ACTIVE"}, {"DJI_0001.SRT", "srt", "ACTIVE"}, {"DJI_0001.LRF", "lrf", "ACTIVE"},
			{"IMG_0001.CR3", "cr3", "ACTIVE"}, {"IMG_0001.CR3.xmp", "xmp", "ACTIVE"},
			// Folded under HIDDEN parent
			{"DJI_H001.MP4", "mp4", "HIDDEN"}, {"DJI_H001.SRT", "srt", "ACTIVE"},
			{"IMG_H001.CR3", "cr3", "HIDDEN"}, {"IMG_H001.CR3.xmp", "xmp", "ACTIVE"},
			// Rejected / unlinked .srt -> ordinary assets (orphanedCompanion: false)
			{"DJI_0002.MP4", "mp4", "ACTIVE"}, {"DJI_0002.SRT", "srt", "ACTIVE"},
			{"DJI_0003.SRT", "srt", "ACTIVE"},
			// Trashed / missing companions of live parent -> shown in TRASHED / MISSING views
			{"DJI_0004.SRT", "srt", "TRASHED"},
			{"DJI_0006.SRT", "srt", "MISSING"},
			// Orphaned companions (parent TRASHED, MISSING, or ARCHIVED)
			{"DJI_0005.MP4", "mp4", "TRASHED"}, {"DJI_0005.SRT", "srt", "ACTIVE"},
			{"DJI_0007.MP4", "mp4", "MISSING"}, {"DJI_0007.LRF", "lrf", "ACTIVE"},
			{"IMG_0002.CR3", "cr3", "ARCHIVED"}, {"IMG_0002.CR3.xmp", "xmp", "ACTIVE"},
			// Shared .xmp with one ACTIVE and one TRASHED parent -> stays folded
			{"IMG_SHARED_A.CR3", "cr3", "ACTIVE"}, {"IMG_SHARED_T.CR3", "cr3", "TRASHED"},
			{"IMG_SHARED.xmp", "xmp", "ACTIVE"},
			// .drp target of PROJECT_SIDECAR -> not a companion, still listed
			{"EDIT_0001.drp", "drp", "ACTIVE"},
		} {
			if err := mk(f[0], f[1], f[2]); err != nil {
				return err
			}
		}
		edge := func(src, dst, rel, state string) (int64, error) {
			e, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
				SourceNodeID: ids[src], TargetNodeID: ids[dst], RelationshipType: rel,
				Confidence: 0.9, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: state,
			})
			return e.ID, err
		}
		for _, e := range [][4]string{
			{"DJI_0001.MP4", "DJI_0001.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"DJI_0001.MP4", "DJI_0001.LRF", "PROXY_OF", "NEEDS_REVIEW"},
			{"IMG_0001.CR3", "IMG_0001.CR3.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"DJI_H001.MP4", "DJI_H001.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"IMG_H001.CR3", "IMG_H001.CR3.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"DJI_0001.MP4", "DJI_0004.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"DJI_0001.MP4", "DJI_0006.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"DJI_0005.MP4", "DJI_0005.SRT", "PROXY_OF", "AUTO_ACCEPTED"},
			{"DJI_0007.MP4", "DJI_0007.LRF", "PROXY_OF", "AUTO_ACCEPTED"},
			{"IMG_0002.CR3", "IMG_0002.CR3.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"IMG_SHARED_A.CR3", "IMG_SHARED.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"IMG_SHARED_T.CR3", "IMG_SHARED.xmp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
			{"IMG_0001.CR3", "EDIT_0001.drp", "PROJECT_SIDECAR", "AUTO_ACCEPTED"},
		} {
			if _, err := edge(e[0], e[1], e[2], e[3]); err != nil {
				return err
			}
		}
		rejected, err := edge("DJI_0002.MP4", "DJI_0002.SRT", "PROXY_OF", "NEEDS_REVIEW")
		if err != nil {
			return err
		}
		_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID: rejected, ReviewedBy: sql.NullString{String: "admin", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		if err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: ids["IMG_0001.CR3"], Source: "internal", Key: "internal:conflict:rating", Value: "1",
		})
	}))

	get := func(path string, out any) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), out))
	}
	list := func(path string) (map[string]bool, []string, int64) {
		t.Helper()
		var body struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}
		get(path, &body)
		flags := make(map[string]bool, len(body.Assets))
		names := make([]string, 0, len(body.Assets))
		for _, a := range body.Assets {
			flags[a.FileName] = a.OrphanedCompanion
			names = append(names, a.FileName)
		}
		return flags, names, body.Total
	}

	wantDefault := []string{
		"DJI_0001.MP4", "IMG_0001.CR3",
		"DJI_H001.MP4", "IMG_H001.CR3",
		"DJI_0002.MP4", "DJI_0002.SRT",
		"DJI_0003.SRT",
		"DJI_0006.SRT",
		"DJI_0005.SRT", "DJI_0007.MP4", "DJI_0007.LRF", "IMG_0002.CR3.xmp",
		"IMG_SHARED_A.CR3",
		"EDIT_0001.drp",
	}
	wantOrphans := map[string]bool{
		"DJI_0005.SRT":     true,
		"DJI_0007.LRF":     true,
		"IMG_0002.CR3.xmp": true,
	}

	// Unfiltered list + filtered list must agree on rows, total, and orphanedCompanion.
	for _, path := range []string{"/api/v1/assets?limit=50", "/api/v1/assets?limit=50&graphStatus=UNLINKED"} {
		flags, got, total := list(path)
		assert.ElementsMatch(t, wantDefault, got, "path=%s", path)
		assert.Equal(t, int64(len(wantDefault)), total, "path=%s", path)
		for _, name := range got {
			assert.Equal(t, wantOrphans[name], flags[name], "orphanedCompanion mismatch for %s on %s", name, path)
		}
	}

	// The list counts each parent's live or missing companions (not trashed
	// ones, nor rejected edges) and flags a recorded metadata conflict.
	var marked struct {
		Assets []assetDTO `json:"assets"`
	}
	get("/api/v1/assets?limit=50", &marked)
	for _, a := range marked.Assets {
		want := map[string]int64{"DJI_0001.MP4": 3, "IMG_0001.CR3": 1, "DJI_H001.MP4": 1, "IMG_H001.CR3": 1, "IMG_SHARED_A.CR3": 1, "DJI_0007.MP4": 1}
		assert.Equal(t, want[a.FileName], a.CompanionCount, "companionCount of %s", a.FileName)
		assert.Equal(t, a.FileName == "IMG_0001.CR3", a.HasMetadataConflicts, "hasMetadataConflicts of %s", a.FileName)
	}

	// includeCompanions=true resurfaces the 6 folded companions with orphanedCompanion=false.
	wantWithCompanions := append(append([]string{}, wantDefault...),
		"DJI_0001.SRT", "DJI_0001.LRF", "IMG_0001.CR3.xmp",
		"DJI_H001.SRT", "IMG_H001.CR3.xmp", "IMG_SHARED.xmp",
	)
	for _, path := range []string{
		"/api/v1/assets?limit=50&includeCompanions=true",
		"/api/v1/assets?limit=50&graphStatus=UNLINKED&includeCompanions=true",
	} {
		flags, got, total := list(path)
		assert.ElementsMatch(t, wantWithCompanions, got, "path=%s", path)
		assert.Equal(t, int64(len(wantWithCompanions)), total, "path=%s", path)
		for _, folded := range []string{"DJI_0001.SRT", "DJI_0001.LRF", "IMG_0001.CR3.xmp", "DJI_H001.SRT", "IMG_H001.CR3.xmp", "IMG_SHARED.xmp"} {
			assert.False(t, flags[folded], "folded companion %s should have orphanedCompanion=false", folded)
		}
		for orphan := range wantOrphans {
			assert.True(t, flags[orphan], "orphan %s should still have orphanedCompanion=true", orphan)
		}
	}

	// The trash view lists trashed companions and trashed parents.
	_, got, total := list("/api/v1/assets?limit=50&lifecycleState=TRASHED")
	assert.ElementsMatch(t, []string{"DJI_0004.SRT", "DJI_0005.MP4", "IMG_SHARED_T.CR3"}, got)
	assert.Equal(t, int64(3), total)

	// The MISSING diagnostic view lists vanished companions and missing parents.
	_, got, total = list("/api/v1/assets?limit=50&lifecycleState=MISSING")
	assert.ElementsMatch(t, []string{"DJI_0006.SRT", "DJI_0007.MP4"}, got)
	assert.Equal(t, int64(2), total)

	// Search must not resurface folded companions unless includeCompanions=true.
	_, got, total = list("/api/v1/assets?limit=50&q=DJI_0001")
	assert.Equal(t, []string{"DJI_0001.MP4"}, got)
	assert.Equal(t, int64(1), total)
	_, got, total = list("/api/v1/assets?limit=50&q=DJI_0001&includeCompanions=true")
	assert.ElementsMatch(t, []string{"DJI_0001.MP4", "DJI_0001.SRT", "DJI_0001.LRF"}, got)
	assert.Equal(t, int64(3), total)

	// GET /api/v1/assets/{id} returns orphanedCompanion=true for an orphan and false for folded/normal.
	var detail GetAssetOutput
	get(fmt.Sprintf("/api/v1/assets/%d", ids["IMG_0002.CR3.xmp"]), &detail.Body)
	assert.True(t, detail.Body.OrphanedCompanion)
	get(fmt.Sprintf("/api/v1/assets/%d", ids["DJI_0001.SRT"]), &detail.Body)
	assert.False(t, detail.Body.OrphanedCompanion)
	get(fmt.Sprintf("/api/v1/assets/%d", ids["EDIT_0001.drp"]), &detail.Body)
	assert.False(t, detail.Body.OrphanedCompanion)

	// Map and facets exclude every companion (folded or orphaned, .srt/.lrf/.xmp).
	// The 3 orphaned companions (DJI_0005.SRT, DJI_0007.LRF, IMG_0002.CR3.xmp) are
	// excluded from locations, leaving 11 located non-companion assets.
	wantPinned := int64(len(wantDefault) - len(wantOrphans))
	var pts []locationPointDTO
	get("/api/v1/locations/points?bbox=114,22,115,23&zoom=18", &pts)
	var pinned int64
	for _, p := range pts {
		pinned += p.Count
	}
	assert.Equal(t, wantPinned, pinned)

	var facets ListLocationsOutput
	get("/api/v1/locations", &facets.Body)
	require.Len(t, facets.Body.Countries, 1)
	assert.Equal(t, wantPinned, facets.Body.Countries[0].Count)
	require.Len(t, facets.Body.Cities, 1)
	assert.Equal(t, wantPinned, facets.Body.Cities[0].Count)

	// MCP search_assets hides folded companions by default and includes them when includeCompanions=true.
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	session := dialMCP(t, handler, readToken)
	mcpDefault := callMCP(t, session, "search_assets", map[string]any{"q": "DJI_0001"})
	require.False(t, mcpDefault.IsError, "search_assets default: %s", mcpText(mcpDefault))
	assert.Len(t, structuredSlice(t, mcpDefault, "assets"), 1)

	mcpWithCompanions := callMCP(t, session, "search_assets", map[string]any{"q": "DJI_0001", "includeCompanions": true})
	require.False(t, mcpWithCompanions.IsError, "search_assets includeCompanions: %s", mcpText(mcpWithCompanions))
	assert.Len(t, structuredSlice(t, mcpWithCompanions, "assets"), 3)
}
