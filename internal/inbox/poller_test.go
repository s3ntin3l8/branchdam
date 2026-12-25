package inbox

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type env struct {
	db                   *db.DB
	guard                *storage.Guard
	p                    *Poller
	box, archive         string
	boxID, archiveID     int64
	notified, nodeSerial int
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	e := &env{db: database, box: realDir(t), archive: realDir(t)}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		box, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "box", RootPath: e.box, Tier: "TIER1_LOCAL_SCRATCH", Inbox: 1,
		})
		if err != nil {
			return err
		}
		arch, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE",
		})
		e.boxID, e.archiveID = box.ID, arch.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.guard = storage.NewGuard([]storage.Location{
		{ID: e.boxID, Name: "box", RootPath: e.box, Tier: "TIER1_LOCAL_SCRATCH", Inbox: true},
		{ID: e.archiveID, Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"},
	})
	e.p = NewPoller(database, e.guard, nil, WithNotify(func() { e.notified++ }))
	return e
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hashOf(t *testing.T, content string) string {
	t.Helper()
	h, err := hashing.FullHash(bytes.NewReader([]byte(content)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// node writes content to an archive file and records a live node for it whose
// full_hash is that of recorded.
func (e *env) node(t *testing.T, name, content, recorded string) int64 {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(e.archive, name)
	write(t, path, content)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := hashOf(t, recorded)
	e.nodeSerial++
	var id int64
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-" + name, StorageLocationID: e.archiveID, FilePath: path, FileName: name,
			FileExt: ".mov", SizeBytes: info.Size(), MtimeUnix: info.ModTime().Unix(), FullHash: &hash,
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) poll(t *testing.T, times int) {
	t.Helper()
	for range times {
		if err := e.p.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *env) items(t *testing.T) []sqlcgen.InboxItem {
	t.Helper()
	rows, err := e.db.Reader.ListInboxItems(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (e *env) only(t *testing.T) sqlcgen.InboxItem {
	t.Helper()
	rows := e.items(t)
	if len(rows) != 1 {
		t.Fatalf("items = %+v, want one", rows)
	}
	return rows[0]
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestPollHoldsOnlyAStableFile(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.box, "a.mov")
	for _, content := range []string{"1", "12", "123"} {
		write(t, path, content)
		e.poll(t, 1)
		if got := e.only(t); got.State != StateWaiting {
			t.Fatalf("growing file: state = %s, want WAITING", got.State)
		}
	}
	e.poll(t, 1)
	got := e.only(t)
	if got.State != StateHeld || got.Reason.String != ReasonNoMatch || got.FullHash.String != hashOf(t, "123") {
		t.Fatalf("stable file = %+v, want HELD no_match", got)
	}
	if !exists(path) || e.notified == 0 {
		t.Fatalf("held file removed or nothing notified (notified %d)", e.notified)
	}
	write(t, path, "1234")
	e.poll(t, 1)
	if got := e.only(t); got.State != StateWaiting || got.FullHash.Valid {
		t.Fatalf("changed file = %+v, want WAITING with no hash", got)
	}
}

func TestPollFilesADuplicateOfAnArchivedFile(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, "m.mov", "master", "master")
	path := filepath.Join(e.box, "copy.mov")
	write(t, path, "master")
	e.poll(t, 2)
	got := e.only(t)
	if got.State != StateFiled || got.FiledNodeID.Int64 != id {
		t.Fatalf("duplicate = %+v, want FILED against %d", got, id)
	}
	if exists(path) || !exists(filepath.Join(e.archive, "m.mov")) {
		t.Fatal("want the inbox copy gone and the archive file kept")
	}
	// The row is history: a later pass keeps it, and the same name can return.
	write(t, path, "other")
	e.poll(t, 2)
	if rows := e.items(t); len(rows) != 2 {
		t.Fatalf("items = %+v, want the FILED row and a new one", rows)
	}
}

func TestPollMatchesTheIngestHashOfARewrittenFile(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, "m.mov", "original", "original")
	ctx := context.Background()
	archived := filepath.Join(e.archive, "m.mov")
	write(t, archived, "rewritten by the server")
	info, err := os.Stat(archived)
	if err != nil {
		t.Fatal(err)
	}
	fast := "0123456789abcdef"
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: id, SizeBytes: info.Size(), MtimeUnix: info.ModTime().Unix(), FastHash: &fast,
		})
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.box, "again.mov")
	write(t, path, "original")
	e.poll(t, 2)
	if got := e.only(t); got.State != StateFiled || got.FiledNodeID.Int64 != id || exists(path) {
		t.Fatalf("item = %+v, want FILED and removed", got)
	}
}

func TestPollKeepsAFileTheArchiveDoesNotProve(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *env, inboxPath string)
	}{
		{"archive file differs", func(t *testing.T, e *env, p string) {
			e.node(t, "m.mov", "damaged", "master")
			write(t, p, "master")
		}},
		{"archive file gone", func(t *testing.T, e *env, p string) {
			e.node(t, "m.mov", "master", "master")
			if err := os.Remove(filepath.Join(e.archive, "m.mov")); err != nil {
				t.Fatal(err)
			}
			write(t, p, "master")
		}},
		{"hard link to the archive file", func(t *testing.T, e *env, p string) {
			e.node(t, "m.mov", "master", "master")
			if err := os.Link(filepath.Join(e.archive, "m.mov"), p); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			path := filepath.Join(e.box, "copy.mov")
			tc.setup(t, e, path)
			e.poll(t, 2)
			got := e.only(t)
			if got.State != StateHeld || got.Reason.String != ReasonDuplicateUnverified || !exists(path) {
				t.Fatalf("item = %+v (file present %v), want HELD duplicate_unverified", got, exists(path))
			}
		})
	}
}

