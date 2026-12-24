package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// rewriteRace is a child with a CONFIRMED and an AUTO_ACCEPTED parent, both
// indexed the way a scan indexes them, ready for InheritMetadataResult.
type rewriteRace struct {
	database *db.DB
	deps     ScanDeps
	loc      storage.Location
	child    sqlcgen.MediaNode
}

func newRewriteRace(t *testing.T) *rewriteRace {
	t.Helper()
	ctx := context.Background()
	database := openTestDB(t)
	locID := seedLocation(t, database, "TIER2_EXPORTS", false)
	exiftoolDouble(t)

	dir := t.TempDir()
	loc := storage.Location{ID: locID, Name: "exports", RootPath: dir, Tier: "TIER2_EXPORTS"}
	r := &rewriteRace{database: database, loc: loc, deps: ScanDeps{
		DB:             database,
		Guard:          storage.NewGuard([]storage.Location{loc}),
		Prober:         probe.New(),
		FullHashPolicy: "always",
	}}

	var nodes []sqlcgen.MediaNode
	for _, name := range []string{"confirmed.jpg", "auto.jpg", "child.jpg"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name+" bytes\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if _, err := Commit(ctx, database, locID, []Result{*r.hash(t, path)}, 0); err != nil {
			t.Fatalf("index %s: %v", name, err)
		}
		node, err := database.Reader.GetLiveNodeByPath(ctx, path)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		nodes = append(nodes, node)
	}
	r.child = nodes[2]
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i := range 2 {
			edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: nodes[i].ID, TargetNodeID: r.child.ID,
				RelationshipType: "DERIVED_FROM", Confidence: 0.95, Tier: 2,
				Resolver: "test", ReviewState: "AUTO_ACCEPTED",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID}); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("create edges: %v", err)
	}
	return r
}

// hash reads path the way a scan's hash stage does.
func (r *rewriteRace) hash(t *testing.T, path string) *Result {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat: %v", err)
	}
	result, err := r.deps.hashStage(context.Background(), r.loc,
		indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}, false)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return result
}

