package prune

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// plannedCandidate seeds a Tier-1 cache file with a verified Tier-3 master,
// with node rows matching the files on disk, and returns what Plan would.
func plannedCandidate(t *testing.T) (*db.DB, *storage.Guard, Candidate) {
	t.Helper()
	database := openTestDB(t)
	root, tier3Root := t.TempDir(), t.TempDir()
	tier1ID := seedLocation(t, database, "t1", root, "TIER1_LOCAL_SCRATCH", false, true)
	tier3ID := seedLocation(t, database, "t3", tier3Root, "TIER3_MASTER_ARCHIVE", true, false)

	seed := func(locationID int64, path string, fullHash *string) sqlcgen.MediaNode {
		if err := os.WriteFile(path, []byte("content"), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		if err := os.Chtimes(path, time.Unix(oldMtime, 0), time.Unix(oldMtime, 0)); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
		return seedNode(t, database, nodeSpec{
			locationID: locationID, path: path, sizeBytes: 7, mtimeUnix: oldMtime, fullHash: fullHash,
		})
	}
	master := seed(tier3ID, filepath.Join(tier3Root, "master.jpg"), hash64("master"))
	node := seed(tier1ID, filepath.Join(root, "a.jpg"), nil)
	seedEdge(t, database, master.ID, node.ID, "AUTO_ACCEPTED")

	planned, err := Plan(context.Background(), database.Reader, tier1ID, cutoffUnix)
	if err != nil || len(planned) != 1 {
		t.Fatalf("Plan = %+v, %v; want one candidate", planned, err)
	}
	guard := storage.NewGuard([]storage.Location{{ID: tier1ID, Name: "t1", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"}})
	return database, guard, planned[0]
}

func assertRefused(t *testing.T, database *db.DB, results []Result, id int64, wantState, wantPath string) {
	t.Helper()
	if len(results) != 1 || results[0].Purged || results[0].Gone || !errors.Is(results[0].Err, ErrNoLongerEligible) {
		t.Fatalf("results = %+v, want a single ErrNoLongerEligible", results)
	}
	after, err := database.Reader.GetMediaNodeByID(context.Background(), id)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if after.LifecycleState != wantState || after.FilePath != wantPath {
		t.Errorf("node = %s at %s, want %s at %s", after.LifecycleState, after.FilePath, wantState, wantPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Errorf("file at %s: %v, want it untouched", wantPath, err)
	}
}

// A rename that lands before the disk check makes the planned path look
// vanished; one that lands after it leaves nothing to tell from the disk.
func TestExecuteAbortsWhenTheCandidateIsRebased(t *testing.T) {
	for _, beforeVerify := range []bool{true, false} {
		name := "after disk check"
		if beforeVerify {
			name = "before disk check"
		}
		t.Run(name, func(t *testing.T) {
			database, guard, c := plannedCandidate(t)
			newPath := filepath.Join(filepath.Dir(c.FilePath), "b.jpg")
			afterVerify := func() {}
			if beforeVerify {
				rebaseCandidate(t, database, c, newPath)
			} else {
				afterVerify = func() { rebaseCandidate(t, database, c, newPath) }
			}
			results := execute(context.Background(), database, guard, []Candidate{c}, cutoffUnix, afterVerify)
			assertRefused(t, database, results, c.NodeID, "ACTIVE", newPath)
		})
	}
}

func rebaseCandidate(t *testing.T, database *db.DB, c Candidate, newPath string) {
	t.Helper()
	if err := os.Rename(c.FilePath, newPath); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := database.ExecInTx(context.Background(),
		"UPDATE media_nodes SET file_path = ? WHERE id = ?", newPath, c.NodeID); err != nil {
		t.Fatalf("rebase: %v", err)
	}
}

func TestExecuteAbortsWhenTheCandidateIsTrashed(t *testing.T) {
	database, guard, c := plannedCandidate(t)
	results := execute(context.Background(), database, guard, []Candidate{c}, cutoffUnix, func() {
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkNodeTrashed(context.Background(), c.NodeID)
		}); err != nil {
			t.Errorf("trash: %v", err)
		}
	})
	assertRefused(t, database, results, c.NodeID, "TRASHED", c.FilePath)
}

// The final write must not overwrite a row that changed after the re-read.
func TestMarkPruneCandidateMissingIsConditional(t *testing.T) {
	database, _, c := plannedCandidate(t)
	params := sqlcgen.MarkPruneCandidateMissingParams{
		ID: c.NodeID, FilePath: c.FilePath, SizeBytes: c.SizeBytes, MtimeUnix: c.MtimeUnix,
	}
	stale := params
	stale.FilePath += ".old"
	for _, tc := range []struct {
		params sqlcgen.MarkPruneCandidateMissingParams
		want   int64
	}{{stale, 0}, {params, 1}, {params, 1}} {
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			n, err := q.MarkPruneCandidateMissing(context.Background(), tc.params)
			if err == nil && n != tc.want {
				t.Errorf("rows = %d, want %d (%+v)", n, tc.want, tc.params)
			}
			return err
		}); err != nil {
			t.Fatalf("MarkPruneCandidateMissing: %v", err)
		}
	}
}
