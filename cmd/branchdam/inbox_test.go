package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
)

// TestInboxIsNeverWatchedSweptOrPruned: whatever the config asks for.
func TestInboxIsNeverWatchedSweptOrPruned(t *testing.T) {
	cfg := []config.StorageLocation{{
		Name: "box", RootPath: "/box", Tier: "TIER1_LOCAL_SCRATCH",
		Inbox: true, Watch: true, Sweep: true, Prunable: true, CacheTTLHours: 1,
	}}
	if w, s := watchedFromConfig(cfg), sweptFromConfig(cfg); len(w) != 0 || len(s) != 0 {
		t.Fatalf("watched %+v, swept %+v, want neither", w, s)
	}
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "seed-inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := seedStorageLocations(ctx, database, cfg); err != nil {
		t.Fatal(err)
	}
	row, err := database.Reader.GetStorageLocationByPath(ctx, "/box")
	if err != nil {
		t.Fatal(err)
	}
	if row.Inbox != 1 || row.Prunable != 0 || row.CacheTtlHours != 0 {
		t.Fatalf("row = %+v, want inbox, not prunable, no TTL", row)
	}
}
