package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A device asserted a hash the server then disproved: it must not become a
// dedup key, or a re-import of the good file would be thrown away.
func TestInPlaceRewriteDropsADisprovedHash(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	disproved := strings.Repeat("c", 64)

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: "/tmp/disproved", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "00000000-0000-7000-8000-000000000085", StorageLocationID: sl.ID,
			FilePath: "/tmp/disproved/f.jpg", FileName: "f.jpg", FileExt: "jpg", FullHash: &disproved,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := RecordFullHashSource(ctx, q, node.ID, &disproved, HashSourceAgent); err != nil {
			return err
		}
		computed := strings.Repeat("d", 64)
		if _, err := q.RecordRehashMismatch(ctx, sqlcgen.RecordRehashMismatchParams{
			NodeID: node.ID, FullHash: disproved, RehashComputed: sql.NullString{String: computed, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: node.ID, SizeBytes: 2, MtimeUnix: 2,
		}); err != nil {
			return err
		}
		if _, err := q.GetMediaNodeByContentHash(ctx, &disproved); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("a disproved hash still answers dedup: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInPlaceRewritesKeepTheFirstFullHash(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	original := strings.Repeat("a", 64)
	rewritten := strings.Repeat("b", 64)

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: "/tmp/ingest_hash", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		insert := func(uuid, path string, fullHash *string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: sl.ID, FilePath: path, FileName: "f.jpg", FileExt: "jpg",
				FullHash: fullHash, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
		}
		node, err := insert("00000000-0000-7000-8000-000000000083", "/tmp/ingest_hash/f.jpg", &original)
		if err != nil {
			return err
		}

		rewrite := func() error {
			fast := "0123456789abcdef"
			return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
				ID: node.ID, SizeBytes: 2, MtimeUnix: 2, FastHash: &fast,
			})
		}
		if err := rewrite(); err != nil {
			return err
		}
		if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{ID: node.ID, FullHash: &rewritten}); err != nil {
			return err
		}
		if err := rewrite(); err != nil {
			return err
		}

		got, err := q.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			return err
		}
		if got.FullHash != nil || got.IngestFullHash == nil || *got.IngestFullHash != original {
			t.Errorf("after two rewrites full_hash = %v, ingest_full_hash = %v, want NULL and %s", got.FullHash, got.IngestFullHash, original)
		}

		if _, err := q.GetMediaNodeByFullHash(ctx, &original); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("GetMediaNodeByFullHash matched an ingest hash: %v", err)
		}
		hit, err := q.GetMediaNodeByContentHash(ctx, &original)
		if err != nil {
			return err
		}
		if hit.ID != node.ID {
			t.Errorf("content lookup got node %d, want %d", hit.ID, node.ID)
		}

		// A node holding the bytes now outranks one that only once did.
		holder, err := insert("00000000-0000-7000-8000-000000000084", "/tmp/ingest_hash/copy.jpg", &original)
		if err != nil {
			return err
		}
		hit, err = q.GetMediaNodeByContentHash(ctx, &original)
		if err != nil {
			return err
		}
		if hit.ID != holder.ID {
			t.Errorf("content lookup got node %d, want the full_hash holder %d", hit.ID, holder.ID)
		}

		// Non-live nodes never answer, through either column.
		for _, id := range []int64{node.ID, holder.ID} {
			if err := q.MarkNodeMissing(ctx, id); err != nil {
				return err
			}
		}
		if _, err := q.GetMediaNodeByContentHash(ctx, &original); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("content lookup matched a MISSING node: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
