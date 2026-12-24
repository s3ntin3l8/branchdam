package pipeline

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestScanSweepExcludesSkippedSubtrees: a subdirectory the walk could not
// read is not evidence that its files are gone (#1512). The siblings named
// "locked-sibling" and "lockedx" prove the exclusion matches whole path
// components, and the non-UTF-8 name proves it matches bytes.
func TestScanSweepExcludesSkippedSubtrees(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	const latin1Dir = "caf\xe9"
	kept := []string{"keep.txt", "locked/a.txt", "locked/deep/b.txt", "single.txt", latin1Dir + "/c.txt"}
	gone := []string{"gone.txt", "locked-sibling/d.txt", "lockedx"}
	for _, name := range append(append([]string{}, kept...), gone...) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "content of "+name)
	}
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 1): %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" || job.LastError.Valid {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}
	waitForNextSecond(t)

	deps.WalkFn = func(_ context.Context, _ string, onFile func(indexer.Record) error, onSkip func(string, bool, error)) error {
		onSkip(filepath.Join(root, "locked"), true, fs.ErrPermission)
		onSkip(filepath.Join(root, latin1Dir), true, fs.ErrPermission)
		onSkip(filepath.Join(root, "single.txt"), false, fs.ErrPermission)
		path := filepath.Join(root, "keep.txt")
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		return onFile(indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	}
	jobID2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan (pass 2): %v", err)
	}
	job := waitJobDone(t, database, jobID2)
	if job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if !strings.Contains(job.LastError.String, "unreadable directories: 2, unreadable files: 1 ") {
		t.Errorf("last_error = %v, want the unreadable-directories warning", job.LastError)
	}
	for _, name := range kept {
		if got := mustGetLiveNode(t, database, filepath.Join(root, name)); got.LifecycleState != "ACTIVE" {
			t.Errorf("%q = %q, want ACTIVE", name, got.LifecycleState)
		}
	}
	for _, name := range gone {
		if got := mustGetLiveNode(t, database, filepath.Join(root, name)); got.LifecycleState != "MISSING" {
			t.Errorf("%q = %q, want MISSING", name, got.LifecycleState)
		}
	}
}

func TestKeepSkippedDropsOnlyCoveredCopies(t *testing.T) {
	t.Parallel()
	var skipped skippedPaths
	skipped.add("/a/b", true, fs.ErrPermission)
	copies := duplicateSweep{"/a/b": {}, "/a/b/file": {}, "/a/bc/file": {}}
	copies.keepSkipped(skipped)
	if _, ok := copies["/a/bc/file"]; !ok || len(copies) != 1 {
		t.Fatalf("copies = %v, want only /a/bc/file left to mark missing", copies)
	}
}
