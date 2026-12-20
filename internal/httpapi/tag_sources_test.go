package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// TestTagSourcesWritePaths drives every tag write path (add, delete, claim,
// revert, MCP tag/untag) over a master with file keywords and one derived
// child, and checks precedence, hidden tags and same-transaction lineage.
func TestTagSourcesWritePaths(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	userCookie, bobID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	enrichToken, enrichPAT, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	var master, child int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "sources", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node := func(uuid, path string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: path, FileName: path[1:], FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			return n.ID, err
		}
		if master, err = node("0198ffff-0000-7000-8000-000000000001", "/master.jpg"); err != nil {
			return err
		}
		if child, err = node("0198ffff-0000-7000-8000-000000000002", "/export.jpg"); err != nil {
			return err
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: master, TargetNodeID: child, RelationshipType: "FINAL_EXPORT", Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: "manual"}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: master, Source: "exiftool", Key: "XMP:Subject", Value: `["Beach","Lisbon"]`}); err != nil {
			return err
		}
		// What the pipeline does in its commit transaction.
		_, err = tags.RefreshTx(ctx, q, []int64{master})
		return err
	}))

	sources := func(node int64) map[string]string {
		t.Helper()
		listed := getJSON[struct {
			Tags []tagDTO `json:"tags"`
		}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/tags", node), userCookie, nil))
		out := map[string]string{}
		for _, tag := range listed.Tags {
			out[tag.Tag] = tag.Source
			if tag.Source == "lineage" {
				require.NotNil(t, tag.SourceNodeID)
				assert.Equal(t, master, *tag.SourceNodeID)
			}
		}
		return out
	}
	send := func(req *http.Request) tagDTO {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		var out tagDTO
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}
	userAdd := func(node int64, tag string) tagDTO {
		return send(withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", node), userCookie, []byte(`{"tag":"`+tag+`"}`)))
	}
	userDelete := func(node int64, tag string) {
		send(withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/tags/%s", node, tag), userCookie, nil))
	}
	revert := func() {
		send(withSessionCookie(http.MethodPost, "/api/v1/tags/revert", adminCookie, []byte(fmt.Sprintf(`{"source":"assistant","patId":%d}`, enrichPAT.ID))))
	}

	// Embedded keywords are tags, filterable by tag= and copied down.
	require.Equal(t, map[string]string{"beach": "embedded", "lisbon": "embedded"}, sources(master))
	require.Equal(t, map[string]string{"beach": "lineage", "lisbon": "lineage"}, sources(child))
	byTag := getJSON[struct {
		Assets []assetDTO `json:"assets"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?tag=lisbon&stack=false", userCookie, nil))
	assert.Len(t, byTag.Assets, 2)

	// A user add reaches the child in the same transaction.
	userAdd(master, "sunset")
	assert.Equal(t, "lineage", sources(child)["sunset"])

	// An assistant takes the embedded row; reverting it re-derives embedded.
	added := send(bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", master), enrichToken, `{"tag":"beach"}`))
	assert.Equal(t, "assistant", added.Source)
	revert()
	assert.Equal(t, "embedded", sources(master)["beach"])

	// An assistant cannot delete a row it did not write: the projection
	// would re-derive it in the same transaction.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/tags/lisbon", master), enrichToken, ""))
	assert.Equal(t, http.StatusConflict, rr.Code, "body: %s", rr.Body.String())
	assert.Equal(t, "embedded", sources(master)["lisbon"])

	// MCP tag/untag: the assistant takes the keyword, untag brings it back,
	// and untag leaves non-assistant rows alone.
	enrich := dialMCP(t, handler, enrichToken)
	tagged := callMCP(t, enrich, "tag_assets", map[string]any{"ids": []any{master}, "tags": []any{"lisbon", "night"}})
	require.False(t, tagged.IsError, mcpText(tagged))
	assert.Equal(t, "assistant", sources(master)["lisbon"])
	assert.Equal(t, "lineage", sources(child)["night"], "MCP tag reaches the child in the same transaction")
	untag := callMCP(t, enrich, "untag_assets", map[string]any{"ids": []any{master, child}, "tags": []any{"lisbon", "night", "beach"}})
	require.False(t, untag.IsError, mcpText(untag))
	assert.Len(t, structuredSlice(t, untag, "removed"), 2)
	assert.Len(t, structuredSlice(t, untag, "skipped"), 4)
	assert.Equal(t, map[string]string{"beach": "embedded", "lisbon": "embedded", "sunset": "user"}, sources(master))
	assert.NotContains(t, sources(child), "night", "MCP untag reaches the child in the same transaction")

	// A person removing a keyword tag hides it: neither the file nor
	// lineage bring it back, and the child loses its copy.
	userDelete(master, "beach")
	assert.NotContains(t, sources(master), "beach")
	assert.NotContains(t, sources(child), "beach", "the delete reaches the child in the same transaction")
	refresh := func() {
		t.Helper()
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := tags.RefreshTx(ctx, q, []int64{master, child})
			return err
		}))
	}
	refresh()
	assert.NotContains(t, sources(master), "beach", "the file keyword does not bring a hidden tag back")
	assert.NotContains(t, sources(child), "beach")
	// Hidden on the child too: a removed lineage copy stays removed.
	userDelete(child, "lisbon")
	assert.NotContains(t, sources(child), "lisbon")
	// An assistant does not re-add a tag a person removed: 409 over REST,
	// skipped over MCP, and nothing is written.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", child), enrichToken, `{"tag":"lisbon"}`))
	assert.Equal(t, http.StatusConflict, rr.Code, "body: %s", rr.Body.String())
	hiddenTag := callMCP(t, enrich, "tag_assets", map[string]any{"ids": []any{master, child}, "tags": []any{"beach", "lisbon"}})
	require.False(t, hiddenTag.IsError, mcpText(hiddenTag))
	assert.Len(t, structuredSlice(t, hiddenTag, "skipped"), 2, "beach on master and lisbon on child are hidden")
	assert.Len(t, structuredSlice(t, hiddenTag, "tags"), 2, "lisbon on master and beach on child are written")
	assert.NotContains(t, sources(master), "beach")
	assert.NotContains(t, sources(child), "lisbon")
	assert.Equal(t, "assistant", sources(child)["beach"])
	assert.Equal(t, "assistant", sources(master)["lisbon"])
	untagged := callMCP(t, enrich, "untag_assets", map[string]any{"ids": []any{master, child}, "tags": []any{"beach", "lisbon"}})
	require.False(t, untagged.IsError, mcpText(untagged))
	assert.Len(t, structuredSlice(t, untagged, "removed"), 2)
	assert.Equal(t, "embedded", sources(master)["lisbon"], "untag re-derives the keyword")
	assert.NotContains(t, sources(child), "beach")
	// Re-adding clears the hidden row and writes a user row.
	assert.Equal(t, "user", userAdd(master, "beach").Source)
	assert.Equal(t, "lineage", sources(child)["beach"])
	assert.Equal(t, map[string]string{"beach": "lineage", "sunset": "lineage"}, sources(child), "lisbon stays hidden on the child")

	// Claim from each non-user source: embedded, lineage, auto.
	assert.Equal(t, "user", userAdd(master, "lisbon").Source)
	assert.Equal(t, "user", userAdd(child, "sunset").Source)
	insertAuto := func(node int64, tag string) {
		t.Helper()
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			system, err := q.EnsureSystemUser(ctx)
			if err != nil {
				return err
			}
			_, err = q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: node, Tag: tag, Source: "auto", CreatedByUserID: system})
			return err
		}))
	}
	insertAuto(child, "cat")
	claimed := userAdd(child, "cat")
	assert.Equal(t, "user", claimed.Source, "a person takes an auto row")
	assert.Nil(t, claimed.PatID)
	assert.Nil(t, claimed.Confidence)
	assert.Empty(t, claimed.Model)
	insertAuto(child, "dog")
	auto := send(bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", child), enrichToken, `{"tag":"dog"}`))
	assert.Equal(t, "assistant", auto.Source, "an assistant takes an auto row")
	assert.Equal(t, "user", userAdd(child, "dog").Source, "a person takes an assistant row")

	// Revert only ever deletes assistant rows: user, embedded, auto and
	// lineage rows on both nodes survive it.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: master, Source: "exiftool", Key: "IPTC:Keywords", Value: `["Harbor"]`})
	}))
	refresh()
	insertAuto(master, "kite")
	refresh()
	send(bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/tags", master), enrichToken, `{"tag":"ocean"}`))
	masterBefore, childBefore := sources(master), sources(child)
	require.Equal(t, "embedded", masterBefore["harbor"])
	require.Equal(t, "auto", masterBefore["kite"])
	require.Equal(t, "assistant", masterBefore["ocean"])
	require.Equal(t, "lineage", childBefore["kite"])
	require.Equal(t, "lineage", childBefore["ocean"])
	revert()
	delete(masterBefore, "ocean")
	delete(childBefore, "ocean")
	assert.Equal(t, masterBefore, sources(master))
	assert.Equal(t, childBefore, sources(child), "the revert removes the reverted tag's copies too")

	// GET /api/v1/tags counts every source.
	counts := getJSON[struct {
		Tags []struct {
			Tag   string `json:"tag"`
			Count int64  `json:"count"`
		} `json:"tags"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/tags", userCookie, nil))
	byName := map[string]int64{}
	for _, c := range counts.Tags {
		byName[c.Tag] = c.Count
	}
	assert.Equal(t, int64(2), byName["beach"], "user + lineage")

	// Every scoped refresh above left the lineage the global pass derives.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		changed, err := tags.RefreshLineageTx(ctx, q)
		assert.False(t, changed, "the global pass found nothing the scoped refreshes missed")
		return err
	}))
}

func TestTagDTOProvenance(t *testing.T) {
	t.Parallel()
	conf := 0.82
	dto := toTagDTO(sqlcgen.AssetTag{
		ID: 1, NodeID: 2, Tag: "dog", Source: "auto",
		Confidence:   sql.NullFloat64{Float64: conf, Valid: true},
		Model:        sql.NullString{String: "clip", Valid: true},
		SourceNodeID: sql.NullInt64{Int64: 7, Valid: true},
	})
	require.NotNil(t, dto.Confidence)
	assert.InDelta(t, conf, *dto.Confidence, 1e-9)
	assert.Equal(t, "clip", dto.Model)
	require.NotNil(t, dto.SourceNodeID)
	assert.Equal(t, int64(7), *dto.SourceNodeID)
}

// TestTagLineageScopedRefresh: a tag write re-derives lineage only below
// the written node, but from every ancestor of that scope, so a child with
// two parents falls back to the other parent's tag; rows outside the scope
// are left to the global pass.
func TestTagLineageScopedRefresh(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	var a, b, c, d, e int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "scope", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node := func(i int) int64 {
			if err != nil {
				return 0
			}
			var n sqlcgen.MediaNode
			n, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198ffff-0000-7000-8000-%012d", 100+i), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/n%d.jpg", i), FileName: fmt.Sprintf("n%d.jpg", i), FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			return n.ID
		}
		a, b, c, d, e = node(1), node(2), node(3), node(4), node(5)
		if err != nil {
			return err
		}
		system, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		for _, edge := range [][2]int64{{a, c}, {b, c}, {d, e}} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: edge[0], TargetNodeID: edge[1], RelationshipType: "DERIVED_FROM", Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: "manual"}); err != nil {
				return err
			}
		}
		for _, id := range []int64{a, b, d} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: id, Tag: "x", Source: "user", CreatedByUserID: system}); err != nil {
				return err
			}
		}
		_, err = tags.RefreshLineageTx(ctx, q)
		return err
	}))
	origin := func(node int64) int64 {
		t.Helper()
		row, err := database.Reader.GetAssetTag(ctx, sqlcgen.GetAssetTagParams{NodeID: node, Tag: "x"})
		if errors.Is(err, sql.ErrNoRows) {
			return 0
		}
		require.NoError(t, err)
		require.Equal(t, "lineage", row.Source)
		return row.SourceNodeID.Int64
	}
	require.Equal(t, a, origin(c), "lowest originating id on a tie")
	require.Equal(t, d, origin(e))

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: a, Tag: "x"}); err != nil {
			return err
		}
		// Out of scope: d's tag goes too, but only a's subtree is refreshed.
		if _, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: d, Tag: "x"}); err != nil {
			return err
		}
		_, err := tags.RefreshTx(ctx, q, []int64{a})
		return err
	}))
	assert.Equal(t, b, origin(c), "c falls back to its other parent")
	assert.Equal(t, d, origin(e), "e is outside the scope of a write on a")

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := tags.RefreshLineageTx(ctx, q)
		return err
	}))
	assert.Equal(t, int64(0), origin(e), "the global pass removes it")
}
