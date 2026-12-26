package pipeline

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Superseding a node carries its publish override and open device delete to
// the successor, at both supersede sites.
func TestCommit_SupersedeCarriesPublishOverride(t *testing.T) {
	t.Parallel()
	for name, archived := range map[string]bool{"version collision": false, "archived successor": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			database := openTestDB(t)
			locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
			userID := seedAttributionUser(t, database, "alice", "alice-uid")
			commit := func(fastHash string, size int64) {
				t.Helper()
				if _, err := Commit(ctx, database, locationID, []Result{
					{Path: "/exports/a.jpg", FileName: "a.jpg", FileExt: "jpg", Size: size, ModTime: time.Now(), FastHash: fastHash},
				}, 0); err != nil {
					t.Fatalf("Commit: %v", err)
				}
			}
			commit("aaaaaaaaaaaaaaaa", 100)
			old := mustGetLiveNode(t, database, "/exports/a.jpg")
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				if err := q.SetPublishAction(ctx, sqlcgen.SetPublishActionParams{
					NodeID: old.ID, Choice: sql.NullString{String: "PUBLISH", Valid: true}, UserID: userID,
				}); err != nil {
					return err
				}
				if err := q.SetPublishPinned(ctx, sqlcgen.SetPublishPinnedParams{NodeID: old.ID, UserID: userID}); err != nil {
					return err
				}
				if err := q.InsertRetireCandidate(ctx, sqlcgen.InsertRetireCandidateParams{
					NodeID: old.ID, TriggerName: "DEVICE_DELETE", EvidenceJson: "{}",
				}); err != nil {
					return err
				}
				if archived {
					return q.ArchiveMediaNode(ctx, old.ID)
				}
				return nil
			}); err != nil {
				t.Fatalf("seed override: %v", err)
			}

			commit("bbbbbbbbbbbbbbbb", 200)
			successor, err := database.Reader.GetLatestNodeByPath(ctx, "/exports/a.jpg")
			if err != nil || successor.ID == old.ID {
				t.Fatalf("successor = %+v, err %v", successor, err)
			}
			got, err := database.Reader.GetPublishOverride(ctx, successor.ID)
			if err != nil {
				t.Fatalf("GetPublishOverride: %v", err)
			}
			if got.Action.String != "PUBLISH" || got.Pinned != 1 || got.UserID != userID {
				t.Fatalf("override = %+v, want the predecessor's", got)
			}
			if _, err := database.Reader.GetOpenRetireCandidate(ctx, sqlcgen.GetOpenRetireCandidateParams{
				NodeID: successor.ID, TriggerName: "DEVICE_DELETE",
			}); err != nil {
				t.Fatalf("device delete of the successor: %v", err)
			}
		})
	}
}
