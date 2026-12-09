package prune

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A rewritten Tier-3 master keeps its old hash in ingest_full_hash, and the
// SERVER provenance row for that value is still there. Neither proves the
// bytes on disk, so the proxy must not be prunable.
func TestPlanIgnoresIngestFullHash(t *testing.T) {
	database := openTestDB(t)
	tier1ID := seedLocation(t, database, "t1", t.TempDir(), "TIER1_LOCAL_SCRATCH", false, true)
	tier3ID := seedLocation(t, database, "t3", t.TempDir(), "TIER3_MASTER_ARCHIVE", false, false)

	master := seedNode(t, database, nodeSpec{locationID: tier3ID, path: "/archive/master.jpg", mtimeUnix: oldMtime, fullHash: hash64("aa")})
	proxy := seedNode(t, database, nodeSpec{locationID: tier1ID, path: "/scratch/proxy.jpg", mtimeUnix: oldMtime})
	seedEdge(t, database, master.ID, proxy.ID, "AUTO_ACCEPTED")

	plan := func() int {
		t.Helper()
		got, err := Plan(context.Background(), database.Reader, tier1ID, cutoffUnix)
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		return len(got)
	}
	if got := plan(); got != 1 {
		t.Fatalf("before the rewrite: %d candidates, want 1", got)
	}

	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.RefreshMediaNodeAfterInPlaceWrite(context.Background(), sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: master.ID, SizeBytes: 200, MtimeUnix: oldMtime,
		})
	}); err != nil {
		t.Fatal(err)
	}

	if got := plan(); got != 0 {
		t.Fatalf("with only ingest_full_hash on the master: %d candidates, want 0", got)
	}
}
