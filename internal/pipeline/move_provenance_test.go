package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestMoveDetectionKeepsVerificationOnlyWithAFullHash: a move matched by full
// hash keeps SERVER, one matched by the sampled fast hash alone does not.
func TestMoveDetectionKeepsVerificationOnlyWithAFullHash(t *testing.T) {
	t.Parallel()
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, moved, want string
		verified          int
	}{
		{"full hash computed", hash, db.HashSourceServer, 1},
		{"fast hash only", "", db.HashSourceAgent, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := openTestDB(t)
			ctx := context.Background()
			archiveID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
			commit := func(path, full string) Stats {
				t.Helper()
				stats, err := Commit(ctx, database, archiveID, []Result{
					{Path: path, FileName: filepath.Base(path), FileExt: "mov", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee", FullHash: full},
				}, 0)
				if err != nil {
					t.Fatal(err)
				}
				return stats
			}
			commit("/archive/a.mov", hash)
			node := mustGetLiveNode(t, database, "/archive/a.mov")
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, node.ID) }); err != nil {
				t.Fatal(err)
			}
			if stats := commit("/archive/b.mov", tc.moved); stats.Moved != 1 {
				t.Fatalf("stats = %+v, want Moved=1", stats)
			}
			if src, fh := provenanceSource(t, database, node.ID); src != tc.want || fh != hash {
				t.Errorf("provenance = %s/%s, want %s/%s", src, fh, tc.want, hash)
			}
			assertPathHistory(t, database, node.ID, db.PathOriginScan, tc.verified)
		})
	}
}

// TestWatcherMoveWithoutFullHashWithdrawsVerification is the same rule on
// the watcher's own move path.
func TestWatcherMoveWithoutFullHashWithdrawsVerification(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldPath, newPath := filepath.Join(root, "old.txt"), filepath.Join(root, "new.txt")
	writeFile(t, oldPath, "renamed content")
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	deps.FullHashPolicy = "always"
	loc := storage.Location{ID: locationID, Name: "rebase-test", RootPath: root, Tier: "TIER2_EXPORTS"}
	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatal(err)
	}
	waitJobDone(t, database, jobID)
	node := mustGetLiveNode(t, database, oldPath)
	if src, _ := provenanceSource(t, database, node.ID); src != db.HashSourceServer {
		t.Fatalf("precondition: provenance = %s, want SERVER", src)
	}

	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	deps.FullHashPolicy = "never"
	result, err := processFile(ctx, deps, loc, indexer.Record{Path: newPath, Size: info.Size(), ModTime: info.ModTime()}, false)
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := NewWatcherSupervisor(deps, nil).rebaseIfMoved(ctx, loc, result); err != nil || !moved {
		t.Fatalf("rebaseIfMoved = %v, %v; want a move", moved, err)
	}
	if src, _ := provenanceSource(t, database, node.ID); src != db.HashSourceAgent {
		t.Errorf("provenance = %s, want AGENT", src)
	}
	assertPathHistory(t, database, node.ID, db.PathOriginWatcher, 0)
}

// TestContradictedHashAfterAnUnverifiedMoveIsAContentChange: the server had
// computed the moved node's hash itself, so a scan that reads other bytes at
// the new path versions the node instead of letting it adopt their hash and
// vouch for caches derived from the original.
func TestContradictedHashAfterAnUnverifiedMoveIsAContentChange(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	archiveID := seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)
	result := func(hash string) []Result {
		return []Result{{Path: "/archive/a.mov", FileName: "a.mov", FileExt: "mov", Size: 77, ModTime: time.Now(), FastHash: "eeeeeeeeeeeeeeee", FullHash: hash}}
	}
	if _, err := Commit(ctx, database, archiveID, result(strings.Repeat("a", 64)), 0); err != nil {
		t.Fatal(err)
	}
	node := mustGetLiveNode(t, database, "/archive/a.mov")
	// Twice: a second move before the re-hash must not forget it.
	for range 2 {
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkFullHashUnverified(ctx, node.ID) }); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := Commit(ctx, database, archiveID, result(strings.Repeat("b", 64)), 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.VersionCollisions != 1 {
		t.Errorf("stats = %+v, want VersionCollisions=1", stats)
	}
	if live := mustGetLiveNode(t, database, "/archive/a.mov"); live.ID == node.ID {
		t.Error("the node adopted the hash of bytes that contradict its server-computed one")
	}
}
