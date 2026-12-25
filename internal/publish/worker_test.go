package publish_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// shot is 2025-06-01T23:30:00Z.
const shot = 1748820600

type fixture struct {
	t       *testing.T
	db      *db.DB
	guard   *storage.Guard
	archive string
	exports string
	archID  int64
	userID  int64
	enabled bool
	scans   int
	w       *publish.Worker
}

func (f *fixture) TriggerScan(context.Context) error { f.scans++; return nil }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	database, err := db.Open(ctx, filepath.Join(root, "publish.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	f := &fixture{t: t, db: database, enabled: true,
		archive: filepath.Join(root, "archive"), exports: filepath.Join(root, "exports")}
	require.NoError(t, os.MkdirAll(f.archive, 0o755))
	require.NoError(t, os.MkdirAll(f.exports, 0o755))
	var locs []storage.Location
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, l := range []storage.Location{
			{Name: "archive", RootPath: f.archive, Tier: "TIER3_MASTER_ARCHIVE"},
			{Name: "exports", RootPath: f.exports, Tier: "TIER2_EXPORTS"},
		} {
			row, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: l.Name, RootPath: l.RootPath, Tier: l.Tier,
			})
			if err != nil {
				return err
			}
			l.ID = row.ID
			locs = append(locs, l)
		}
		user, err := q.CreateAttributionUser(ctx, sqlcgen.CreateAttributionUserParams{
			AuthProvider: "test", ExternalUid: "u", Username: "u",
		})
		f.userID = user
		return err
	}))
	f.archID = locs[0].ID
	f.guard = storage.NewGuard(locs)
	f.w = f.worker()
	return f
}

func (f *fixture) worker() *publish.Worker {
	return publish.NewWorker(f.db, f.guard, nil,
		func() bool { return f.enabled }, func() string { return f.exports },
		publish.WithScanner(f))
}

// source writes a file into the archive and its node.
func (f *fixture) source(rel, content string) sqlcgen.MediaNode {
	f.t.Helper()
	return f.sourceExt(rel, content, "jpg")
}

func (f *fixture) sourceExt(rel, content, ext string) sqlcgen.MediaNode {
	f.t.Helper()
	path := filepath.Join(f.archive, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(f.t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(f.t, os.Chtimes(path, time.Unix(shot, 0), time.Unix(shot, 0)))
	var node sqlcgen.MediaNode
	require.NoError(f.t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: f.archID, FilePath: path, FileName: filepath.Base(path),
			FileExt: ext, SizeBytes: int64(len(content)), MtimeUnix: shot,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: shot, Valid: true},
		})
		return err
	}))
	return node
}

func (f *fixture) choose(id int64, action publish.Action) {
	f.t.Helper()
	require.NoError(f.t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := q.SetPublishAction(context.Background(), sqlcgen.SetPublishActionParams{
			NodeID: id, Choice: sql.NullString{String: string(action), Valid: true}, UserID: f.userID,
		}); err != nil {
			return err
		}
		return q.MarkPublishDirty(context.Background(), id)
	}))
}

func (f *fixture) pass() {
	f.t.Helper()
	require.NoError(f.t, f.w.Pass(context.Background(), false))
}

func (f *fixture) row(id int64) sqlcgen.PublishedCopy {
	f.t.Helper()
	row, err := f.db.Reader.GetPublishedCopyBySource(context.Background(), id)
	require.NoError(f.t, err)
	return row
}

func (f *fixture) node(id int64) sqlcgen.MediaNode {
	f.t.Helper()
	n, err := f.db.Reader.GetMediaNodeByID(context.Background(), id)
	require.NoError(f.t, err)
	return n
}

func (f *fixture) day(name string) string {
	return filepath.Join(f.exports, "2025", "2025-06-01", name)
}

// files lists everything under exports.
func (f *fixture) files() []string {
	f.t.Helper()
	var out []string
	require.NoError(f.t, filepath.WalkDir(f.exports, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, path)
		}
		return err
	}))
	return out
}

func (f *fixture) dirty() int64 {
	f.t.Helper()
	n, err := f.db.Reader.CountPublishDirty(context.Background())
	require.NoError(f.t, err)
	return n
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	ai, err := os.Stat(a)
	require.NoError(t, err)
	bi, err := os.Stat(b)
	require.NoError(t, err)
	return os.SameFile(ai, bi)
}

func crossDevice(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EXDEV} }

