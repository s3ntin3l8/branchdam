package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMCPReviewToolsRequireAdminOwner covers a token that holds
// mcp:review while its owner is not an admin, for example one minted
// before the grant became admin-only, or whose owner was demoted.
func TestMCPReviewToolsRequireAdminOwner(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	locID := seedAuditLocation(t, database)
	edgeID, _ := seedReviewEdge(t, database, locID, reviewEdgeSeed{tier: 2, resolver: "stem", confidence: 0.7})

	_, ownerID := mintSessionForUser(t, database, srv.localAuth.users, "dora", true, "local")
	token, _, err := patSvc.Mint(ctx, ownerID, "review", []string{"mcp:read", "mcp:review"}, 0)
	require.NoError(t, err)
	_, err = database.ExecInTx(ctx, "UPDATE users SET is_admin = 0 WHERE id = ?1", ownerID)
	require.NoError(t, err)

	session := dialMCP(t, srv.Handler(), token)
	before, err := database.Reader.GetMediaEdge(ctx, edgeID)
	require.NoError(t, err)

	calls := map[string]map[string]any{
		"confirm_edge":      {"id": edgeID},
		"reject_edge":       {"id": edgeID},
		"reset_edge_review": {"id": edgeID},
		"create_edge": {
			"sourceNodeId": before.SourceNodeID, "targetNodeId": before.TargetNodeID,
			"relationshipType": "DERIVED_FROM",
		},
		"trash_asset":       {"id": before.TargetNodeID},
		"restore_asset":     {"id": before.TargetNodeID},
		"retry_sync":        {"id": before.TargetNodeID},
		"suggest_face_name": {"assetId": before.TargetNodeID, "name": "someone"},
	}
	for name, args := range calls {
		res := callMCP(t, session, name, args)
		require.True(t, res.IsError, "%s: %s", name, mcpText(res))
		assert.Contains(t, mcpText(res), "admin", name)
	}

	after, err := database.Reader.GetMediaEdge(ctx, edgeID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	node, err := database.Reader.GetMediaNodeByID(ctx, before.TargetNodeID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node.LifecycleState)

	read := callMCP(t, session, "get_asset", map[string]any{"id": before.TargetNodeID})
	assert.False(t, read.IsError, "read tools keep working: %s", mcpText(read))
}

func TestMCPReviewScopeMintRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc := newMCPPATTestServer(t)
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, userSvc, "bob", false, "local")

	for _, body := range []string{
		`{"name":"review","scopes":["mcp:review"]}`,
		`{"name":"both","scopes":["mcp:read","mcp:review"]}`,
	} {
		rr := mintPATViaAPI(t, handler, cookie, body)
		assert.Equal(t, http.StatusForbidden, rr.Code, "%s: %s", body, rr.Body.String())
	}
	rr := mintPATViaAPI(t, handler, cookie, `{"name":"ok","scopes":["mcp:read","mcp:enrich"]}`)
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}
