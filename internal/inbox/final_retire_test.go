package inbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Filing a final under each value of retire.onUsedInFinal (docs/curation.md
// 8.2), with the publish worker deciding what Immich shows.
func TestRetireOnUsedInFinalThroughFiling(t *testing.T) {
	for _, tc := range []struct {
		value           string
		listed, visible bool
	}{
		{config.RetireIgnore, false, true},
		{config.RetireReview, true, true},
		{config.RetireHideAndReview, true, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			ctx := context.Background()
			e := newFinalEnv(t)
			exports := realDir(t)
			var exportsID, userID int64
			if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
					Name: "exports", RootPath: exports, Tier: "TIER2_EXPORTS",
				})
				exportsID, userID = loc.ID, e.userID
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.guard.ReloadLocations([]storage.Location{
				{ID: e.boxID, Name: "box", RootPath: e.box, Tier: "TIER1_LOCAL_SCRATCH", Inbox: true},
				{ID: e.archiveID, Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"},
				{ID: exportsID, Name: "exports", RootPath: exports, Tier: "TIER2_EXPORTS"},
			}); err != nil {
				t.Fatal(err)
			}
			clip := e.clip(t, "A001.mp4")
			// Filed before the clip is published: a published copy shares the
			// clip's file name, which the manifest cannot tell apart (#1781).
			e.render(t, "trip.mp4", "the film")
			e.manifest(t, "trip.mp4.dam.json", "A001.mp4")
			e.poll(t, 4)
			e.film(t, "trip.mp4")
			if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				rule, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
					UserID: userID, Name: "published", QueryJson: "{}", Shared: 1,
				})
				if err != nil {
					return err
				}
				if err := q.SetSavedSearchPublish(ctx, sqlcgen.SetSavedSearchPublishParams{ID: rule.ID, PublishEnabled: 1}); err != nil {
					return err
				}
				if _, err := q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
					SavedSearchID: rule.ID, NodeID: clip.ID, Mode: "INCLUDE", AddedByUserID: userID,
				}); err != nil {
					return err
				}
				return q.MarkPublishDirtyLibrary(ctx)
			}); err != nil {
				t.Fatal(err)
			}
			setting := tc.value
			w := publish.NewWorker(e.db, e.guard, nil,
				func() bool { return true }, func() string { return exports },
				publish.WithAfterPass(func(ctx context.Context) (bool, error) {
					res, err := retire.Sync(ctx, e.db, retire.Config{OnUsedInFinal: setting, Guard: e.guard})
					return res.Changed, err
				}))
			pass := func() {
				t.Helper()
				if err := w.Pass(ctx, false); err != nil {
					t.Fatal(err)
				}
			}
			visible := func() bool {
				t.Helper()
				row, err := e.db.Reader.GetPublishedCopyBySource(ctx, clip.ID)
				if err != nil {
					t.Fatal(err)
				}
				_, statErr := os.Stat(row.Path)
				return row.State == publish.StatePublished && statErr == nil
			}
			open := func() []sqlcgen.RetireCandidate {
				t.Helper()
				rows, err := e.db.Reader.ListOpenRetireCandidates(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return rows
			}
			// Listing follows a pass, and hiding the pass after that.
			pass()
			pass()
			pass()
			if got := len(open()) == 1; got != tc.listed {
				t.Fatalf("listed = %v, want %v", got, tc.listed)
			}
			if got := visible(); got != tc.visible {
				t.Fatalf("visible = %v, want %v", got, tc.visible)
			}
			// The archive file is never touched.
			if _, err := os.Stat(filepath.Join(e.archive, "A001.mp4")); err != nil {
				t.Fatal(err)
			}
			if tc.value != config.RetireHideAndReview {
				return
			}
			// A later change of the setting leaves the listed clip hidden.
			setting = config.RetireReview
			pass()
			pass()
			if len(open()) != 1 || visible() {
				t.Fatalf("after switching to review: open %v, visible %v", open(), visible())
			}
			// Going to ignore withdraws it, and it shows again.
			setting = config.RetireIgnore
			pass()
			pass()
			if len(open()) != 0 || !visible() {
				t.Fatalf("after ignore: open %v, visible %v", open(), visible())
			}
		})
	}
}