func (r *rewriteRace) commit(t *testing.T, result *Result) {
	t.Helper()
	if _, err := Commit(context.Background(), r.database, r.loc.ID, []Result{*result}, 0); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// inherit runs InheritMetadataResult with between landing after the file
// write and before the node's refresh.
func (r *rewriteRace) inherit(t *testing.T, between func()) {
	t.Helper()
	ran := false
	afterInPlaceWrite = func(sqlcgen.MediaNode) { ran = true; between() }
	defer func() { afterInPlaceWrite = nil }()
	if _, err := InheritMetadataResult(context.Background(), r.deps.InheritDeps(), r.child.ID); err != nil {
		t.Fatalf("InheritMetadataResult: %v", err)
	}
	if !ran {
		t.Fatal("the write never happened")
	}
}

func (r *rewriteRace) assertChildUnchanged(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	node, err := r.database.Reader.GetLiveNodeByPath(ctx, r.child.FilePath)
	if err != nil {
		t.Fatalf("get live child: %v", err)
	}
	if node.ID != r.child.ID || node.NodeUuid != r.child.NodeUuid {
		t.Fatalf("child was versioned: id %d/%s, want %d/%s", node.ID, node.NodeUuid, r.child.ID, r.child.NodeUuid)
	}
	if node.LifecycleState != "ACTIVE" {
		t.Errorf("lifecycle = %s, want ACTIVE", node.LifecycleState)
	}
	want := r.hash(t, r.child.FilePath)
	if node.FastHash == nil || *node.FastHash != want.FastHash || node.SizeBytes != want.Size {
		t.Errorf("node does not describe the rewritten file")
	}
	edges, err := r.database.Reader.ListEdgesByTarget(ctx, r.child.ID)
	if err != nil {
		t.Fatalf("list edges: %v", err)
	}
	states := map[string]int{}
	for _, e := range edges {
		states[e.ReviewState]++
	}
	if len(edges) != 2 || states["CONFIRMED"] != 1 || states["AUTO_ACCEPTED"] != 1 {
		t.Errorf("parent edges = %v, want one CONFIRMED and one AUTO_ACCEPTED", states)
	}
}

// Serial: exiftoolDouble replaces PATH and the tests set a package hook.
func TestCommitBetweenInPlaceWriteAndRefreshKeepsNode(t *testing.T) {
	r := newRewriteRace(t)
	r.inherit(t, func() { r.commit(t, r.hash(t, r.child.FilePath)) })
	r.assertChildUnchanged(t)
}

// The Result was read before the write and sits in a batch until after the
// refresh.
func TestCommitOfResultHashedBeforeInPlaceWriteKeepsNode(t *testing.T) {
	r := newRewriteRace(t)
	before := r.hash(t, r.child.FilePath)
	r.inherit(t, func() {})
	r.commit(t, before)
	r.assertChildUnchanged(t)
}

// The Result was read between the write and the refresh, and commits after it.
func TestCommitOfResultHashedDuringInPlaceWriteKeepsNode(t *testing.T) {
	r := newRewriteRace(t)
	var during *Result
	r.inherit(t, func() { during = r.hash(t, r.child.FilePath) })
	r.commit(t, during)
	r.assertChildUnchanged(t)
}

func TestScanBetweenInPlaceWriteAndRefreshKeepsNode(t *testing.T) {
	for name, run := range map[string]func(context.Context, ScanDeps, storage.Location) (int64, error){
		"full scan": RunScan,
		"sweep":     RunSweep,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRewriteRace(t)
			pool := workers.New[string](1, 8)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			pool.Run(ctx)
			deps := r.deps
			deps.Pool = pool
			// The MISSING sweep compares last_seen_at at 1s granularity: age it,
			// so ACTIVE below proves the scan recorded the sighting.
			if _, err := r.database.ExecInTx(context.Background(),
				"UPDATE media_nodes SET last_seen_at = last_seen_at - 10"); err != nil {
				t.Fatalf("backdate last_seen_at: %v", err)
			}

			r.inherit(t, func() {
				jobID, err := run(context.Background(), deps, r.loc)
				if err != nil {
					t.Fatalf("scan: %v", err)
				}
				job := waitJobDone(t, r.database, jobID)
				if job.State != "COMPLETED" || job.FilesFailed != 0 {
					t.Fatalf("scan job: state %s, %d failed", job.State, job.FilesFailed)
				}
			})
			r.assertChildUnchanged(t)
		})
	}
}

func TestWatchEventBetweenInPlaceWriteAndRefreshKeepsNode(t *testing.T) {
	r := newRewriteRace(t)
	w := NewWatcherSupervisor(r.deps, nil)
	r.inherit(t, func() {
		info, err := os.Lstat(r.child.FilePath)
		if err != nil {
			t.Fatalf("lstat: %v", err)
		}
		var seen, hashed, failed, edges atomic.Int32
		w.consumeOne(context.Background(), r.loc, watchItem{rec: indexer.Record{
			Path: r.child.FilePath, Size: info.Size(), ModTime: info.ModTime(),
		}}, &seen, &hashed, &failed, &edges)
		if hashed.Load() != 1 || failed.Load() != 0 {
			t.Fatalf("watch item: hashed %d, failed %d", hashed.Load(), failed.Load())
		}
	})
	r.assertChildUnchanged(t)
}

// Only the server's own write is ignored: a later change is still a new version.
func TestChangeAfterInPlaceWriteStillVersionsNode(t *testing.T) {
	r := newRewriteRace(t)
	r.inherit(t, func() {})
	if err := os.WriteFile(r.child.FilePath, []byte("edited by someone else\n"), 0o644); err != nil {
		t.Fatalf("edit child: %v", err)
	}
	r.commit(t, r.hash(t, r.child.FilePath))
	node, err := r.database.Reader.GetLiveNodeByPath(context.Background(), r.child.FilePath)
	if err != nil {
		t.Fatalf("get live child: %v", err)
	}
	if node.ID == r.child.ID {
		t.Error("an external change after the rewrite did not version the node")
	}
}