func (f *fixture) assertPublished(id int64, path, method string) {
	f.t.Helper()
	row := f.row(id)
	assert.Equal(f.t, publish.StatePublished, row.State, row.Error)
	assert.Equal(f.t, path, row.Path)
	assert.Equal(f.t, method, row.Method)
	assert.Equal(f.t, []string{path}, f.files())
	require.True(f.t, row.CopyNodeID.Valid)
	copyNode := f.node(row.CopyNodeID.Int64)
	assert.Equal(f.t, "ACTIVE", copyNode.LifecycleState)
	assert.Equal(f.t, path, copyNode.FilePath)
	edges, err := f.db.Reader.ListEdgesBySource(context.Background(), id)
	require.NoError(f.t, err)
	var found bool
	for _, e := range edges {
		if e.TargetNodeID == copyNode.ID {
			found = e.RelationshipType == "FINAL_EXPORT" && e.Resolver == "immich_export"
		}
	}
	assert.True(f.t, found, "FINAL_EXPORT edge to the copy")
}

func (f *fixture) assertRemoved(id int64) {
	f.t.Helper()
	row := f.row(id)
	assert.Equal(f.t, publish.StateRemoved, row.State, row.Error)
	assert.Empty(f.t, f.files())
	if row.CopyNodeID.Valid {
		assert.Equal(f.t, "ARCHIVED", f.node(row.CopyNodeID.Int64).LifecycleState)
	}
}

func TestWorkerPublishUnpublishPublishAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	path := f.day("a.jpg")
	f.assertPublished(src.ID, path, "LINK")
	assert.True(t, sameFile(t, src.FilePath, path))
	assert.Zero(t, f.dirty())
	assert.Equal(t, 1, f.scans)
	first := f.row(src.ID).CopyNodeID.Int64

	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Equal(t, 1, f.scans, "nothing changed, so no scan")

	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	f.assertRemoved(src.ID)
	assert.FileExists(t, src.FilePath)

	// A later date correction does not move the stored path.
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.AdoptPublishedNode(context.Background(), sqlcgen.AdoptPublishedNodeParams{ID: src.ID, SizeBytes: 5, MtimeUnix: shot + 86400*40})
	}))
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	f.assertPublished(src.ID, path, "LINK")
	assert.Equal(t, first, f.row(src.ID).CopyNodeID.Int64, "the copy's node is re-activated")
}

func TestWorkerDisabledWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.enabled = false
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Empty(t, f.files())
	_, err := f.db.Reader.GetPublishedCopyBySource(context.Background(), src.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.Zero(t, f.dirty(), "marks do not pile up")
	assert.Zero(t, f.scans)

	f.enabled = true
	f.pass()
	assert.Len(t, f.files(), 1, "the dropped mark is found again")
}

func TestWorkerNameCollisions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(f.day("a.jpg")), 0o755))
	require.NoError(t, os.WriteFile(f.day("a.jpg"), []byte("someone else's"), 0o644))
	one := f.source("x/a.jpg", "one")
	two := f.source("y/a.jpg", "two")
	f.choose(one.ID, publish.ActionPublish)
	f.choose(two.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, f.day("a_2.jpg"), f.row(one.ID).Path)
	assert.Equal(t, f.day("a_3.jpg"), f.row(two.ID).Path)

	// A removed copy's path stays reserved.
	f.choose(one.ID, publish.ActionUnpublish)
	f.pass()
	three := f.source("z/a.jpg", "three")
	f.choose(three.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, f.day("a_4.jpg"), f.row(three.ID).Path)
	got, err := os.ReadFile(f.day("a.jpg"))
	require.NoError(t, err)
	assert.Equal(t, "someone else's", string(got))
}

func TestWorkerMissingSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	require.NoError(t, os.Remove(src.FilePath))
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	row := f.row(src.ID)
	assert.Equal(t, publish.StateFailed, row.State)
	assert.NotEmpty(t, row.Error)
	assert.Positive(t, row.NextRetryUnix)
	assert.Empty(t, f.files())

	require.NoError(t, os.WriteFile(src.FilePath, []byte("photo"), 0o644))
	require.NoError(t, f.w.Pass(context.Background(), true))
	f.assertPublished(src.ID, f.day("a.jpg"), "LINK")
	assert.Empty(t, f.row(src.ID).Error)
}

// TestWorkerRepublishesAResavedSource covers a new version of the file at the
// same archive path.
func TestWorkerRepublishesAResavedSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.source("a.jpg", "photo")
	f.choose(old.ID, publish.ActionPublish)
	f.pass()
	require.NoError(t, os.Remove(old.FilePath))
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(context.Background(), old.ID)
	}))
	next := f.source("a.jpg", "photo again")
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := q.SetSupersededBy(context.Background(), sqlcgen.SetSupersededByParams{
			ID: old.ID, SupersededBy: sql.NullInt64{Int64: next.ID, Valid: true},
		}); err != nil {
			return err
		}
		return q.CopyPublishOverride(context.Background(), sqlcgen.CopyPublishOverrideParams{
			SuccessorID: next.ID, SupersededID: old.ID,
		})
	}))

	f.pass() // no full pass needed
	f.assertPublished(next.ID, f.day("a.jpg"), "LINK")
	assert.True(t, sameFile(t, next.FilePath, f.day("a.jpg")))
}

