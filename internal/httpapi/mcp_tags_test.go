package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestMCPTagTools(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	_, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ada", false, "local")
	enrichToken, _, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)
	readToken, _, err := patSvc.Mint(ctx, bobID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var nodeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "mcp-tags", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198eeee-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/plain.jpg", FileName: "plain.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		nodeID = node.ID
		return nil
	})
	require.NoError(t, err)

	add := withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", nodeID), userCookie, []byte(`{"tag":"kept"}`))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, add)
	require.Equal(t, http.StatusOK, rr.Code, "user tag: %s", rr.Body.String())

	enrich := dialMCP(t, handler, enrichToken)
	read := dialMCP(t, handler, readToken)

	denied := callMCP(t, read, "tag_assets", map[string]any{"ids": []any{nodeID}, "tags": []any{"night"}})
	assert.True(t, denied.IsError)
	assert.Contains(t, mcpText(denied), "mcp:enrich")

	tagged := callMCP(t, enrich, "tag_assets", map[string]any{"ids": []any{nodeID}, "tags": []any{"night"}})
	require.False(t, tagged.IsError, mcpText(tagged))
	rows := structuredSlice(t, tagged, "tags")
	require.Len(t, rows, 1)
	assert.Equal(t, "night", rows[0]["tag"])
	assert.Equal(t, "assistant", rows[0]["source"])

	desc := callMCP(t, enrich, "set_description", map[string]any{"id": nodeID, "text": "night beacon", "model": "test"})
	require.False(t, desc.IsError, mcpText(desc))
	assert.Equal(t, "assistant", structuredMap(t, desc)["source"])

	untag := callMCP(t, enrich, "untag_assets", map[string]any{
		"ids": []any{nodeID}, "tags": []any{"kept", "night"},
	})
	require.False(t, untag.IsError, mcpText(untag))
	removed := structuredSlice(t, untag, "removed")
	require.Len(t, removed, 1)
	skipped := structuredSlice(t, untag, "skipped")
	require.Len(t, skipped, 1)
	assert.Equal(t, "kept", skipped[0]["tag"])
	assert.Equal(t, "not_assistant", skipped[0]["reason"])

	detail := callMCP(t, read, "get_asset", map[string]any{"id": nodeID})
	require.False(t, detail.IsError, mcpText(detail))
	body := structuredMap(t, detail)
	assetTags := body["tags"].([]any)
	require.Len(t, assetTags, 1)
	assert.Equal(t, "kept", assetTags[0].(map[string]any)["tag"])
	assert.Equal(t, "user", assetTags[0].(map[string]any)["source"])
	notes := body["annotations"].([]any)
	require.Len(t, notes, 1)
	assert.Equal(t, "assistant", notes[0].(map[string]any)["source"])
	assert.Equal(t, "night beacon", notes[0].(map[string]any)["text"])

	listed := callMCP(t, read, "list_tags", map[string]any{})
	require.False(t, listed.IsError, mcpText(listed))
	assert.Equal(t, "kept", structuredSlice(t, listed, "tags")[0]["tag"])

	noRead := callMCP(t, enrich, "list_tags", map[string]any{})
	assert.True(t, noRead.IsError)
	assert.Contains(t, mcpText(noRead), "mcp:read")

	ids := make([]any, 101)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	tooMany := callMCP(t, enrich, "tag_assets", map[string]any{"ids": ids, "tags": []any{"x"}})
	assert.True(t, tooMany.IsError, mcpText(tooMany))

	pairIDs := make([]any, 11)
	pairTags := make([]any, 100)
	for i := range pairIDs {
		pairIDs[i] = int64(i + 1)
	}
	for i := range pairTags {
		pairTags[i] = fmt.Sprintf("t%d", i)
	}
	tooManyPairs := callMCP(t, enrich, "tag_assets", map[string]any{"ids": pairIDs, "tags": pairTags})
	assert.True(t, tooManyPairs.IsError, mcpText(tooManyPairs))
	assert.Contains(t, mcpText(tooManyPairs), "1000")

	live, err := database.Reader.GetMediaNodeByID(ctx, nodeID)
	require.NoError(t, err)
	var archivedID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198eeee-0000-7000-8000-000000000002", StorageLocationID: live.StorageLocationID,
			FilePath: "/archive/old.jpg", FileName: "old.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		archivedID = node.ID
		return q.ArchiveMediaNode(ctx, node.ID)
	})
	require.NoError(t, err)

	mixed := callMCP(t, enrich, "tag_assets", map[string]any{
		"ids": []any{nodeID, archivedID}, "tags": []any{"beacon"},
	})
	assert.True(t, mixed.IsError, mcpText(mixed))
	after := callMCP(t, read, "get_asset", map[string]any{"id": nodeID})
	require.False(t, after.IsError, mcpText(after))
	afterTags := structuredMap(t, after)["tags"].([]any)
	require.Len(t, afterTags, 1)
	assert.Equal(t, "kept", afterTags[0].(map[string]any)["tag"])

	cased := callMCP(t, enrich, "tag_assets", map[string]any{"ids": []any{nodeID}, "tags": []any{" Night "}})
	require.False(t, cased.IsError, mcpText(cased))
	casedRows := structuredSlice(t, cased, "tags")
	require.Len(t, casedRows, 1)
	assert.Equal(t, "night", casedRows[0]["tag"])
	untagCased := callMCP(t, enrich, "untag_assets", map[string]any{
		"ids": []any{nodeID}, "tags": []any{" NIGHT "},
	})
	require.False(t, untagCased.IsError, mcpText(untagCased))
	untagRows := structuredSlice(t, untagCased, "removed")
	require.Len(t, untagRows, 1)
	assert.Equal(t, "night", untagRows[0]["tag"])
}

