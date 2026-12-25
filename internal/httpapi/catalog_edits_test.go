package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestCatalogEditsDetailAndEditedNotExportedFilter covers the asset detail's
// catalogEdits and the editedNotExported list filter: an edited node with no
// export, one whose only export edge is REJECTED, and one with a
// NEEDS_REVIEW export edge (excluded).
func TestCatalogEditsDetailAndEditedNotExportedFilter(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "reviewer", false, "local")

	ids := map[string]int64{}
	var edgeRejected int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "archive", RootPath: t.TempDir(), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, name := range []string{
			"bare.jpg", "rejected-src.jpg", "rejected-out.jpg", "pending-src.jpg", "pending-out.jpg",
			"exported-src.jpg", "exported-out.jpg", "unedited.jpg", "trashed-export-src.jpg", "trashed-export-out.jpg",
			"retired-src.jpg", "retired-out.jpg",
		} {
			// Edits are dated 1766102400: every export is newer, except
			// pending-out.jpg.
			mtime := int64(1766102500)
			if name == "pending-out.jpg" {
				mtime = 1766102300
			}
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				MtimeUnix: mtime,
				NodeUuid:  name, StorageLocationID: loc.ID, FilePath: loc.RootPath + "/" + name,
				FileName: name, FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
		}
		edit := func(name, tools string) error {
			_, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
				App: "luminar-neo", CatalogKey: "cat", NodeID: ids[name],
				EditedAt:      sql.NullInt64{Int64: 1766102400, Valid: true},
				EditToolsJson: sql.NullString{String: tools, Valid: true},
			})
			return err
		}
		for _, name := range []string{"bare.jpg", "rejected-src.jpg", "pending-src.jpg", "exported-src.jpg", "trashed-export-src.jpg", "retired-src.jpg"} {
			if err := edit(name, `["AIEnhanceAdjustmentLayer","DefaultEffects"]`); err != nil {
				return err
			}
		}
		// A rating-only annotation has no edit state and never matches.
		if _, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
			App: "luminar-neo", CatalogKey: "cat", NodeID: ids["unedited.jpg"], Rating: sql.NullInt64{Int64: 4, Valid: true},
		}); err != nil {
			return err
		}
		link := func(src, out, state, kind string) (int64, error) {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[src], TargetNodeID: ids[out], RelationshipType: kind,
				Confidence: 0.9, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
			})
			if err != nil {
				return 0, err
			}
			switch state {
			case "REJECTED":
				_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{String: "test", Valid: true}})
			case "AUTO_ACCEPTED", "CONFIRMED":
				_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{String: "test", Valid: true}})
			}
			return e.ID, err
		}
		if edgeRejected, err = link("rejected-src.jpg", "rejected-out.jpg", "REJECTED", "FINAL_EXPORT"); err != nil {
			return err
		}
		if _, err = link("pending-src.jpg", "pending-out.jpg", "NEEDS_REVIEW", "FINAL_EXPORT"); err != nil {
			return err
		}
		if _, err = link("exported-src.jpg", "exported-out.jpg", "CONFIRMED", "DERIVED_FROM"); err != nil {
			return err
		}
		if _, err = link("trashed-export-src.jpg", "trashed-export-out.jpg", "CONFIRMED", "FINAL_EXPORT"); err != nil {
			return err
		}
		// A retired (is_active = 0) export edge is not an export: the child stays
		// live but the edit is still unexported.
		retired, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: ids["retired-src.jpg"], TargetNodeID: ids["retired-out.jpg"], RelationshipType: "DERIVED_FROM",
			Confidence: 0.5, Tier: 3, Resolver: "frame_set_result", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if err = q.DeactivateFrameSetResultEdge(ctx, retired.ID); err != nil {
			return err
		}
		return q.MarkNodeTrashed(ctx, ids["trashed-export-out.jpg"])
	}))
	require.NotZero(t, edgeRejected)
	handler := srv.Handler()

	t.Run("detail", func(t *testing.T) {
		d := getJSON[struct {
			CatalogEdits []catalogEditDTO `json:"catalogEdits"`
		}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", ids["bare.jpg"]), cookie, nil))
		assert.Equal(t, []catalogEditDTO{{
			App: "luminar-neo", EditedAt: 1766102400, Tools: []string{"AIEnhanceAdjustmentLayer", "DefaultEffects"},
		}}, d.CatalogEdits)
		d = getJSON[struct {
			CatalogEdits []catalogEditDTO `json:"catalogEdits"`
		}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", ids["unedited.jpg"]), cookie, nil))
		assert.Equal(t, []catalogEditDTO{}, d.CatalogEdits)
	})

	t.Run("filter", func(t *testing.T) {
		names := func(query string) []string {
			out := getJSON[struct {
				Assets []assetDTO `json:"assets"`
			}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?includeCompanions=true&sort=name_asc&"+query, cookie, nil))
			got := []string{}
			for _, a := range out.Assets {
				got = append(got, a.FileName)
			}
			return got
		}
		// The trashed export does not count as an export.
		want := []string{"bare.jpg", "rejected-src.jpg", "retired-src.jpg", "trashed-export-src.jpg"}
		assert.Equal(t, want, names("editedNotExported=true"))
		assert.Equal(t, want, names("editedNotExported=true&lifecycleState=ACTIVE"))
		assert.Contains(t, names(""), "pending-src.jpg")

		// exported-src.jpg has a newer export and matches neither filter.
		assert.Equal(t, []string{"pending-src.jpg"}, names("editOutdated=true"))
		assert.Equal(t, []string{}, names("editOutdated=true&editedNotExported=true"))
		assert.NotContains(t, names("editedNotExported=true"), "exported-src.jpg")
		assert.NotContains(t, names("editOutdated=true"), "exported-src.jpg")
		total := getJSON[struct {
			Total int64 `json:"total"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?includeCompanions=true&editOutdated=true", cookie, nil))
		assert.Equal(t, int64(1), total.Total)
	})

	t.Run("publish state", func(t *testing.T) {
		admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "boss", true, "local")
		for name, want := range map[string][2]bool{
			"bare.jpg": {true, false}, "pending-src.jpg": {false, true},
			"exported-src.jpg": {false, false}, "unedited.jpg": {false, false},
		} {
			got := getJSON[publishStateDTO](t, handler, withSessionCookie(http.MethodGet,
				fmt.Sprintf("/api/v1/assets/%d/publish", ids[name]), admin, nil))
			assert.Equal(t, want, [2]bool{got.AwaitingExport, got.Outdated}, name)
		}
	})

	t.Run("saved collection", func(t *testing.T) {
		created := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", cookie,
			[]byte(`{"name":"Edited, not exported","query":{"editedNotExported":true}}`)))
		path := fmt.Sprintf("/api/v1/collections/%d", created.ID)
		count := getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet, path+"/count", cookie, nil))
		assert.Equal(t, int64(4), count.Total)

		outdated := getJSON[collectionDTO](t, handler, withSessionCookie(http.MethodPost, "/api/v1/collections", cookie,
			[]byte(`{"name":"Outdated","query":{"editOutdated":true}}`)))
		count = getJSON[collectionCountOut](t, handler, withSessionCookie(http.MethodGet,
			fmt.Sprintf("/api/v1/collections/%d/count", outdated.ID), cookie, nil))
		assert.Equal(t, int64(1), count.Total)
	})
}