func TestWorkerKeepsTheLastCopy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	require.NoError(t, os.Remove(src.FilePath))
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	assert.Equal(t, publish.StateConflict, f.row(src.ID).State)
	assert.Equal(t, []string{f.day("a.jpg")}, f.files())
}

func TestWorkerCopiesAcrossFilesystems(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.w.SetLink(crossDevice)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	path := f.day("a.jpg")
	f.assertPublished(src.ID, path, "COPY")
	assert.False(t, sameFile(t, src.FilePath, path))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "photo", string(got))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.EqualValues(t, shot, info.ModTime().Unix())

	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Equal(t, 1, f.scans)

	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	f.assertRemoved(src.ID)
}

func TestWorkerReplacesAStaleCopy(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]bool{"hardlink": true, "copy": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if !link {
				f.w.SetLink(crossDevice)
			}
			src := f.source("a.jpg", "photo")
			f.choose(src.ID, publish.ActionPublish)
			f.pass()
			// A metadata write replaces the file, with a new inode.
			tmp := src.FilePath + ".tmp"
			require.NoError(t, os.WriteFile(tmp, []byte("photo with tags"), 0o644))
			require.NoError(t, os.Rename(tmp, src.FilePath))

			require.NoError(t, f.w.Pass(context.Background(), true))
			assert.Equal(t, publish.StatePublished, f.row(src.ID).State, f.row(src.ID).Error)
			got, err := os.ReadFile(f.day("a.jpg"))
			require.NoError(t, err)
			assert.Equal(t, "photo with tags", string(got))
			assert.Equal(t, []string{f.day("a.jpg")}, f.files())
			assert.Equal(t, 2, f.scans)
		})
	}
}

// TestWorkerRedoesDerivedDataOfAReplacedCopy: the node is kept, but its
// thumbnail shows the old content.
func TestWorkerRedoesDerivedDataOfAReplacedCopy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	id := f.row(src.ID).CopyNodeID.Int64
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		require.NoError(t, q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{ID: id, ThumbState: "READY"}))
		require.NoError(t, q.UpdateMediaNodePHash(ctx, sqlcgen.UpdateMediaNodePHashParams{
			ID: id, Phash: sql.NullInt64{Int64: 1, Valid: true},
		}))
		require.NoError(t, q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{
			ID: id, ProbeFingerprint: "old",
		}))
		_, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
			ID: id, State: "READY", Version: "1", Attempts: 1, FromState: f.node(id).PreviewClipState,
		})
		require.NoError(t, err)
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: id, Source: "internal", Key: probe.PHashSourceMetadataKey, Value: probe.PHashSourceUnavailable,
		})
	}))

	tmp := src.FilePath + ".tmp"
	require.NoError(t, os.WriteFile(tmp, []byte("edited"), 0o644))
	require.NoError(t, os.Rename(tmp, src.FilePath))
	require.NoError(t, f.w.Pass(context.Background(), true))

	assert.Equal(t, id, f.row(src.ID).CopyNodeID.Int64)
	node := f.node(id)
	assert.Equal(t, "PENDING", node.ThumbState)
	assert.False(t, node.Phash.Valid)
	assert.Equal(t, "NONE", node.PreviewClipState)
	assert.Empty(t, node.PreviewClipVersion)
	assert.Zero(t, node.PreviewClipAttempts)
	assert.Empty(t, node.ProbeFingerprint)
	_, err := f.db.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
		NodeID: id, Source: "internal", Key: probe.PHashSourceMetadataKey,
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestWorkerReplacesARewriteTheSampledHashMisses: same size and mtime, and
// bytes that differ only between the windows FastHash reads.
func TestWorkerReplacesARewriteTheSampledHashMisses(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.w.SetLink(crossDevice)
	content := []byte(strings.Repeat("a", 10<<20))
	src := f.source("a.jpg", string(content))
	f.choose(src.ID, publish.ActionPublish)
	f.pass()

	content[3<<20] = 'b'
	require.NoError(t, os.WriteFile(src.FilePath, content, 0o644))
	require.NoError(t, os.Chtimes(src.FilePath, time.Unix(shot, 0), time.Unix(shot, 0)))
	require.NoError(t, f.w.Pass(context.Background(), true))

	got, err := os.ReadFile(f.day("a.jpg"))
	require.NoError(t, err)
	assert.Equal(t, byte('b'), got[3<<20])
	assert.Equal(t, publish.StatePublished, f.row(src.ID).State)
}

