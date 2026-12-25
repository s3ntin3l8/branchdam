package pipeline_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// TestStorageHealthReportsUnwatchedDirectories covers the path from the
// watch's report to the storage-health route: the initial count plus the
// directories that failed later.
func TestStorageHealthReportsUnwatchedDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "unwatched.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	root := t.TempDir()
	var locID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "watched", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		locID = loc.ID
		return err
	}); err != nil {
		t.Fatalf("seed location: %v", err)
	}

	super := pipeline.NewWatcherSupervisor(pipeline.ScanDeps{DB: database}, nil)
	reported := make(chan struct{})
	later := make(chan struct{})
	pipeline.SetWatchFn(super, func(ctx context.Context, _ string, _ time.Duration, _ *slog.Logger,
		_ func(indexer.Record) error, _ func(string) error, _ func(error), onReady func(int), onUnwatched func(int)) error {
		onReady(3)
		close(reported)
		select {
		case <-later:
			onUnwatched(2)
			later <- struct{}{}
		case <-ctx.Done():
		}
		<-ctx.Done()
		return ctx.Err()
	})

	watchCtx, cancel := context.WithCancel(ctx)
	super.Start(watchCtx, []storage.Location{{ID: locID, Name: "watched", RootPath: root, Tier: "TIER2_EXPORTS"}}, time.Millisecond)
	t.Cleanup(func() {
		cancel()
		super.Wait()
	})
	handler := httpapi.New(httpapi.Deps{Config: &config.Config{}, DB: database, Watcher: super, Version: "test"}).Handler()

	check := func(want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/storage-health", nil)
		req.Header.Set("X-Authentik-Username", "tester")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var got struct {
			Locations []struct {
				ID                   int64 `json:"id"`
				UnwatchedDirectories int   `json:"unwatchedDirectories"`
			} `json:"locations"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(got.Locations) != 1 || got.Locations[0].ID != locID || got.Locations[0].UnwatchedDirectories != want {
			t.Fatalf("locations = %+v, want unwatchedDirectories %d for location %d", got.Locations, want, locID)
		}
	}
	wait := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(testutil.Timeout(t, 10*time.Second)):
			t.Fatal("watch never reported")
		}
	}

	wait(reported)
	check(3)
	later <- struct{}{}
	wait(later)
	check(5)
}