func TestDismissedFileStaysDismissedUntilItChanges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	path := filepath.Join(e.box, "a.mov")
	write(t, path, "one")
	e.poll(t, 2)
	id := e.only(t).ID
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.DismissInboxItem(ctx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 2)
	if got := e.only(t); got.State != StateDismissed {
		t.Fatalf("state = %s, want DISMISSED", got.State)
	}
	// Gone for a moment (a share that dropped out), then back unchanged.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	aside := filepath.Join(e.box, ".aside")
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 1)
	if err := os.Rename(aside, path); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 1)
	if got := e.only(t); got.State != StateDismissed {
		t.Fatalf("after a reappearance: state = %s, want DISMISSED", got.State)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 2)
	if got := e.only(t); got.State != StateHeld {
		t.Fatalf("changed file: state = %s, want HELD", got.State)
	}
}

func TestPollClosesTheRowOfADeletedFile(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.box, "a.mov")
	write(t, path, "one")
	e.poll(t, 2)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 1)
	if rows := e.items(t); len(rows) != 0 {
		t.Fatalf("items = %+v, want none", rows)
	}
}

func TestPollWithTheFolderMissingChangesNothing(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.box, "held.mov"), "one")
	e.poll(t, 2)
	write(t, filepath.Join(e.box, "waiting.mov"), "two")
	e.poll(t, 1)
	before := e.items(t)
	if err := os.Rename(e.box, e.box+".gone"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(e.box + ".gone") })
	e.poll(t, 2)
	after := e.items(t)
	if len(before) != 2 || len(after) != 2 || before[0] != after[0] || before[1] != after[1] {
		t.Fatalf("rows changed: %+v -> %+v", before, after)
	}
}

func TestPollSkipsWhatIsNotAFinishedFile(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{".hidden", "~lock", "back~", "x.tmp", "X.PART"} {
		write(t, filepath.Join(e.box, name), "x")
	}
	if err := os.Mkdir(filepath.Join(e.box, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.box, "sub", "deep.mov"), "x")
	// Links that lead out of the inbox, to a file and to a folder.
	e.node(t, "m.mov", "master", "master")
	for name, target := range map[string]string{"link.mov": filepath.Join(e.archive, "m.mov"), "dir": e.archive} {
		if err := os.Symlink(target, filepath.Join(e.box, name)); err != nil {
			t.Fatal(err)
		}
	}
	e.poll(t, 2)
	if rows := e.items(t); len(rows) != 0 {
		t.Fatalf("items = %+v, want none", rows)
	}
	if !exists(filepath.Join(e.archive, "m.mov")) {
		t.Fatal("archive file removed")
	}
}

func TestRestOfTheServerLeavesTheInboxAlone(t *testing.T) {
	e := newEnv(t)
	old := time.Unix(1, 0)
	part := filepath.Join(e.box, "render.part")
	trash := filepath.Join(e.box, ".trash", "t.mov")
	if err := os.Mkdir(filepath.Dir(trash), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{part, trash} {
		write(t, p, "x")
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	pipeline.CleanupStalePartFiles(context.Background(), e.guard, time.Hour, nil)
	if _, err := prune.PurgeAllTrash(context.Background(), e.guard, 1, time.Unix(1<<31, 0), nil); err != nil {
		t.Fatal(err)
	}
	if !exists(part) || !exists(trash) {
		t.Fatal("a clean-up removed a file from the inbox")
	}
	// No agent payload can name a node there.
	if _, _, err := e.guard.ResolveUntrusted(filepath.Join(e.box, "a.mov")); err == nil {
		t.Fatal("ResolveUntrusted accepted an inbox path")
	}
}

func TestCheckRoots(t *testing.T) {
	e := newEnv(t)
	if err := CheckRoots(e.guard); err != nil {
		t.Fatal(err)
	}
	nested := storage.NewGuard(append(e.guard.Locations(),
		storage.Location{ID: 9, Name: "nested", RootPath: filepath.Join(e.box, "x"), Tier: "PROJECTS"}))
	if err := CheckRoots(nested); err == nil {
		t.Fatal("want an overlap error")
	}
}

func TestPollKeepsRowsWhenTheShareUnmounts(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.box, "a.mov"), "one")
	e.poll(t, 2)
	before := e.only(t)
	// An unmounted mount point: an empty folder where the share was.
	if err := os.Rename(e.box, e.box+".share"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(e.box + ".share") })
	if err := os.Mkdir(e.box, 0o755); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 2)
	if got := e.only(t); got != before {
		t.Fatalf("row changed: %+v -> %+v", before, got)
	}
}