// TestWorkerNeverRemovesWhatItDidNotWrite covers a replaced and an edited file.
func TestWorkerNeverRemovesWhatItDidNotWrite(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		copied bool
		change func(t *testing.T, path string)
	}{
		"replaced link": {change: func(t *testing.T, path string) {
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.WriteFile(path, []byte("mine"), 0o644))
		}},
		"edited copy": {copied: true, change: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("mine!"), 0o644))
		}},
		"same size and time": {copied: true, change: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("OTHER"), 0o644))
			require.NoError(t, os.Chtimes(path, time.Unix(shot, 0), time.Unix(shot, 0)))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if tc.copied {
				f.w.SetLink(crossDevice)
			}
			src := f.source("a.jpg", "photo")
			f.choose(src.ID, publish.ActionPublish)
			f.pass()
			tc.change(t, f.day("a.jpg"))
			want, err := os.ReadFile(f.day("a.jpg"))
			require.NoError(t, err)

			f.choose(src.ID, publish.ActionUnpublish)
			f.pass()
			require.NoError(t, f.w.Pass(context.Background(), true))
			assert.Equal(t, publish.StateConflict, f.row(src.ID).State)
			got, err := os.ReadFile(f.day("a.jpg"))
			require.NoError(t, err)
			assert.Equal(t, string(want), string(got))
			orig, err := os.ReadFile(src.FilePath)
			require.NoError(t, err)
			assert.Equal(t, "photo", string(orig))
		})
	}
}

func TestWorkerForeignFileAtReservedPath(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	require.NoError(t, os.WriteFile(f.day("a.jpg"), []byte("mine"), 0o644))

	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, publish.StateConflict, f.row(src.ID).State)
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	got, err := os.ReadFile(f.day("a.jpg"))
	require.NoError(t, err)
	assert.Equal(t, "mine", string(got))
}

// TestWorkerForeignIdenticalFileStays: a conflict is remembered, so a later
// pass does not take an identical file someone put back for its own.
func TestWorkerForeignIdenticalFileStays(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	require.NoError(t, os.WriteFile(f.day("a.jpg"), []byte("photo"), 0o644))
	require.NoError(t, os.Chtimes(f.day("a.jpg"), time.Unix(shot, 0), time.Unix(shot, 0)))

	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	require.NoError(t, f.w.Pass(context.Background(), true))
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	assert.Equal(t, publish.StateConflict, f.row(src.ID).State)
	assert.Equal(t, []string{f.day("a.jpg")}, f.files())
	assert.False(t, sameFile(t, src.FilePath, f.day("a.jpg")))
}

// TestWorkerRetriesAFailedRemoval: a published copy whose removal failed is
// retried once its backoff passes, with no dirty mark or full pass.
func TestWorkerRetriesAFailedRemoval(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	dir := filepath.Dir(f.day("a.jpg"))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	row := f.row(src.ID)
	assert.NotEmpty(t, row.Error)
	assert.Positive(t, row.NextRetryUnix)
	assert.Zero(t, f.dirty())

	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyState(context.Background(), sqlcgen.SetPublishedCopyStateParams{
			ID: row.ID, State: row.State, Error: row.Error, RetryCount: row.RetryCount, NextRetryUnix: 1,
		})
	}))
	f.pass()
	f.assertRemoved(src.ID)
}

// TestWorkerArchivesAScannedNode: a scan found the file before the commit
// did, and the file is removed by the next pass.
func TestWorkerArchivesAScannedNode(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.crashAt("placed")
	var scanned sqlcgen.MediaNode
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		scanned, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "scanned", StorageLocationID: f.archID, FilePath: f.day("a.jpg"), FileName: "a.jpg",
			FileExt: "jpg", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	f.assertRemoved(src.ID)
	assert.Equal(t, "ARCHIVED", f.node(scanned.ID).LifecycleState)
}

// TestWorkerAdoptsAScannedNode: the node a scan made gets the edge, and its
// graph status follows.
func TestWorkerAdoptsAScannedNode(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.crashAt("placed")
	var scanned sqlcgen.MediaNode
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		scanned, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "scanned", StorageLocationID: f.archID, FilePath: f.day("a.jpg"), FileName: "a.jpg",
			FileExt: "jpg", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	f.pass()
	f.assertPublished(src.ID, f.day("a.jpg"), "LINK")
	assert.Equal(t, scanned.ID, f.row(src.ID).CopyNodeID.Int64)
	assert.Equal(t, "LINKED", f.node(scanned.ID).GraphStatus)
}

