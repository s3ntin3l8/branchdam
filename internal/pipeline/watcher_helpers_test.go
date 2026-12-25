package pipeline

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// startWatching starts super on loc and returns once the watch has installed
// its watches, so every change the caller makes afterwards is reported. It
// observes onReady by wrapping the supervisor's watchFn.
func startWatching(t *testing.T, ctx context.Context, super *WatcherSupervisor, loc storage.Location, debounce time.Duration) {
	t.Helper()
	ready := make(chan struct{})
	var once sync.Once
	watch := super.watchFn
	super.watchFn = func(ctx context.Context, root string, debounce time.Duration, log *slog.Logger,
		onEvent func(indexer.Record) error, onRemove func(string) error, onOverflow func(error), onReady func(int), onUnwatched func(int)) error {
		return watch(ctx, root, debounce, log, onEvent, onRemove, onOverflow, func(unwatched int) {
			if onReady != nil {
				onReady(unwatched)
			}
			once.Do(func() { close(ready) })
		}, onUnwatched)
	}
	super.Start(ctx, []storage.Location{loc}, debounce)
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("watch never became ready")
	}
}

// waitForWatchedDir writes a probe file into dir, a directory created after
// the watch started, and waits until it is indexed. That proves dir is
// watched: the probe is found by the walk that follows the watch add, or
// reported by the watch itself.
func waitForWatchedDir(t *testing.T, database *db.DB, dir string) {
	t.Helper()
	probe := filepath.Join(dir, "probe.txt")
	if err := writeFileToDisk(probe, "watch probe for "+dir); err != nil {
		t.Fatalf("write probe: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		n, err := database.Reader.GetLiveNodeByPath(context.Background(), probe)
		return err == nil && n.LifecycleState == "ACTIVE"
	})
}
