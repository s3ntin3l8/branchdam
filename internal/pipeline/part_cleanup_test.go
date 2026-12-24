package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestCleanupStalePartFiles(t *testing.T) {
	// Serial: freezes the process-wide clock, so no t.Parallel.
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock.Freeze(now)
	defer clock.Unfreeze()

	rwRoot := t.TempDir()
	roRoot := t.TempDir()

	stalePart := filepath.Join(rwRoot, "sub", "stale.jpg.part")
	freshPart := filepath.Join(rwRoot, "fresh.jpg.part")
	realFile := filepath.Join(rwRoot, "real.jpg")
	trashPart := filepath.Join(rwRoot, ".trash", "trashed.jpg.part")
	roPart := filepath.Join(roRoot, "readonly.jpg.part")

	for _, p := range []string{stalePart, freshPart, realFile, trashPart, roPart} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldTime := now.Add(-25 * time.Hour)
	recentTime := now.Add(-2 * time.Hour)
	for _, p := range []string{stalePart, realFile, trashPart, roPart} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(freshPart, recentTime, recentTime); err != nil {
		t.Fatal(err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: 1, Name: "Archive", RootPath: rwRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: false},
		{ID: 2, Name: "ReadOnly", RootPath: roRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
		{ID: 3, Name: "Virtual", RootPath: "/virtual/ns", Tier: "TIER1_WORK", ReadOnly: true, IsVirtual: true},
	})

	removed := CleanupStalePartFiles(context.Background(), guard, 24*time.Hour, nil)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}

	if _, err := os.Stat(stalePart); !os.IsNotExist(err) {
		t.Fatalf("stalePart still exists: %v", err)
	}
	for _, keep := range []string{freshPart, realFile, trashPart, roPart} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain, got err: %v", keep, err)
		}
	}
}