var errCrash = errors.New("crash")

func (f *fixture) crashAt(step string) {
	f.t.Helper()
	hit := false
	f.w.SetStep(func(name string) error {
		if name != step {
			return nil
		}
		hit = true
		return errCrash
	})
	require.ErrorIs(f.t, f.w.Pass(context.Background(), false), errCrash)
	require.True(f.t, hit)
	f.w = f.worker() // the restarted process
}

// TestWorkerRecoversFromACrash stops after every step and lets a new worker
// finish, both with the decision unchanged and with it reversed meanwhile.
func TestWorkerRecoversFromACrash(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		step   string
		copied bool
	}{
		{"reserved", false}, {"placed", false}, {"reserved", true}, {"staged", true}, {"placed", true},
	} {
		for _, reversed := range []bool{false, true} {
			name := "publish " + tc.step
			if tc.copied {
				name += " copy"
			}
			if reversed {
				name += " then unpublish"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				src := f.source("a.jpg", "photo")
				f.choose(src.ID, publish.ActionPublish)
				if tc.copied {
					f.w.SetLink(crossDevice)
				}
				f.crashAt(tc.step)
				if tc.copied {
					f.w.SetLink(crossDevice)
				}
				if reversed {
					f.choose(src.ID, publish.ActionUnpublish)
					f.pass()
					f.assertRemoved(src.ID)
					return
				}
				f.pass()
				method := "LINK"
				if tc.copied {
					method = "COPY"
				}
				f.assertPublished(src.ID, f.day("a.jpg"), method)
			})
		}
	}
	for _, step := range []string{"removing", "removed"} {
		for _, reversed := range []bool{false, true} {
			name := "remove " + step
			if reversed {
				name += " then publish"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				src := f.source("a.jpg", "photo")
				f.choose(src.ID, publish.ActionPublish)
				f.pass()
				f.choose(src.ID, publish.ActionUnpublish)
				f.crashAt(step)
				if reversed {
					f.choose(src.ID, publish.ActionPublish)
					f.pass()
					f.assertPublished(src.ID, f.day("a.jpg"), "LINK")
					return
				}
				f.pass()
				f.assertRemoved(src.ID)
			})
		}
	}
}

func TestWorkerSwapsOriginalAndEdit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	original := f.source("a.jpg", "photo")
	edit := f.source("a_edit_1.jpg", "edited")
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: original.ID, TargetNodeID: edit.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 1, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
	f.choose(original.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, []string{f.day("a_edit_1.jpg")}, f.files())

	// The copy is not a member of the group it came from.
	group, err := publish.LoadGroup(context.Background(), f.db.Reader, f.row(edit.ID).CopyNodeID.Int64, false)
	require.NoError(t, err)
	require.Len(t, group.Members, 1)
	assert.True(t, group.Members[0].Copy)

	f.choose(edit.ID, publish.ActionUnpublish)
	f.pass()
	assert.Equal(t, []string{f.day("a.jpg")}, f.files())
}

func TestWorkerRefusesAnExportPathOutsideExports(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.exports = filepath.Join(f.archive, "immich")
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	assert.NoDirExists(t, f.exports)
	assert.EqualValues(t, 1, f.dirty(), "stays dirty until the setting is fixed")
}

func TestWorkerStartAndWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	src := f.source("a.jpg", "photo")
	f.choose(src.ID, publish.ActionPublish)
	ctx, cancel := context.WithCancel(context.Background())
	f.w.Start(ctx)
	require.Eventually(t, func() bool {
		_, err := os.Stat(f.day("a.jpg"))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	cancel()
	f.w.Wait()
	for _, p := range f.files() {
		assert.False(t, strings.HasSuffix(p, ".part"))
	}
}

func TestAfterPassRunsOnlyWhilePublishing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	runs, notified := 0, 0
	w := publish.NewWorker(f.db, f.guard, nil,
		func() bool { return f.enabled }, func() string { return f.exports },
		publish.WithNotify(func() { notified++ }),
		publish.WithAfterPass(func(context.Context) (bool, error) { runs++; return true, nil }))

	f.enabled = false
	require.NoError(t, w.Pass(context.Background(), true))
	require.Zero(t, runs)

	f.enabled = true
	require.NoError(t, w.Pass(context.Background(), true))
	require.Equal(t, 1, runs)
	require.Equal(t, 1, notified, "a change by the hook is announced")
}