func TestRemoveFiledPutsBackAFileThatIsTheArchiveCopy(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.box, "a.mov")
	write(t, path, "one")
	box, _ := Location(e.guard)
	// The archive path stops opening once the inbox file is moved, as it
	// would if both named one file through two mounts.
	info := lstat(t, path)
	if err := e.p.removeFiled(box, sqlcgen.InboxItem{ID: 1, Path: path}, info, path, info); err == nil {
		t.Fatal("want an error")
	}
	if !exists(path) || exists(filepath.Join(e.box, ".filing-1")) {
		t.Fatal("file was not put back")
	}
}

// Each case changes a file after it was read, as a writer on the share could
// between the checks and the move.
func TestRemoveFiledKeepsAFileWhenEitherSideChanged(t *testing.T) {
	for name, change := range map[string]string{"inbox": "box", "archive": "archive"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			path := filepath.Join(e.box, "a.mov")
			master := filepath.Join(e.archive, "a.mov")
			write(t, path, "one")
			write(t, master, "one")
			info, proof := lstat(t, path), lstat(t, master)
			changed := map[string]string{"box": path, "archive": master}[change]
			write(t, changed, "a newer export")
			box, _ := Location(e.guard)
			if err := e.p.removeFiled(box, sqlcgen.InboxItem{ID: 1, Path: path}, info, master, proof); err == nil {
				t.Fatal("want an error")
			}
			if !exists(path) || exists(filepath.Join(e.box, ".filing-1")) {
				t.Fatal("file was not put back")
			}
		})
	}
}

func TestPutBackDoesNotReplaceANewFile(t *testing.T) {
	unsupported := func(string, string) error { return syscall.EINVAL }
	noLinks := func(string, string) error { return syscall.EPERM }
	denied := func(string, string) error { return fs.ErrPermission }
	for name, seam := range map[string]struct{ rename, link func(string, string) error }{
		"renameat2":   {},
		"hardlink":    {rename: unsupported},
		"reservation": {rename: unsupported, link: noLinks},
		// Guard.Link opens the source, so an unreadable file fails there.
		"unreadable": {rename: unsupported, link: denied},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.p.moveOps = storage.MoveOps{RenameNoReplace: seam.rename, Link: seam.link}
			path := filepath.Join(e.box, "a.mov")
			aside := filepath.Join(e.box, ".filing-1")
			recovered := filepath.Join(e.box, "recovered-1-a.mov")
			box, _ := Location(e.guard)
			item := sqlcgen.InboxItem{ID: 1, Path: path, FileName: "a.mov"}
			check := func(want map[string]string) {
				t.Helper()
				for p, w := range want {
					if got, err := os.ReadFile(p); err != nil || string(got) != w {
						t.Fatalf("%s = %q, %v; want %q", p, got, err, w)
					}
				}
			}

			write(t, aside, "old")
			write(t, path, "new")
			if err := e.p.putBack(box, item, aside); err != nil {
				t.Fatal(err)
			}
			check(map[string]string{path: "new", recovered: "old"})

			write(t, aside, "older")
			if err := e.p.putBack(box, item, aside); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("err = %v, want fs.ErrExist", err)
			}
			check(map[string]string{path: "new", recovered: "old", aside: "older"})

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := e.p.putBack(box, item, aside); err != nil {
				t.Fatal(err)
			}
			check(map[string]string{path: "older", recovered: "old"})
		})
	}
}

func lstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestPollIgnoresAnIngestHashThatAnotherNodeHolds(t *testing.T) {
	e := newEnv(t)
	id := e.node(t, "m.mov", "master", "master")
	copyID := e.node(t, "m_1.mov", "take two", "take two")
	ctx := context.Background()
	// As migration 00097 guessed it, with the copy since trashed.
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, copyID) }); err != nil {
		t.Fatal(err)
	}
	hash := hashOf(t, "take two")
	nodes, err := e.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil || len(nodes) != 0 {
		t.Fatalf("candidates = %+v, %v; want none (node %d only)", nodes, err, id)
	}
}
