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
		origFast := "1111222233334444"
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "00000000-0000-7000-8000-000000000085", StorageLocationID: sl.ID,
			FilePath: "/tmp/disproved/f.jpg", FileName: "f.jpg", FileExt: "jpg",
			SizeBytes: 100, FastHash: &origFast, FullHash: &disproved,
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
		newFast := "5555666677778888"
		if err := q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: node.ID, SizeBytes: 2, MtimeUnix: 2, FastHash: &newFast,
		}); err != nil {
			return err
		}
		if _, err := q.GetMediaNodeByContentHash(ctx, &disproved); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("a disproved hash still answers dedup: %v", err)
		}
		got, err := q.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			return err
		}
		if got.IngestFastHash != nil || got.IngestSizeBytes.Valid {
			t.Errorf("a disproved hash must not keep ingest_fast_hash/ingest_size_bytes: got (%v, %v)", got.IngestFastHash, got.IngestSizeBytes)
		}
		hit, err := q.HasLiveNodeByFastHash(ctx, sqlcgen.HasLiveNodeByFastHashParams{
			FastHash: origFast, SizeBytes: 100,
		})
		if err != nil {
			return err
		}
		if hit {
			t.Errorf("HasLiveNodeByFastHash matched a disproved node's old fast_hash")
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
		origFast := "aaaa1111bbbb2222"
		insert := func(uuid, path string, fullHash *string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: sl.ID, FilePath: path, FileName: "f.jpg", FileExt: "jpg",
				SizeBytes: 100, FastHash: &origFast, FullHash: fullHash, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
		}
		node, err := insert("00000000-0000-7000-8000-000000000083", "/tmp/ingest_hash/f.jpg", &original)
		if err != nil {
			return err
		}

		rewrite := func(fast string, size int64) error {
			return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
				ID: node.ID, SizeBytes: size, MtimeUnix: 2, FastHash: &fast,
			})
		}
		if err := rewrite("0123456789abcdef", 200); err != nil {
			return err
		}
		if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{ID: node.ID, FullHash: &rewritten}); err != nil {
			return err
		}
		if err := rewrite("fedcba9876543210", 300); err != nil {
			return err
		}

		got, err := q.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			return err
		}
		if got.FullHash != nil || got.IngestFullHash == nil || *got.IngestFullHash != original {
			t.Errorf("after two rewrites full_hash = %v, ingest_full_hash = %v, want NULL and %s", got.FullHash, got.IngestFullHash, original)
		}
		if got.IngestFastHash == nil || *got.IngestFastHash != origFast || !got.IngestSizeBytes.Valid || got.IngestSizeBytes.Int64 != 100 {
			t.Errorf("after two rewrites ingest_fast_hash = %v, ingest_size_bytes = %v, want %s and 100", got.IngestFastHash, got.IngestSizeBytes, origFast)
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

func TestInPlaceRewriteWithNullFullHashLeavesIngestColumnsNull(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: "/tmp/ingest_shallow", Tier: "TIER1_LOCAL_SCRATCH",
		})
		if err != nil {
			return err
		}
		origFast := "aaaa1111bbbb2222"
		newFast := "0123456789abcdef"
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "00000000-0000-7000-8000-000000000086", StorageLocationID: sl.ID,
			FilePath: "/tmp/ingest_shallow/f.jpg", FileName: "f.jpg", FileExt: "jpg",
			SizeBytes: 100, FastHash: &origFast, FullHash: nil,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		if err := q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: node.ID, SizeBytes: 200, MtimeUnix: 2, FastHash: &newFast,
		}); err != nil {
			return err
		}

		got, err := q.GetMediaNodeByID(ctx, node.ID)
		if err != nil {
			return err
		}
		if got.IngestFullHash != nil || got.IngestFastHash != nil || got.IngestSizeBytes.Valid {
			t.Errorf("shallow rewrite must leave all ingest columns NULL, got (%v, %v, %v)", got.IngestFullHash, got.IngestFastHash, got.IngestSizeBytes)
		}

		hitOrig, err := q.HasLiveNodeByFastHash(ctx, sqlcgen.HasLiveNodeByFastHashParams{
			FastHash: origFast, SizeBytes: 100,
		})
		if err != nil {
			return err
		}
		if hitOrig {
			t.Errorf("HasLiveNodeByFastHash matched old fast_hash on a shallow node rewrite")
		}

		hitNew, err := q.HasLiveNodeByFastHash(ctx, sqlcgen.HasLiveNodeByFastHashParams{
			FastHash: newFast, SizeBytes: 200,
		})
		if err != nil {
			return err
		}
		if !hitNew {
			t.Errorf("HasLiveNodeByFastHash did not match new fast_hash after shallow node rewrite")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
