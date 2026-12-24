package pipeline

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// unsampledOffset lies between fast_hash's first and middle windows in a file
// of unsampledSize bytes, so a change there leaves the fast hash identical.
const (
	unsampledSize   = 8 << 20
	unsampledOffset = 2<<20 + 512<<10
)

type vouchFixture struct {
	database *db.DB
	deps     ScanDeps
	loc      storage.Location
	path     string
	node     sqlcgen.MediaNode // the Tier-3 master
	cacheID  int64             // a Tier-1 cache derived from it

	cacheLocID int64
}

// newVouchFixture scans one Tier-3 master under the default policy, so it
// holds a SERVER-vouched full_hash, links a prunable Tier-1 cache to it, and
// only then switches to policy.
func newVouchFixture(t *testing.T, policy string) *vouchFixture {
	t.Helper()
	ctx := context.Background()
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "master.bin")
	writeFile(t, path, string(make([]byte, unsampledSize)))
	archiveID := seedLocationAt(t, database, "TIER3_MASTER_ARCHIVE", root)
	cacheLoc := seedLocation(t, database, "TIER1_LOCAL_SCRATCH", false)

	f := &vouchFixture{database: database, path: path, cacheLocID: cacheLoc}
	f.loc = storage.Location{ID: archiveID, Name: "vouch-archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE"}
	f.deps = scanTestDeps(t, database, root, archiveID)
	f.deps.Guard = storage.NewGuard([]storage.Location{f.loc})
	f.deps.FullHashPolicy = "tier3_and_collision"
	f.scan(t)
	f.node = mustGetLiveNode(t, database, path)

	if _, err := Commit(ctx, database, cacheLoc, []Result{
		{Path: "/cache/proxy.mov", FileName: "proxy.mov", FileExt: "mov", Size: 1, ModTime: time.Unix(1000, 0), FastHash: "dddddddddddddddd"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	f.cacheID = mustGetLiveNode(t, database, "/cache/proxy.mov").ID
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: f.node.ID, TargetNodeID: f.cacheID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.9, Tier: 1, Resolver: "test-fixture", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.assertVouch(t, db.HashSourceServer, 0)
	f.assertPrunable(t, true)
	f.deps.FullHashPolicy = policy
	return f
}

func (f *vouchFixture) scan(t *testing.T) {
	t.Helper()
	jobID, err := RunScan(context.Background(), f.deps, f.loc)
	if err != nil {
		t.Fatal(err)
	}
	if job := waitJobDone(t, f.database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %s", job.State)
	}
}

// watch hands the file to the watcher's consumer, as a create/write event.
func (f *vouchFixture) watch(t *testing.T) {
	t.Helper()
	info, err := os.Stat(f.path)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWatcherSupervisor(f.deps, nil)
	var seen, hashed, failed, edges atomic.Int32
	w.handleWatchItem(context.Background(), f.loc,
		watchItem{rec: indexer.Record{Path: f.path, Size: info.Size(), ModTime: info.ModTime()}},
		&seen, &hashed, &failed, &edges)
	if failed.Load() != 0 {
		t.Fatal("watch item failed")
	}
}

// rewriteUnsampled changes one byte the fast hash never reads, keeping the
// size, and keeps the old mtime unless mtime says otherwise.
func (f *vouchFixture) rewriteUnsampled(t *testing.T, mtime func(fs.FileInfo) time.Time) {
	t.Helper()
	info, err := os.Stat(f.path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(f.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte{1}, unsampledOffset); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	when := info.ModTime()
	if mtime != nil {
		when = mtime(info)
	}
	if err := os.Chtimes(f.path, when, when); err != nil {
		t.Fatal(err)
	}
}

func (f *vouchFixture) assertVouch(t *testing.T, source string, wasServer int64) {
	t.Helper()
	p, err := f.database.Reader.GetFullHashProvenance(context.Background(), f.node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != source || p.WasServer != wasServer {
		t.Errorf("provenance = %s was_server=%d, want %s was_server=%d", p.Source, p.WasServer, source, wasServer)
	}
}

func (f *vouchFixture) assertPrunable(t *testing.T, want bool) {
	t.Helper()
	rows, err := f.database.Reader.ListPrunableNodes(context.Background(), sqlcgen.ListPrunableNodesParams{
		StorageLocationID: f.cacheLocID, MtimeUnix: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := false
	for _, row := range rows {
		got = got || row.ID == f.cacheID
	}
	if got != want {
		t.Errorf("cache prunable = %v, want %v", got, want)
	}
}

func (f *vouchFixture) markMissing(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := f.database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, f.node.ID) }); err != nil {
		t.Fatal(err)
	}
}

func (f *vouchFixture) rehash(t *testing.T) {
	t.Helper()
	if _, err := rehash.NewWorker(f.database, f.deps.Guard, nil).ProcessBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
}

var vouchPaths = []struct {
	name string
	run  func(*vouchFixture, *testing.T)
}{
	{"scan", (*vouchFixture).scan},
	{"watcher", (*vouchFixture).watch},
}

func TestNeverPolicyRewriteWithdrawsVouch(t *testing.T) {
	t.Parallel()
	for _, path := range vouchPaths {
		for _, tc := range []struct {
			name  string
			mtime func(fs.FileInfo) time.Time
		}{
			{"same mtime", nil},
			{"new mtime", func(i fs.FileInfo) time.Time { return i.ModTime().Add(time.Minute) }},
		} {
			t.Run(path.name+"/"+tc.name, func(t *testing.T) {
				f := newVouchFixture(t, "never")
				f.rewriteUnsampled(t, tc.mtime)
				path.run(f, t)
				if n := mustGetLiveNode(t, f.database, f.path); n.ID != f.node.ID {
					t.Fatalf("node %d replaced %d: the fast hash no longer matched", n.ID, f.node.ID)
				}
				f.assertVouch(t, db.HashSourceAgent, 1)
				f.assertPrunable(t, false)

				// A later pass keeps the re-hash worker's mismatch record.
				f.rehash(t)
				path.run(f, t)
				p, err := f.database.Reader.GetFullHashProvenance(context.Background(), f.node.ID)
				if err != nil {
					t.Fatal(err)
				}
				if tc.mtime == nil && p.RehashState.String != "MISMATCH" {
					t.Errorf("rehash_state = %q, want MISMATCH", p.RehashState.String)
				}
				f.assertVouch(t, db.HashSourceAgent, 1)
			})
		}
	}
}

func TestReturnedMissingFileIsReverified(t *testing.T) {
	t.Parallel()
	for _, path := range vouchPaths {
		for _, rewritten := range []bool{false, true} {
			name := path.name + "/same bytes"
			if rewritten {
				name = path.name + "/different bytes"
			}
			t.Run(name, func(t *testing.T) {
				f := newVouchFixture(t, "tier3_and_collision")
				f.markMissing(t)
				if rewritten {
					f.rewriteUnsampled(t, nil)
				}
				path.run(f, t)
				if n := mustGetLiveNode(t, f.database, f.path); n.ID != f.node.ID || n.LifecycleState != "ACTIVE" {
					t.Fatalf("node = %d/%s, want %d/ACTIVE", n.ID, n.LifecycleState, f.node.ID)
				}
				f.assertVouch(t, db.HashSourceAgent, 1)
				f.assertPrunable(t, false)

				f.rehash(t)
				if !rewritten {
					f.assertVouch(t, db.HashSourceServer, 0)
					f.assertPrunable(t, true)
					return
				}
				f.assertVouch(t, db.HashSourceAgent, 1)
				p, err := f.database.Reader.GetFullHashProvenance(context.Background(), f.node.ID)
				if err != nil {
					t.Fatal(err)
				}
				if p.RehashState.String != "MISMATCH" {
					t.Errorf("rehash_state = %q, want MISMATCH", p.RehashState.String)
				}
			})
		}
	}
}

func TestUnchangedNodeKeepsVouch(t *testing.T) {
	t.Parallel()
	for _, path := range vouchPaths {
		t.Run(path.name, func(t *testing.T) {
			f := newVouchFixture(t, "tier3_and_collision")
			path.run(f, t)
			f.assertVouch(t, db.HashSourceServer, 0)
			f.assertPrunable(t, true)
		})
	}
}

// A metadata refresh skips the full hash whatever the policy, so only under
// "never" may it withdraw the vouch of an unchanged node.
func TestMetadataRefreshVouch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		policy    string
		source    string
		wasServer int64
		prunable  bool
	}{
		{"tier3_and_collision", db.HashSourceServer, 0, true},
		{"never", db.HashSourceAgent, 1, false},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			f := newVouchFixture(t, tc.policy)
			info, err := os.Stat(f.path)
			if err != nil {
				t.Fatal(err)
			}
			rec := indexer.Record{Path: f.path, Size: info.Size(), ModTime: info.ModTime()}
			if err := RefreshMetadata(context.Background(), f.deps, f.loc, rec); err != nil {
				t.Fatal(err)
			}
			f.assertVouch(t, tc.source, tc.wasServer)
			f.assertPrunable(t, tc.prunable)
		})
	}
}

func seedLocationAt(t *testing.T, database *db.DB, tier, root string) int64 {
	t.Helper()
	var id int64
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "vouch-" + t.Name(), RootPath: root, Tier: tier,
		})
		id = loc.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}
