package prune

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestPlanWaitsForRehashOfADowngradedMaster: a master downgraded the way
// migration 00125 downgrades it (#1578) authorises no purge until
// internal/rehash has read its bytes and matched them.
func TestPlanWaitsForRehashOfADowngradedMaster(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	root := t.TempDir()
	archive, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tier1ID := seedLocation(t, database, "t1", root, "TIER1_LOCAL_SCRATCH", false, true)
	tier3ID := seedLocation(t, database, "t3", archive, "TIER3_MASTER_ARCHIVE", true, false)

	masterPath := filepath.Join(archive, "master.jpg")
	if err := os.WriteFile(masterPath, []byte("master bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(masterPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(masterPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	full, err := hashing.FullHash(f)
	if err != nil {
		t.Fatal(err)
	}
	master := seedNode(t, database, nodeSpec{locationID: tier3ID, path: masterPath, sizeBytes: info.Size(), mtimeUnix: info.ModTime().Unix(), fullHash: &full})
	proxy := seedNode(t, database, nodeSpec{locationID: tier1ID, path: filepath.Join(root, "proxy.jpg"), mtimeUnix: oldMtime})
	seedEdge(t, database, master.ID, proxy.ID, "AUTO_ACCEPTED")

	candidates := func() int {
		t.Helper()
		got, err := Plan(ctx, database.Reader, tier1ID, cutoffUnix)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := candidates(); n != 1 {
		t.Fatalf("precondition: %d candidates, want 1", n)
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkFullHashUnverified(ctx, master.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if n := candidates(); n != 0 {
		t.Fatalf("downgraded master: %d candidates, want 0", n)
	}

	guard := storage.NewGuard([]storage.Location{{ID: tier3ID, Name: "t3", RootPath: archive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}})
	if _, err := rehash.NewWorker(database, guard, nil).ProcessBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if n := candidates(); n != 1 {
		t.Fatalf("after rehash: %d candidates, want 1", n)
	}
}
