package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestBackfillFilenameStems(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()
	fixtures := []struct {
		name string
		old  sql.NullString
		want sql.NullString
	}{
		{"x_edit_1.jpg", sql.NullString{String: "x_edit_1", Valid: true}, sql.NullString{String: "x", Valid: true}},
		{"x 2.jpg", sql.NullString{String: "x 2", Valid: true}, sql.NullString{String: "x", Valid: true}},
		{"x 3.jpg", sql.NullString{}, sql.NullString{}},
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		// A full page of correct rows must not end the backfill early.
		for i := range filenameStemBatchSize + len(fixtures) {
			name := fmt.Sprintf("photo_%04d.jpg", i)
			stem := sql.NullString{String: fmt.Sprintf("photo_%04d", i), Valid: true}
			if i >= filenameStemBatchSize {
				f := fixtures[i-filenameStemBatchSize]
				name, stem = f.name, f.old
			}
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("00000000-0000-7000-8000-%012d", i), StorageLocationID: loc.ID,
				FileName: name, FilePath: "/archive/" + name, FilenameStem: stem,
				FileExt: "jpg", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed filename stems: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if n, err := database.BackfillFilenameStems(canceled); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled backfill = %d, %v, want 0 and context.Canceled", n, err)
	}
	if n, err := database.BackfillFilenameStems(ctx); n != 2 || err != nil {
		t.Fatalf("backfill = %d, %v, want 2 updates", n, err)
	}
	for _, f := range fixtures {
		row, err := database.Reader.GetLiveNodeByPath(ctx, "/archive/"+f.name)
		if err != nil || row.FilenameStem != f.want {
			t.Errorf("stored stem for %q = %+v, %v, want %+v", f.name, row.FilenameStem, err, f.want)
		}
	}
	if n, err := database.BackfillFilenameStems(ctx); n != 0 || err != nil {
		t.Fatalf("second backfill = %d, %v, want no updates", n, err)
	}
}
