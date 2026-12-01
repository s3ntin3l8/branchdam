package hashbackfill

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type env struct {
	db       *db.DB
	guard    *storage.Guard
	archive  string // Tier-3 root
	scratch  string // Tier-1 root
	tier3ID  int64
	tier1ID  int64
	nextUUID int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	archive, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{db: database, archive: archive, scratch: scratch}
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		t3, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: archive, Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		t1, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: scratch, Tier: "TIER1_LOCAL_SCRATCH", Prunable: 1,
		})
		if err != nil {
			return err
		}
		e.tier3ID, e.tier1ID = t3.ID, t1.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed locations: %v", err)
	}
	e.guard = storage.NewGuard([]storage.Location{
		{ID: e.tier3ID, Name: "archive", RootPath: archive, Tier: "TIER3_MASTER_ARCHIVE"},
		{ID: e.tier1ID, Name: "scratch", RootPath: scratch, Tier: "TIER1_LOCAL_SCRATCH"},
	})
	return e
}

func hashOf(t *testing.T, content string) string {
	t.Helper()
	h, err := hashing.FullHash(bytes.NewReader([]byte(content)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// node writes content to name under root and seeds a live node for it
// with the file's real size and mtime and a NULL full_hash.
func (e *env) node(t *testing.T, locID int64, root, name, content string) int64 {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return e.insert(t, locID, path)
}

// insert seeds a live node at path with the size and mtime os.Stat
// reports (following a symlink) and a NULL full_hash.
func (e *env) insert(t *testing.T, locID int64, path string) int64 {
	t.Helper()
	ctx := context.Background()
	name := filepath.Base(path)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	e.nextUUID++
	var id int64
	err = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("018f0000-0000-7000-8000-%012d", e.nextUUID), StorageLocationID: locID,
			FilePath: path, FileName: name, FileExt: "mov", SizeBytes: fi.Size(), MtimeUnix: fi.ModTime().Unix(),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed node %s: %v", name, err)
	}
	return id
}

func (e *env) get(t *testing.T, id int64) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetMediaNodeByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) attempt(t *testing.T, id int64) (sqlcgen.HashBackfillAttempt, bool) {
	t.Helper()
	a, err := e.db.Reader.GetHashBackfillAttempt(context.Background(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return a, true
}

func (e *env) backlog(t *testing.T, policy string) int64 {
	t.Helper()
	n, err := e.db.Reader.CountHashBackfillBacklog(context.Background(), AllTiers(policy))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) worker(policy string, opts ...Option) *Worker {
	return NewWorker(e.db, e.guard, policy, 1, nil, opts...)
}

func process(t *testing.T, w *Worker) Stats {
	t.Helper()
	stats, err := w.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	return stats
}

// TestTier3NodeGetsServerHash: a live Tier-3 node with a NULL full_hash
// gets the hash of its bytes, provenance SERVER.
func TestTier3NodeGetsServerHash(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	if got := e.backlog(t, "tier3_and_collision"); got != 1 {
		t.Fatalf("backlog before = %d, want 1", got)
	}

	notified := 0
	w := e.worker("tier3_and_collision", WithNotify(func() { notified++ }))
	if s := process(t, w); s.Hashed != 1 {
		t.Fatalf("stats = %+v, want one hashed", s)
	}
	if notified != 1 {
		t.Fatalf("notify called %d times, want 1", notified)
	}

	n := e.get(t, id)
	want := hashOf(t, "master bytes")
	if n.FullHash == nil || *n.FullHash != want {
		t.Fatalf("full_hash = %v, want %s", n.FullHash, want)
	}
	if n.IndexingStatus != "INDEXED_FULL" {
		t.Fatalf("indexing_status = %s, want INDEXED_FULL", n.IndexingStatus)
	}
	p, err := e.db.Reader.GetFullHashProvenance(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != db.HashSourceServer || p.FullHash != want {
		t.Fatalf("provenance = %+v, want SERVER %s", p, want)
	}
	if got := e.backlog(t, "tier3_and_collision"); got != 0 {
		t.Fatalf("backlog after = %d, want 0", got)
	}
	if s := process(t, w); s != (Stats{}) {
		t.Fatalf("second pass = %+v, want nothing to do", s)
	}
	if notified != 1 {
		t.Fatalf("notify called %d times after an idle pass, want still 1", notified)
	}
}

// TestFileChangedDuringReadIsSkippedAndRetried: a file whose mtime moves
// while it is read stores nothing and is recorded CHANGED. It is not read
// again before the retry window -- then it is, and once the bytes match
// the row again the hash is stored.
func TestFileChangedDuringReadIsSkippedAndRetried(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	orig := e.get(t, id).MtimeUnix
	now := time.Unix(1_800_000_000, 0)
	w := e.worker("tier3_and_collision", WithClock(func() time.Time { return now }))
	w.afterHash = func(path string) {
		touched := time.Unix(orig+60, 0)
		if err := os.Chtimes(path, touched, touched); err != nil {
			t.Error(err)
		}
	}

	if s := process(t, w); s.Changed != 1 || s.Hashed != 0 {
		t.Fatalf("stats = %+v, want one changed", s)
	}
	if n := e.get(t, id); n.FullHash != nil {
		t.Fatalf("full_hash = %s after a changed read, want NULL", *n.FullHash)
	}
	a, ok := e.attempt(t, id)
	if !ok || a.State != StateChanged {
		t.Fatalf("attempt = %+v (found %v), want CHANGED", a, ok)
	}
	if got := e.backlog(t, "tier3_and_collision"); got != 1 {
		t.Fatalf("backlog = %d, want 1 (a node waiting to retry still blocks pruning)", got)
	}

	// Inside the retry window: not claimed.
	w.afterHash = nil
	if s := process(t, w); s != (Stats{}) {
		t.Fatalf("pass inside the retry window = %+v, want nothing claimed", s)
	}

	// The writer finished and the file is back to what the row records;
	// after the window it is read again and stored.
	o := time.Unix(orig, 0)
	if err := os.Chtimes(e.get(t, id).FilePath, o, o); err != nil {
		t.Fatal(err)
	}
	now = now.Add(DefaultRetryAfter + time.Second)
	if s := process(t, w); s.Hashed != 1 {
		t.Fatalf("pass after the retry window = %+v, want one hashed", s)
	}
	if n := e.get(t, id); n.FullHash == nil || *n.FullHash != hashOf(t, "master bytes") {
		t.Fatalf("full_hash = %v after retry", n.FullHash)
	}
	if _, ok := e.attempt(t, id); ok {
		t.Fatal("attempt row kept after the hash was stored")
	}
}

// TestRowChangeMakesCandidateAgain: a scan that records new size/mtime for
// a node with a CHANGED attempt makes it a candidate at once, whatever the
// retry window says.
func TestRowChangeMakesCandidateAgain(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	path := e.get(t, id).FilePath
	w := e.worker("tier3_and_collision")
	w.afterHash = func(path string) {
		if err := os.WriteFile(path, []byte("master bytes, rewritten"), 0o644); err != nil {
			t.Error(err)
		}
	}
	if s := process(t, w); s.Changed != 1 {
		t.Fatalf("stats = %+v, want one changed", s)
	}
	w.afterHash = nil

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.RefreshMediaNodeAfterInPlaceWrite(context.Background(), sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: id, SizeBytes: fi.Size(), MtimeUnix: fi.ModTime().Unix(),
		})
	}); err != nil {
		t.Fatal(err)
	}
	if s := process(t, w); s.Hashed != 1 {
		t.Fatalf("stats = %+v, want one hashed after the row changed", s)
	}
	if n := e.get(t, id); n.FullHash == nil || *n.FullHash != hashOf(t, "master bytes, rewritten") {
		t.Fatalf("full_hash = %v", n.FullHash)
	}
}

// TestStaleRowIsNotHashed: bytes that no longer match the row's size are
// never hashed under the row's name.
func TestStaleRowIsNotHashed(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	if err := os.WriteFile(e.get(t, id).FilePath, []byte("other, longer bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := process(t, e.worker("tier3_and_collision")); s.Changed != 1 {
		t.Fatalf("stats = %+v, want one changed", s)
	}
	if n := e.get(t, id); n.FullHash != nil {
		t.Fatalf("full_hash = %s, want NULL", *n.FullHash)
	}
}

// TestReplacedFileIsNotHashed: a file renamed over the node's path while
// the old one was read (same size and mtime) is caught by the SameFile
// check.
func TestReplacedFileIsNotHashed(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	n := e.get(t, id)
	w := e.worker("tier3_and_collision")
	w.afterHash = func(path string) {
		tmp := filepath.Join(e.archive, "replacement.tmp")
		if err := os.WriteFile(tmp, []byte("MASTER BYTES"), 0o644); err != nil {
			t.Error(err)
		}
		mt := time.Unix(n.MtimeUnix, 0)
		if err := os.Chtimes(tmp, mt, mt); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Error(err)
		}
	}
	if s := process(t, w); s.Changed != 1 {
		t.Fatalf("stats = %+v, want one changed", s)
	}
	if got := e.get(t, id); got.FullHash != nil {
		t.Fatalf("full_hash = %s, want NULL", *got.FullHash)
	}
}

// TestUnreadableFileIsRecordedAsError: a missing file records ERROR and
// stores nothing.
func TestUnreadableFileIsRecordedAsError(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	if err := os.Remove(e.get(t, id).FilePath); err != nil {
		t.Fatal(err)
	}
	if s := process(t, e.worker("tier3_and_collision")); s.Errored != 1 {
		t.Fatalf("stats = %+v, want one errored", s)
	}
	if a, ok := e.attempt(t, id); !ok || a.State != StateError {
		t.Fatalf("attempt = %+v (found %v), want ERROR", a, ok)
	}
}

// TestDuplicateContentIsNotStored: a hash another live node already holds
// cannot be stored (ux_media_nodes_live_full_hash); it is recorded
// DUPLICATE and not re-read on the next pass.
func TestDuplicateContentIsNotStored(t *testing.T) {
	e := newEnv(t)
	first := e.node(t, e.tier3ID, e.archive, "a.mov", "same bytes")
	second := e.node(t, e.tier3ID, e.archive, "b.mov", "same bytes")
	s := process(t, e.worker("tier3_and_collision"))
	if s.Hashed != 1 || s.Duplicates != 1 {
		t.Fatalf("stats = %+v, want one hashed and one duplicate", s)
	}
	if n := e.get(t, first); n.FullHash == nil {
		t.Fatal("first copy not hashed")
	}
	if n := e.get(t, second); n.FullHash != nil {
		t.Fatalf("second copy stored %s", *n.FullHash)
	}
	if a, ok := e.attempt(t, second); !ok || a.State != StateDuplicate {
		t.Fatalf("attempt = %+v (found %v), want DUPLICATE", a, ok)
	}
	if s := process(t, e.worker("tier3_and_collision")); s != (Stats{}) {
		t.Fatalf("second pass = %+v, want the duplicate left alone", s)
	}
}

// TestPolicySelectsCandidates: the default policy backfills Tier-3 only,
// "always" every tier, "never" nothing.
func TestPolicySelectsCandidates(t *testing.T) {
	e := newEnv(t)
	t1 := e.node(t, e.tier1ID, e.scratch, "proxy.mov", "proxy bytes")
	if got := e.backlog(t, "tier3_and_collision"); got != 0 {
		t.Fatalf("default-policy backlog = %d, want 0", got)
	}
	if s := process(t, e.worker("tier3_and_collision")); s != (Stats{}) {
		t.Fatalf("default policy claimed a Tier-1 node: %+v", s)
	}
	if s := process(t, e.worker("never")); s != (Stats{}) {
		t.Fatalf("policy never claimed: %+v", s)
	}
	if got := e.backlog(t, "always"); got != 1 {
		t.Fatalf("always-policy backlog = %d, want 1", got)
	}
	if s := process(t, e.worker("always")); s.Hashed != 1 {
		t.Fatalf("policy always: %+v, want one hashed", s)
	}
	if n := e.get(t, t1); n.FullHash == nil {
		t.Fatal("Tier-1 node not hashed under policy always")
	}
}

// TestPausesWhileScanRunning: no file is read while a scan job runs; the
// backlog drains once it finishes.
func TestPausesWhileScanRunning(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	var job sqlcgen.ScanJob
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		job, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: e.tier3ID, Valid: true}, Kind: "FULL_SCAN",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w := e.worker("tier3_and_collision")
	if s := process(t, w); !s.Paused || s.Hashed != 0 {
		t.Fatalf("stats during scan = %+v, want paused", s)
	}
	if n := e.get(t, id); n.FullHash != nil {
		t.Fatal("hashed while a scan was running")
	}
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.CompleteScanJob(ctx, job.ID) }); err != nil {
		t.Fatal(err)
	}
	if s := process(t, w); s.Hashed != 1 {
		t.Fatalf("stats after scan = %+v, want one hashed", s)
	}
}