// TestMCPSetNote covers set_note through the MCP server: it writes an
// assistant note, replaces its own earlier note, leaves a user note alone,
// is audited with the PAT id, and needs mcp:enrich.
func TestMCPSetNote(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	_, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	enrichToken, enrichPAT, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)
	readToken, _, err := patSvc.Mint(ctx, bobID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var nodeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "mcp-notes", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198eeee-0000-7000-8000-000000000011", StorageLocationID: loc.ID,
			FilePath: "/archive/noted.jpg", FileName: "noted.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		nodeID = node.ID
		_, err = q.InsertAssetNote(ctx, sqlcgen.InsertAssetNoteParams{
			NodeID: nodeID, Text: "keep for the print run", Source: "user", CreatedByUserID: bobID,
		})
		return err
	})
	require.NoError(t, err)

	enrich := dialMCP(t, handler, enrichToken)
	read := dialMCP(t, handler, readToken)

	denied := callMCP(t, read, "set_note", map[string]any{"id": nodeID, "text": "soft focus"})
	assert.True(t, denied.IsError)
	assert.Contains(t, mcpText(denied), "mcp:enrich")

	first := callMCP(t, enrich, "set_note", map[string]any{"id": nodeID, "text": "soft focus", "model": "test"})
	require.False(t, first.IsError, mcpText(first))
	firstBody := structuredMap(t, first)
	assert.Equal(t, "assistant", firstBody["source"])
	assert.Equal(t, "note", firstBody["kind"])
	assert.Equal(t, "soft focus", firstBody["text"])

	second := callMCP(t, enrich, "set_note", map[string]any{"id": nodeID, "text": "slightly underexposed"})
	require.False(t, second.IsError, mcpText(second))
	assert.Equal(t, firstBody["id"], structuredMap(t, second)["id"], "an assistant note is replaced, not appended")

	empty := callMCP(t, enrich, "set_note", map[string]any{"id": nodeID, "text": "   "})
	assert.True(t, empty.IsError, mcpText(empty))

	rows, err := database.Reader.ListAssetAnnotations(ctx, nodeID)
	require.NoError(t, err)
	got := map[string]string{}
	for _, row := range rows {
		assert.Equal(t, "note", row.Kind)
		got[row.Source] = row.Text
	}
	assert.Equal(t, map[string]string{
		"user":      "keep for the print run",
		"assistant": "slightly underexposed",
	}, got)

	audited, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 10, Event: audit.EventNoteSet})
	require.NoError(t, err)
	require.Len(t, audited, 2)
	for _, row := range audited {
		assert.Equal(t, enrichPAT.ID, row.PatID.Int64)
		assert.Equal(t, fmt.Sprint(nodeID), row.ResourceID.String)
	}
}
