package sync

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// nodeTags maps tag -> "source[:source_node_id]" for one node.
func nodeTags(t *testing.T, database *db.DB, nodeID int64) map[string]string {
	t.Helper()
	rows, err := database.Reader.ListAssetTags(context.Background(), nodeID)
	require.NoError(t, err)
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		v := row.Source
		if row.SourceNodeID.Valid {
			v += ":" + string(rune('0'+row.SourceNodeID.Int64))
		}
		out[row.Tag] = v
	}
	return out
}

func TestTagLineageFollowsEdgesDown(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	master := seedNode(t, database, loc, "/m/master.mov") // 1
	render := seedNode(t, database, loc, "/m/render.mov") // 2
	export := seedNode(t, database, loc, "/m/export.mp4") // 3
	proxy := seedNode(t, database, loc, "/m/proxy.mp4")   // 4
	other := seedNode(t, database, loc, "/m/other.mov")   // 5
	loopA := seedNode(t, database, loc, "/m/loop-a.mov")  // 6
	loopB := seedNode(t, database, loc, "/m/loop-b.mov")  // 7
	require.Equal(t, int64(1), master.ID)
	sv := NewSupervisor(database, nil)

	var renderEdge, otherEdge int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		user, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		tag := func(node int64, tag, source string) error {
			_, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: node, Tag: tag, Source: source, CreatedByUserID: user})
			return err
		}
		edge := func(parent, child int64, rel, resolver string) (int64, error) {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: parent, TargetNodeID: child, RelationshipType: rel, Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: resolver})
			return e.ID, err
		}
		for _, step := range []func() error{
			func() error { return tag(master.ID, "beach", "user") },
			func() error { return tag(master.ID, "shared", "assistant") },
			func() error { return tag(other.ID, "dog", "user") },
			func() error { return tag(other.ID, "shared", "user") },
			func() error { return tag(proxy.ID, "beach", "assistant") },
			func() (err error) { renderEdge, err = edge(master.ID, render.ID, "DERIVED_FROM", "manual"); return err },
			func() (err error) { _, err = edge(render.ID, export.ID, "FINAL_EXPORT", "manual"); return err },
			func() (err error) { _, err = edge(export.ID, proxy.ID, "PROXY_OF", "manual"); return err },
			// The export also derives from a second parent.
			func() (err error) {
				otherEdge, err = edge(other.ID, export.ID, "DERIVED_FROM", "resolve_project_db")
				return err
			},
			// Nothing enforces a DAG: a cycle must not loop the walk.
			func() error { return tag(loopA.ID, "loop", "user") },
			func() (err error) { _, err = edge(loopA.ID, loopB.ID, "DERIVED_FROM", "manual"); return err },
			func() (err error) { _, err = edge(loopB.ID, loopA.ID, "DERIVED_FROM", "manual"); return err },
		} {
			if err := step(); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, sv.refreshTagLineage(ctx, true))
	require.Equal(t, map[string]string{"loop": "user"}, nodeTags(t, database, loopA.ID))
	require.Equal(t, map[string]string{"loop": "lineage:6"}, nodeTags(t, database, loopB.ID))
	require.Equal(t, map[string]string{"beach": "user", "shared": "assistant"}, nodeTags(t, database, master.ID))

	require.Equal(t, map[string]string{"beach": "lineage:1", "shared": "lineage:1"}, nodeTags(t, database, render.ID))
	// Union of both parents; "shared" comes from both, the lowest id wins.
	require.Equal(t, map[string]string{"beach": "lineage:1", "shared": "lineage:1", "dog": "lineage:5"}, nodeTags(t, database, export.ID))
	// The proxy keeps its own assistant row: lineage never replaces a row.
	require.Equal(t, map[string]string{"beach": "assistant", "shared": "lineage:1", "dog": "lineage:5"}, nodeTags(t, database, proxy.ID))

	// Deactivating the second parent's edge removes its copies below.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.InactivateResolveEdge(ctx, otherEdge) }))
	require.NoError(t, sv.refreshTagLineage(ctx, false))
	require.Equal(t, map[string]string{"beach": "lineage:1", "shared": "lineage:1"}, nodeTags(t, database, export.ID))

	// A tag hidden on the render stops the copy there and below it.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.HideAssetTag(ctx, sqlcgen.HideAssetTagParams{NodeID: render.ID, Tag: "shared"})
	}))
	require.NoError(t, sv.refreshTagLineage(ctx, false))
	require.Equal(t, map[string]string{"beach": "lineage:1"}, nodeTags(t, database, render.ID))
	require.Equal(t, map[string]string{"beach": "lineage:1"}, nodeTags(t, database, export.ID))
	require.Equal(t, map[string]string{"beach": "assistant"}, nodeTags(t, database, proxy.ID))

	// Rejecting the master edge removes every copy below it.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: renderEdge, ReviewedBy: sql.NullString{String: "tester", Valid: true}, ReviewSource: sql.NullString{String: "human", Valid: true}})
		return err
	}))
	require.NoError(t, sv.refreshTagLineage(ctx, false))
	require.Empty(t, nodeTags(t, database, render.ID))
	require.Empty(t, nodeTags(t, database, export.ID))
	require.Equal(t, map[string]string{"beach": "assistant"}, nodeTags(t, database, proxy.ID))
}

func TestTagEmbeddedBackfill(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	fresh := seedNode(t, database, loc, "/m/fresh.jpg")
	legacy := seedNode(t, database, loc, "/m/legacy.jpg")
	sv := NewSupervisor(database, nil)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, row := range []sqlcgen.InsertNodeMetadataParams{
			{NodeID: fresh.ID, Source: "exiftool", Key: "XMP:Subject", Value: `["Sunset","B&W"," beach "]`},
			{NodeID: fresh.ID, Source: "exiftool", Key: "XMP:HierarchicalSubject", Value: `["Places|Portugal|Lisbon","a/b"]`},
			{NodeID: fresh.ID, Source: "exiftool", Key: "IPTC:Keywords", Value: `["sunset","` + strings.Repeat("x", 65) + `"]`},
			{NodeID: legacy.ID, Source: "exiftool", Key: "XMP:Subject", Value: `[a b c]`},
		} {
			if err := q.InsertNodeMetadata(ctx, row); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, sv.refreshTagLineage(ctx, true))
	require.Equal(t, map[string]string{"sunset": "embedded", "b&w": "embedded", "beach": "embedded", "lisbon": "embedded"}, nodeTags(t, database, fresh.ID))
	require.Empty(t, nodeTags(t, database, legacy.ID))
}