// TestProxyBecomesPrunableAfterBackfill: a Tier-1 proxy blocked only by its
// Tier-3 master's missing full_hash becomes a prune candidate once the
// backfill has stored a SERVER hash on the master.
func TestProxyBecomesPrunableAfterBackfill(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	master := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	proxy := e.node(t, e.tier1ID, e.scratch, "master_proxy.mov", "proxy bytes")
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master, TargetNodeID: proxy, RelationshipType: "PROXY_OF",
			Confidence: 0.9, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cutoff := e.get(t, proxy).MtimeUnix + 1

	plan := func() []prune.Candidate {
		t.Helper()
		c, err := prune.Plan(ctx, e.db.Reader, e.tier1ID, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := plan(); len(c) != 0 {
		t.Fatalf("plan before backfill = %+v, want none (master has no hash)", c)
	}
	if s := process(t, e.worker("tier3_and_collision")); s.Hashed != 1 {
		t.Fatalf("stats = %+v, want the master hashed", s)
	}
	c := plan()
	if len(c) != 1 || c[0].NodeID != proxy {
		t.Fatalf("plan after backfill = %+v, want the proxy", c)
	}
}

// TestCancelledReadRecordsNothing: shutdown mid-pass records no attempt.
func TestCancelledReadRecordsNothing(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := e.worker("tier3_and_collision")
	if _, err := w.processOne(ctx, sqlcgen.ListHashBackfillCandidatesRow{
		ID: id, FilePath: e.get(t, id).FilePath, SizeBytes: e.get(t, id).SizeBytes, MtimeUnix: e.get(t, id).MtimeUnix,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, ok := e.attempt(t, id); ok {
		t.Fatal("attempt recorded for a cancelled read")
	}
	if n := e.get(t, id); n.FullHash != nil {
		t.Fatal("hash stored for a cancelled read")
	}
}

// TestStartHashesAndWaitJoinsOnCancel: the background loop backfills
// through the pool, and Wait returns once ctx is cancelled.
func TestStartHashesAndWaitJoinsOnCancel(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	ctx, cancel := context.WithCancel(context.Background())
	w := NewWorker(e.db, e.guard, "tier3_and_collision", 2, nil)
	w.Start(ctx, time.Hour)
	deadline := time.Now().Add(5 * time.Second)
	for e.get(t, id).FullHash == nil {
		if time.Now().After(deadline) {
			cancel()
			w.Wait()
			t.Fatal("background loop never stored the hash")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	done := make(chan struct{})
	go func() { w.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after cancel")
	}
}

// TestSymlinkedNodePathIsHashed: a node whose path is a symlink to a file
// inside a registered location (an agent-created node keeps the device's
// path verbatim) is hashed. Guard.OpenRead follows the link, so the
// post-read identity check must too; comparing against the link itself
// would record CHANGED on every pass, forever.
func TestSymlinkedNodePathIsHashed(t *testing.T) {
	e := newEnv(t)
	target := filepath.Join(e.archive, "real.mov")
	if err := os.WriteFile(target, []byte("linked bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.archive, "link.mov")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	id := e.insert(t, e.tier3ID, link)
	if s := process(t, e.worker(DefaultPolicy)); s.Hashed != 1 {
		t.Fatalf("stats = %+v, want one hashed", s)
	}
	if n := e.get(t, id); n.FullHash == nil || *n.FullHash != hashOf(t, "linked bytes") {
		t.Fatalf("full_hash = %v, want the target's hash", n.FullHash)
	}
	if _, ok := e.attempt(t, id); ok {
		t.Fatal("attempt row recorded for a symlinked node that hashed")
	}
}

// TestRepointedSymlinkIsNotHashed: a symlink re-pointed at another file
// (same size and mtime) while the old target was read stores nothing.
func TestRepointedSymlinkIsNotHashed(t *testing.T) {
	e := newEnv(t)
	target := filepath.Join(e.archive, "real.mov")
	if err := os.WriteFile(target, []byte("linked bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.archive, "link.mov")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	id := e.insert(t, e.tier3ID, link)
	w := e.worker(DefaultPolicy)
	w.afterHash = func(path string) {
		fi, err := os.Stat(target)
		if err != nil {
			t.Error(err)
			return
		}
		other := filepath.Join(e.archive, "other.mov")
		if err := os.WriteFile(other, []byte("other  bytes"), 0o644); err != nil {
			t.Error(err)
		}
		if err := os.Chtimes(other, fi.ModTime(), fi.ModTime()); err != nil {
			t.Error(err)
		}
		tmp := filepath.Join(e.archive, "link.tmp")
		if err := os.Symlink(other, tmp); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Error(err)
		}
	}
	if s := process(t, w); s.Changed != 1 || s.Hashed != 0 {
		t.Fatalf("stats = %+v, want one changed", s)
	}
	if n := e.get(t, id); n.FullHash != nil {
		t.Fatalf("full_hash = %s after the link was re-pointed, want NULL", *n.FullHash)
	}
}

// TestRepeatedChangesBackOff: each further CHANGED on unchanged row bytes
// doubles the wait, capped at MaxRetryAfter; a scan that records new
// bytes starts the count over.
func TestRepeatedChangesBackOff(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	n := e.get(t, id)
	// The file on disk no longer matches the row, so every read is CHANGED.
	moved := time.Unix(n.MtimeUnix+60, 0)
	if err := os.Chtimes(n.FilePath, moved, moved); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	w := e.worker(DefaultPolicy, WithClock(func() time.Time { return now }))

	wantWaits := []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour}
	for i, want := range wantWaits {
		if s := process(t, w); s.Changed != 1 {
			t.Fatalf("pass %d = %+v, want one changed", i, s)
		}
		a, ok := e.attempt(t, id)
		if !ok || a.State != StateChanged || a.Attempts != int64(i+1) || a.RetryAt != now.Add(want).Unix() {
			t.Fatalf("pass %d attempt = %+v (found %v), want CHANGED attempts %d retry in %s", i, a, ok, i+1, want)
		}
		now = now.Add(want + time.Second)
	}

	// A scan records new bytes for the node: the count starts over.
	if _, err := e.db.ExecInTx(context.Background(),
		"UPDATE media_nodes SET size_bytes = size_bytes + 1 WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if s := process(t, w); s.Changed != 1 {
		t.Fatalf("pass after new bytes = %+v, want one changed", s)
	}
	if a, _ := e.attempt(t, id); a.Attempts != 1 || a.RetryAt != now.Add(time.Hour).Unix() {
		t.Fatalf("attempt after new bytes = %+v, want attempts 1 retry in 1h", a)
	}
}

// TestRepeatedErrorsDoNotBackOff: an unreadable file (an unmounted share)
// is retried after the base wait every time, so it is read again on the
// first pass after it is back; an ERROR does not inherit a CHANGED count.
func TestRepeatedErrorsDoNotBackOff(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, e.tier3ID, e.archive, "master.mov", "master bytes")
	n := e.get(t, id)
	path := n.FilePath
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	w := e.worker(DefaultPolicy, WithClock(func() time.Time { return now }))

	for i := range 4 {
		if s := process(t, w); s.Errored != 1 {
			t.Fatalf("pass %d = %+v, want one errored", i, s)
		}
		a, ok := e.attempt(t, id)
		if !ok || a.State != StateError || a.Attempts != int64(i+1) || a.RetryAt != now.Add(time.Hour).Unix() {
			t.Fatalf("pass %d attempt = %+v (found %v), want ERROR attempts %d retry in 1h", i, a, ok, i+1)
		}
		now = now.Add(time.Hour + time.Second)
	}

	// The share is back, but the file's mtime no longer matches the row:
	// the first CHANGED starts its own count rather than doubling off the
	// ERRORs.
	if err := os.WriteFile(path, []byte("master bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved := time.Unix(n.MtimeUnix+60, 0)
	if err := os.Chtimes(path, moved, moved); err != nil {
		t.Fatal(err)
	}
	if s := process(t, w); s.Changed != 1 {
		t.Fatalf("pass after the share is back = %+v, want one changed", s)
	}
	if a, _ := e.attempt(t, id); a.State != StateChanged || a.Attempts != 1 || a.RetryAt != now.Add(time.Hour).Unix() {
		t.Fatalf("attempt after ERRORs = %+v, want CHANGED attempts 1 retry in 1h", a)
	}
}

func TestRetryBackoff(t *testing.T) {
	for _, tc := range []struct {
		base  time.Duration
		prior int64
		want  time.Duration
	}{
		{time.Hour, 0, time.Hour},
		{time.Hour, 1, 2 * time.Hour},
		{time.Hour, 7, 128 * time.Hour},
		{time.Hour, 8, MaxRetryAfter},
		{time.Hour, 1000, MaxRetryAfter},
		{DefaultDuplicateRetryAfter, 5, DefaultDuplicateRetryAfter},
		{2 * MaxRetryAfter, 3, 2 * MaxRetryAfter},
		{0, 4, 0},
	} {
		if got := retryBackoff(tc.base, tc.prior); got != tc.want {
			t.Errorf("retryBackoff(%s, %d) = %s, want %s", tc.base, tc.prior, got, tc.want)
		}
	}
}

// TestIsLiveFullHashConflict: the classifier matches the error the unique
// index actually raises, so the store path records DUPLICATE rather than
// failing the batch should the index refuse a digest.
func TestIsLiveFullHashConflict(t *testing.T) {
	e := newEnv(t)
	a := e.node(t, e.tier3ID, e.archive, "a.mov", "a bytes")
	b := e.node(t, e.tier3ID, e.archive, "b.mov", "b bytes")
	ctx := context.Background()
	h := hashOf(t, "a bytes")
	if _, err := e.db.ExecInTx(ctx, "UPDATE media_nodes SET full_hash = ? WHERE id = ?", h, a); err != nil {
		t.Fatal(err)
	}
	_, err := e.db.ExecInTx(ctx, "UPDATE media_nodes SET full_hash = ? WHERE id = ?", h, b)
	if !isLiveFullHashConflict(err) {
		t.Fatalf("isLiveFullHashConflict(%v) = false, want true", err)
	}
	if isLiveFullHashConflict(nil) || isLiveFullHashConflict(errors.New("disk I/O error")) {
		t.Fatal("isLiveFullHashConflict matched an unrelated error")
	}
}
