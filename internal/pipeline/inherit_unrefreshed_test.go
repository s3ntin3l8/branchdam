package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

var errRefreshDown = errors.New("refresh down")

// failRefresh makes the post-write refresh fail after running before.
func failRefresh(t *testing.T, before func()) {
	t.Helper()
	refreshAfterWrite = func(context.Context, *db.DB, *storage.Guard, sqlcgen.MediaNode) error {
		if before != nil {
			before()
		}
		return errRefreshDown
	}
	t.Cleanup(func() { refreshAfterWrite = RefreshNodeAfterInPlaceWrite })
}

func (r *rewriteRace) inheritErr(t *testing.T) error {
	t.Helper()
	_, err := InheritMetadataResult(context.Background(), r.deps.InheritDeps(), r.child.ID)
	if err == nil {
		t.Fatal("InheritMetadataResult succeeded, want an error")
	}
	return err
}

func (r *rewriteRace) assertVersionedByExternalChange(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(r.child.FilePath, []byte("edited by someone else\n"), 0o644); err != nil {
		t.Fatalf("edit child: %v", err)
	}
	r.commit(t, r.hash(t, r.child.FilePath))
	node, err := r.database.Reader.GetLiveNodeByPath(context.Background(), r.child.FilePath)
	if err != nil {
		t.Fatalf("get live child: %v", err)
	}
	if node.ID == r.child.ID {
		t.Error("an external change did not version the node")
	}
}

// Serial: these replace PATH and package hooks.
func TestCommitAfterFailedRefreshKeepsNode(t *testing.T) {
	r := newRewriteRace(t)
	failRefresh(t, nil)
	var refreshErr *ErrPostWriteRefreshFailed
	if err := r.inheritErr(t); !errors.As(err, &refreshErr) {
		t.Fatalf("err = %v, want ErrPostWriteRefreshFailed", err)
	}
	r.commit(t, r.hash(t, r.child.FilePath))
	r.assertChildUnchanged(t)
	if inPlaceRewrites.unrefreshed(r.child.FilePath) != nil {
		t.Error("the unrefreshed write outlived the refresh")
	}
	r.assertVersionedByExternalChange(t)
}

func TestCommitAfterWriteErrorThatReplacedFileKeepsNode(t *testing.T) {
	for name, refreshFails := range map[string]bool{"refreshed": false, "refresh fails too": true} {
		t.Run(name, func(t *testing.T) {
			r := newRewriteRace(t)
			t.Setenv("EXIFTOOL_FAIL_AFTER_WRITE", "1")
			if refreshFails {
				failRefresh(t, nil)
			}
			// Callers retry the refresh on this error type.
			var refreshErr *ErrPostWriteRefreshFailed
			if err := r.inheritErr(t); errors.As(err, &refreshErr) != refreshFails {
				t.Fatalf("err = %v, want ErrPostWriteRefreshFailed: %v", err, refreshFails)
			}
			r.commit(t, r.hash(t, r.child.FilePath))
			r.assertChildUnchanged(t)
			r.assertVersionedByExternalChange(t)
		})
	}
}

// A change by another program between the failed refresh and the next read is
// not the server's write.
func TestExternalChangeAfterFailedRefreshVersionsNode(t *testing.T) {
	r := newRewriteRace(t)
	failRefresh(t, nil)
	_ = r.inheritErr(t)
	r.assertVersionedByExternalChange(t)
}

// An edit after the write, while the refresh is still failing, is not the
// server's write either.
func TestExternalChangeDuringFailedRefreshVersionsNode(t *testing.T) {
	r := newRewriteRace(t)
	failRefresh(t, func() {
		if err := os.WriteFile(r.child.FilePath, []byte("edited by someone else\n"), 0o644); err != nil {
			t.Fatalf("edit child: %v", err)
		}
	})
	_ = r.inheritErr(t)
	r.commit(t, r.hash(t, r.child.FilePath))
	node, err := r.database.Reader.GetLiveNodeByPath(context.Background(), r.child.FilePath)
	if err != nil {
		t.Fatalf("get live child: %v", err)
	}
	if node.ID == r.child.ID {
		t.Error("an external change did not version the node")
	}
}

