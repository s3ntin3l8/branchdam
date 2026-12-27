package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Superseding a node moves the rejected location suggestions made for it, and
// those based on it, to the successor, at both supersede sites. Other
// suggestions stay.
func TestCommit_SupersedeCarriesRejectedLocations(t *testing.T) {
	t.Parallel()
	for name, archived := range map[string]bool{"version collision": false, "archived successor": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			database := openTestDB(t)
			locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
			userID := seedAttributionUser(t, database, "alice", "alice-uid")
			commit := func(name, fastHash string, size int64) {
				t.Helper()
				if _, err := Commit(ctx, database, locationID, []Result{
					{Path: "/exports/" + name, FileName: name, FileExt: "jpg", Size: size, ModTime: time.Now(), FastHash: fastHash},
				}, 0); err != nil {
					t.Fatalf("Commit: %v", err)
				}
			}
			commit("a.jpg", "aaaaaaaaaaaaaaaa", 100)
			commit("b.jpg", "cccccccccccccccc", 300)
			old := mustGetLiveNode(t, database, "/exports/a.jpg").ID
			other := mustGetLiveNode(t, database, "/exports/b.jpg").ID
			if _, err := database.ExecInTx(ctx, `INSERT INTO node_location_suggestions
				(id, node_id, lat, lon, basis_node_id, basis_after_node_id, state, reviewed_by_user_id, reviewed_at) VALUES
				(1, ?1, 1, 1, ?2, NULL, 'REJECTED', ?3, 5),
				(2, ?2, 1, 1, ?1, NULL, 'REJECTED', ?3, 5),
				(3, ?2, 2, 2, ?2, ?1, 'REJECTED', ?3, 5),
				(4, ?1, 3, 3, ?2, NULL, 'CONFIRMED', ?3, 5),
				(5, ?1, 4, 4, ?2, NULL, 'NEEDS_REVIEW', NULL, NULL),
				(6, ?2, 4, 4, ?1, NULL, 'NEEDS_REVIEW', NULL, NULL)`, old, other, userID); err != nil {
				t.Fatal(err)
			}
			if archived {
				if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, old) }); err != nil {
					t.Fatal(err)
				}
			}

			commit("a.jpg", "bbbbbbbbbbbbbbbb", 200)
			successor, err := database.Reader.GetLatestNodeByPath(ctx, "/exports/a.jpg")
			if err != nil || successor.ID == old {
				t.Fatalf("successor = %+v, err %v", successor, err)
			}
			for id, want := range map[int64][3]int64{
				1: {successor.ID, other, 0}, 2: {other, successor.ID, 0},
				3: {other, other, successor.ID}, 4: {old, other, 0}, 5: {old, other, 0}, 6: {other, old, 0},
			} {
				s, err := database.Reader.GetLocationSuggestion(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if got := [3]int64{s.NodeID, s.BasisNodeID, s.BasisAfterNodeID.Int64}; got != want {
					t.Errorf("suggestion %d = %v, want %v", id, got, want)
				}
				if s.ExpiredAt.Valid != (s.State == "NEEDS_REVIEW") {
					t.Errorf("suggestion %d (%s) expired = %v", id, s.State, s.ExpiredAt.Valid)
				}
			}
		})
	}
}
