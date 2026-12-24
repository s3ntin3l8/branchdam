package httpapi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestMCPOriginAndDeviceFilters drives the origin and device filters of
// search_assets and group_assets through the real MCP entry point.
func TestMCPOriginAndDeviceFilters(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	_, bobID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	token, _, err := patSvc.Mint(ctx, bobID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for _, sp := range []struct{ name, kind, device string }{
			{"pixel.jpg", "", "pixel"},
			{"mac.jpg", "", "mac"},
			{"web.jpg", "browser", ""},
			{"scanned.jpg", "scan", ""},
		} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID, NodeUuid: "uuid-" + sp.name,
				FilePath: loc.RootPath + "/" + sp.name, FileName: sp.name, FileExt: ".jpg",
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if sp.device != "" {
				err = q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: n.ID, AgentID: sp.device})
			} else {
				err = q.SetNodeOrigin(ctx, sqlcgen.SetNodeOriginParams{NodeID: n.ID, Kind: nullStr(sp.kind)})
			}
			if err != nil {
				return err
			}
		}
		return nil
	}))
	session := dialMCP(t, srv.Handler(), token)

	search := func(args map[string]any) []string {
		t.Helper()
		res := callMCP(t, session, "search_assets", args)
		require.False(t, res.IsError, "text: %s", mcpText(res))
		names := []string{}
		for _, row := range structuredSlice(t, res, "assets") {
			names = append(names, row["fileName"].(string))
		}
		return names
	}
	assert.ElementsMatch(t, []string{"web.jpg", "scanned.jpg"}, search(map[string]any{"origin": []string{"browser", "scan"}}))
	assert.ElementsMatch(t, []string{"pixel.jpg", "mac.jpg"}, search(map[string]any{"device": []string{"pixel", "mac"}}))
	assert.ElementsMatch(t, []string{"pixel.jpg"}, search(map[string]any{"device": []string{"pixel"}}))

	grouped := callMCP(t, session, "group_assets", map[string]any{"groupBy": "year", "origin": []string{"browser"}})
	require.False(t, grouped.IsError, "text: %s", mcpText(grouped))
	assert.Equal(t, float64(1), structuredMap(t, grouped)["total"])

	byDevice := callMCP(t, session, "group_assets", map[string]any{"groupBy": "year", "device": []string{"pixel", "mac"}})
	require.False(t, byDevice.IsError, "text: %s", mcpText(byDevice))
	assert.Equal(t, float64(2), structuredMap(t, byDevice)["total"])

	for _, tool := range []string{"search_assets", "group_assets"} {
		args := map[string]any{"origin": []string{"drone"}}
		if tool == "group_assets" {
			args["groupBy"] = "year"
		}
		bad := callMCP(t, session, tool, args)
		require.True(t, bad.IsError, tool)
		assert.Contains(t, mcpText(bad), "origin", tool)
	}
}
