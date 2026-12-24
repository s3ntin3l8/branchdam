package db

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A repeated move from the same old path keeps one row, which describes the
// latest move rather than the first.
func TestRecordNodePathHistoryRepeatedMoveReplacesOrigin(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'm', '/m', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'n1', 1, '/m/new', 'new')`,
	} {
		if _, err := database.writer.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(clock.Unfreeze)
	record := func(at int64, origin PathOrigin, verified bool) {
		t.Helper()
		clock.Freeze(time.Unix(at, 0))
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			return RecordNodePathHistory(ctx, q, 1, "/m/old", "/m/new", origin, verified)
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(1000, PathOriginScan, false)
	record(2000, PathOriginWatcher, true)

	var rows, replacedAt, verified int64
	var origin string
	if err := database.writer.QueryRowContext(ctx, `SELECT count(*), max(replaced_at), max(origin), max(verified)
		FROM node_path_history WHERE node_id = 1`).Scan(&rows, &replacedAt, &origin, &verified); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || replacedAt != 2000 || origin != "watcher" || verified != 1 {
		t.Fatalf("rows, replaced_at, origin, verified = %d, %d, %q, %d; want 1, 2000, \"watcher\", 1",
			rows, replacedAt, origin, verified)
	}
}