// A write fails without replacing the file while another program edits it and
// keeps its metadata, which already names the parent.
func TestExternalChangeDuringFailedWriteVersionsNode(t *testing.T) {
	r := newRewriteRace(t)
	ctx := context.Background()
	edges, err := r.database.Reader.ListEdgesByTarget(ctx, r.child.ID)
	if err != nil {
		t.Fatalf("list edges: %v", err)
	}
	parent, err := r.database.Reader.GetMediaNodeByID(ctx, PickWinningParent(edges).SourceNodeID)
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	stamp := "XMP-dc:Identifier=" + r.child.NodeUuid + "\nXMP-xmpMM:DerivedFromDocumentID=" + parent.NodeUuid + "\n"
	if err := os.WriteFile(r.child.FilePath, []byte(stamp), 0o644); err != nil {
		t.Fatalf("stamp child: %v", err)
	}
	if err := RefreshNodeAfterInPlaceWrite(ctx, r.database, r.deps.Guard, r.child); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	t.Setenv("EXIFTOOL_EDIT_AND_FAIL", "1")
	_ = r.inheritErr(t)
	r.commit(t, r.hash(t, r.child.FilePath))
	node, err := r.database.Reader.GetLiveNodeByPath(ctx, r.child.FilePath)
	if err != nil {
		t.Fatalf("get live child: %v", err)
	}
	if node.ID == r.child.ID {
		t.Error("an external change during a failed write did not version the node")
	}
}

// startWatch runs a watch attempt over r's location whose events the test
// delivers. drop hands it an event for the child and waits until it has been
// handled.
func (r *rewriteRace) startWatch(t *testing.T) (drop func(), wait func(string, func() bool)) {
	t.Helper()
	w := NewWatcherSupervisor(r.deps, nil)
	events := make(chan func(indexer.Record) error, 1)
	w.watchFn = func(ctx context.Context, _ string, _ time.Duration, _ *slog.Logger,
		onEvent func(indexer.Record) error, _ func(string) error, _ func(error), _ func(int), _ func(int),
	) error {
		events <- onEvent
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.runWatchAttempt(ctx, r.loc, time.Millisecond, &watchState{}, nil, nil)
	}()
	t.Cleanup(func() { cancel(); <-done })
	onEvent := <-events

	wait = func(what string, ok func() bool) {
		t.Helper()
		deadline := time.After(testutil.Timeout(t, 5*time.Second))
		for !ok() {
			select {
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	drop = func() {
		info, err := os.Lstat(r.child.FilePath)
		if err != nil {
			t.Fatalf("lstat: %v", err)
		}
		if err := onEvent(indexer.Record{Path: r.child.FilePath, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			t.Fatalf("event: %v", err)
		}
		wait("the event to be handled", func() bool {
			jobs, err := r.database.Reader.ListRecentScanJobs(context.Background(), 1)
			return err == nil && len(jobs) == 1 && jobs[0].FilesHashed == 1
		})
	}
	return drop, wait
}

// The watcher's event lands during the write, so its Result is discarded; the
// failed refresh must queue the path again.
func TestWatcherRequeuesEventDroppedForFailedRewrite(t *testing.T) {
	r := newRewriteRace(t)
	drop, wait := r.startWatch(t)
	failRefresh(t, drop)
	_ = r.inheritErr(t)

	want := r.hash(t, r.child.FilePath)
	wait("the requeued event to refresh the row", func() bool {
		node, err := r.database.Reader.GetMediaNodeByID(context.Background(), r.child.ID)
		return err == nil && node.FastHash != nil && *node.FastHash == want.FastHash
	})
	r.assertChildUnchanged(t)
}

// WriteTags fails after replacing the file and the refresh succeeds, but another
// program edits the file before the rewrite ends: the dropped event is the only
// record of that edit.
func TestWatcherRequeuesEventDroppedForFailedWrite(t *testing.T) {
	r := newRewriteRace(t)
	t.Setenv("EXIFTOOL_FAIL_AFTER_WRITE", "1")
	drop, wait := r.startWatch(t)
	refreshAfterWrite = func(ctx context.Context, database *db.DB, guard *storage.Guard, child sqlcgen.MediaNode) error {
		if err := RefreshNodeAfterInPlaceWrite(ctx, database, guard, child); err != nil {
			return err
		}
		if err := os.WriteFile(child.FilePath, []byte("edited by someone else\n"), 0o644); err != nil {
			t.Fatalf("edit child: %v", err)
		}
		drop()
		return nil
	}
	t.Cleanup(func() { refreshAfterWrite = RefreshNodeAfterInPlaceWrite })
	_ = r.inheritErr(t)

	want := r.hash(t, r.child.FilePath)
	wait("the requeued event to record the edit", func() bool {
		node, err := r.database.Reader.GetLiveNodeByPath(context.Background(), r.child.FilePath)
		return err == nil && node.FastHash != nil && *node.FastHash == want.FastHash
	})
}
