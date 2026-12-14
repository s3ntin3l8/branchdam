package db

import (
	"context"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestListNodeCountsByLocationUsesCoveringIndex enforces that
// ListNodeCountsByLocation keeps using ix_media_nodes_location_size as a
// covering index scan. The query's `WHERE lifecycle_state <> 'ARCHIVED'` must
// stay textually equivalent to the partial index's predicate; rewriting or
// dropping it silently falls back to scanning ix_media_nodes_location with
// per-row table lookups.
func TestListNodeCountsByLocationUsesCoveringIndex(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     "seed_loc_counts",
			RootPath: "/tmp/seed_loc_counts",
			Tier:     "PROJECTS",
		})
		if err != nil {
			return err
		}
		states := []string{"ACTIVE", "HIDDEN", "TRASHED", "ARCHIVED"}
		for i, st := range states {
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuidForIndex(i),
				StorageLocationID: sl.ID,
				FilePath:          "/tmp/seed_loc_counts/file" + string(rune('0'+i)) + ".jpg",
				FileName:          "file.jpg",
				FileExt:           "jpg",
				SizeBytes:         int64(100 * (i + 1)),
				MtimeUnix:         1,
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    st,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed media_nodes: %v", err)
	}

	var indexName string
	if err := database.reader.QueryRow(
		"SELECT name FROM sqlite_master WHERE type='index' AND name=?",
		"ix_media_nodes_location_size",
	).Scan(&indexName); err != nil {
		t.Fatalf("ix_media_nodes_location_size not found: %v", err)
	}

	query := extractNamedQuery(t, "queries/storage_locations.sql", "ListNodeCountsByLocation")
	rows, err := database.reader.Query("EXPLAIN QUERY PLAN " + query)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan query plan row: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}

	got := plan.String()
	const want = "SCAN media_nodes USING COVERING INDEX ix_media_nodes_location_size"
	if !strings.Contains(got, want) {
		t.Errorf("query plan does not contain %q:\n%s", want, got)
	}
}
