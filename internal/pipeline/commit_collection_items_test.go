package pipeline

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Superseding a node carries its hand-picked collection items to the
// successor (#998).
func TestCommit_VersionCollisionCarriesCollectionItems(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	commit := func(fastHash string, size int64) {
		t.Helper()
		if _, err := Commit(ctx, database, locationID, []Result{
			{Path: "/exports/render.jpg", FileName: "render.jpg", FileExt: "jpg", Size: size, ModTime: time.Now(), FastHash: fastHash},
		}, 0); err != nil {
			t.Fatalf("Commit: %v", err)
		}
	}
	commit("aaaaaaaaaaaaaaaa", 100)
	old := mustGetLiveNode(t, database, "/exports/render.jpg")

	userID := seedAttributionUser(t, database, "alice", "alice-uid")
	var collectionID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		col, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{UserID: userID, Name: "Picks", QueryJson: "{}"})
		if err != nil {
			return err
		}
		collectionID = col.ID
		_, err = q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: col.ID, NodeID: old.ID, Mode: "INCLUDE", AddedByUserID: userID,
		})
		return err
	}); err != nil {
		t.Fatalf("seed collection: %v", err)
	}
	commit("bbbbbbbbbbbbbbbb", 200)
	successor := mustGetLiveNode(t, database, "/exports/render.jpg")
	if successor.ID == old.ID {
		t.Fatal("no successor node was inserted")
	}

	rows, err := database.Reader.ListMediaNodes(ctx, sqlcgen.ListMediaNodesParams{
		Limit: 10, HandPickedOnly: true, Collection: sql.NullInt64{Int64: collectionID, Valid: true}, Sort: "newest",
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].MediaNode.ID != successor.ID {
		t.Fatalf("hand-picked rows = %+v, want only successor %d", rows, successor.ID)
	}
	col, err := database.Reader.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: collectionID, UserID: userID})
	if err != nil {
		t.Fatalf("get collection: %v", err)
	}
	if col.IncludedCount != 1 {
		t.Errorf("includedCount = %d, want 1 (the superseded node is not counted)", col.IncludedCount)
	}
}

// The other supersede site: a new file at a path whose ARCHIVED row has no
// successor supersedes it, and the ACTIVE node takes over the items.
func TestCommit_SuccessorOfArchivedRowCarriesCollectionItems(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database := openTestDB(t)
	locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
	userID := seedAttributionUser(t, database, "alice", "alice-uid")
	commit := func(fastHash string, size int64) {
		t.Helper()
		if _, err := Commit(ctx, database, locationID, []Result{
			{Path: "/exports/kept.jpg", FileName: "kept.jpg", FileExt: "jpg", Size: size, ModTime: time.Now(), FastHash: fastHash},
		}, 0); err != nil {
			t.Fatalf("Commit: %v", err)
		}
	}
	commit("cccccccccccccccc", 100)
	old := mustGetLiveNode(t, database, "/exports/kept.jpg")
	var collectionID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		col, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{UserID: userID, Name: "Picks", QueryJson: "{}"})
		if err != nil {
			return err
		}
		collectionID = col.ID
		if _, err := q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: col.ID, NodeID: old.ID, Mode: "EXCLUDE", AddedByUserID: userID,
		}); err != nil {
			return err
		}
		return q.ArchiveMediaNode(ctx, old.ID)
	}); err != nil {
		t.Fatalf("seed collection: %v", err)
	}

	commit("dddddddddddddddd", 200)
	col, err := database.Reader.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: collectionID, UserID: userID})
	if err != nil {
		t.Fatalf("get collection: %v", err)
	}
	if col.ExcludedCount != 1 {
		t.Errorf("excludedCount = %d, want 1 (the successor's row)", col.ExcludedCount)
	}
}
