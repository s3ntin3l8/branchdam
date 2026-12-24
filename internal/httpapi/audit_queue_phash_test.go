package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A 64-bit pHash does not fit in a JavaScript number, so the audit queue
// sends it as hex over REST and MCP alike.
func TestAuditQueuePhashIsHexString(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	locID := seedAuditLocation(t, database)
	edgeID, targetID := seedReviewEdge(t, database, locID, reviewEdgeSeed{tier: 3, resolver: "heuristic", confidence: 0.7})
	edge, err := database.Reader.GetMediaEdge(ctx, edgeID)
	require.NoError(t, err)
	// The target value covers zero padding.
	for id, phash := range map[int64]int64{edge.SourceNodeID: -6148914691236517206, targetID: 1} {
		_, err := database.ExecInTx(ctx, "UPDATE media_nodes SET phash = ?1 WHERE id = ?2", phash, id)
		require.NoError(t, err)
	}

	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "bob", true, "local")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/edges/audit", nil)
	req.AddCookie(&http.Cookie{Name: "branchdam_session", Value: cookie})
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))

	token, _, err := patSvc.Mint(ctx, userID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	queue := callMCP(t, dialMCP(t, srv.Handler(), token), "list_review_queue", map[string]any{})
	require.False(t, queue.IsError, mcpText(queue))

	for name, entries := range map[string][]map[string]any{"rest": body.Entries, "mcp": structuredSlice(t, queue, "entries")} {
		require.Len(t, entries, 1, name)
		assert.Equal(t, "aaaaaaaaaaaaaaaa", entries[0]["sourceNode"].(map[string]any)["phash"], name)
		assert.Equal(t, "0000000000000001", entries[0]["targetNode"].(map[string]any)["phash"], name)
	}
}
