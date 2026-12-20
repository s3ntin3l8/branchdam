package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
)

// TestListAssetsUndescribed covers undescribed=true on GET /api/v1/assets
// and MCP search_assets: a description from any source hides the asset,
// a note does not.
func TestListAssetsUndescribed(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	names := []string{"user-desc.jpg", "assistant-desc.jpg", "note-only.jpg", "bare.jpg"}
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "undescribed", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i, name := range names {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198dddd-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/u/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
		}
		if _, err := q.UpsertAssetDescription(ctx, sqlcgen.UpsertAssetDescriptionParams{
			NodeID: ids["user-desc.jpg"], Text: "harbour", Source: "user", CreatedByUserID: adminID,
		}); err != nil {
			return err
		}
		if _, err := q.UpsertAssetDescription(ctx, sqlcgen.UpsertAssetDescriptionParams{
			NodeID: ids["assistant-desc.jpg"], Text: "harbour", Source: "assistant", CreatedByUserID: adminID,
		}); err != nil {
			return err
		}
		_, err = q.InsertAssetNote(ctx, sqlcgen.InsertAssetNoteParams{
			NodeID: ids["note-only.jpg"], Text: "harbour", Source: "assistant", CreatedByUserID: adminID,
		})
		return err
	}))

	type listOut struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	list := func(query url.Values) ([]string, int64) {
		t.Helper()
		out := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query.Encode(), adminCookie, nil))
		got := make([]string, 0, len(out.Assets))
		for _, a := range out.Assets {
			got = append(got, a.FileName)
		}
		return got, out.Total
	}

	got, total := list(url.Values{"undescribed": {"true"}})
	assert.ElementsMatch(t, []string{"note-only.jpg", "bare.jpg"}, got)
	assert.Equal(t, int64(2), total)

	// The filtered path (a structural filter is set) applies it too.
	got, total = list(url.Values{"undescribed": {"true"}, "lifecycleState": {"ACTIVE"}})
	assert.ElementsMatch(t, []string{"note-only.jpg", "bare.jpg"}, got)
	assert.Equal(t, int64(2), total)

	// It combines with q, which also matches description and note text.
	got, _ = list(url.Values{"undescribed": {"true"}, "q": {"harbour"}})
	assert.ElementsMatch(t, []string{"note-only.jpg"}, got)

	// false is no filter.
	got, total = list(url.Values{"undescribed": {"false"}})
	assert.Len(t, got, 4)
	assert.Equal(t, int64(4), total)

	body, err := mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{Undescribed: true}})
	require.NoError(t, err)
	mcpOut := body.(struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	})
	gotIDs := make([]int64, 0, len(mcpOut.Assets))
	for _, a := range mcpOut.Assets {
		gotIDs = append(gotIDs, a.ID)
	}
	assert.ElementsMatch(t, []int64{ids["note-only.jpg"], ids["bare.jpg"]}, gotIDs)
}
