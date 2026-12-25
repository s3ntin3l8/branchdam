package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// archive adds a Tier-3 location beside the scratch one.
func (e *retireEnv) archive(readOnly bool) (root string, id int64) {
	e.t.Helper()
	root = e.root + "-archive"
	require.NoError(e.t, os.MkdirAll(root, 0o755))
	flag := int64(0)
	if readOnly {
		flag = 1
	}
	e.tx(func(q *sqlcgen.Queries) error {
		row, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: flag,
		})
		id = row.ID
		return err
	})
	require.NoError(e.t, e.srv.guard.ReloadLocations([]storage.Location{
		{ID: e.loc, Name: "scratch", RootPath: e.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: id, Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: readOnly},
	}))
	return root, id
}

// file writes name under root and records a server-hashed node for it.
func (e *retireEnv) file(location int64, root, name string) (int64, string) {
	e.t.Helper()
	path := filepath.Join(root, name)
	require.NoError(e.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(e.t, os.WriteFile(path, []byte(name), 0o600))
	id := e.nodeAt(location, path)
	e.tx(func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(context.Background(), id)
		if err != nil {
			return err
		}
		return db.RecordFullHashSource(context.Background(), q, id, node.FullHash, db.HashSourceServer)
	})
	return id, path
}

func fileSum(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return sha256.Sum256(data)
}

func trashCopies(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(root, ".trash"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, path)
		}
		return nil
	})
	require.NoError(t, err)
	return out
}

// rejected lists ids as rejected and returns their candidate ids, in order.
func (e *retireEnv) rejected(ids ...int64) []int64 {
	e.t.Helper()
	for _, id := range ids {
		e.reject(id)
	}
	e.sync()
	items := e.list("?trigger=REJECTED")
	require.Len(e.t, items, len(ids))
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func (e *retireEnv) preview(ids ...int64) RetireActionsOutput {
	e.t.Helper()
	body, err := json.Marshal(map[string]any{"ids": ids, "action": "trash", "dryRun": true})
	require.NoError(e.t, err)
	rec := publishReq(e.t, e.srv, http.MethodPost, "/api/v1/retire/actions", string(body), "dam-admins")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())
	var out RetireActionsOutput
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &out.Body))
	return out
}

func (e *retireEnv) post(path, body string) {
	e.t.Helper()
	rec := publishReq(e.t, e.srv, http.MethodPost, path, body, "dam-admins")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestRetireTrashMovesArchiveFiles(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	root, archive := e.archive(false)
	raw, rawPath := e.file(archive, root, "d/p.arw")
	jpeg, jpegPath := e.file(archive, root, "d/p.jpg")
	srt, srtPath := e.file(archive, root, "d/p.srt")
	e.edge(raw, jpeg, "CAMERA_PAIR")
	e.edge(raw, srt, "PROXY_OF")
	sums := map[string][32]byte{rawPath: fileSum(t, rawPath), jpegPath: fileSum(t, jpegPath), srtPath: fileSum(t, srtPath)}
	ids := e.rejected(raw)
	size := int64(0)
	e.tx(func(q *sqlcgen.Queries) error {
		for _, id := range []int64{raw, jpeg, srt} {
			node, err := q.GetMediaNodeByID(context.Background(), id)
			if err != nil {
				return err
			}
			size += node.SizeBytes
		}
		return nil
	})

	preview := e.preview(ids...)
	require.Equal(t, 1, preview.Body.Succeeded, preview.Body.Results)
	require.NotNil(t, preview.Body.Trash)
	assert.Equal(t, 3, preview.Body.Trash.Files)
	assert.Equal(t, size, preview.Body.Trash.Bytes)
	assert.Greater(t, preview.Body.Trash.DeleteAfter, clock.Unix())
	assert.Equal(t, "ACTIVE", e.state(raw))
	assert.FileExists(t, rawPath)
	assert.NoDirExists(t, filepath.Join(root, ".trash"))
	assert.Len(t, e.list(""), 1)

	out := e.act("trash", ids...)
	require.Equal(t, 1, out.Body.Succeeded, out.Body.Results)
	assert.Equal(t, preview.Body.Trash.Files, out.Body.Trash.Files)
	assert.Empty(t, out.Body.Results[0].Note)
	for path := range sums {
		assert.NoFileExists(t, path)
	}
	assert.Len(t, trashCopies(t, root), 3)

	e.post("/api/v1/assets/"+strconv.FormatInt(raw, 10)+"/restore", "")
	for path, sum := range sums {
		assert.Equal(t, sum, fileSum(t, path), path)
	}
	assert.Equal(t, "ACTIVE", e.state(srt))
	assert.Empty(t, trashCopies(t, root))
}

func TestOtherTrashKeepsArchiveBytes(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	root, archive := e.archive(false)
	id, path := e.file(archive, root, "a.jpg")
	e.post("/api/v1/assets/"+strconv.FormatInt(id, 10)+"/trash", `{"keepExports":false}`)
	assert.Equal(t, "TRASHED", e.state(id))
	assert.FileExists(t, path)
	assert.NoDirExists(t, filepath.Join(root, ".trash"))
}

func TestRetireTrashOnReadOnlyArchive(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	root, archive := e.archive(true)
	id, path := e.file(archive, root, "a.jpg")
	ids := e.rejected(id)

	preview := e.preview(ids...)
	assert.Zero(t, preview.Body.Trash.Files)
	assert.Equal(t, retireNoteReadOnly, preview.Body.Results[0].Note)

	out := e.act("trash", ids...)
	require.Equal(t, 1, out.Body.Succeeded, out.Body.Results)
	assert.Equal(t, retireNoteReadOnly, out.Body.Results[0].Note)
	assert.Equal(t, "TRASHED", e.state(id))
	assert.FileExists(t, path)
}

// A file that cannot be moved leaves its whole item untouched.
func TestRetireTrashBatchFailureIsPerFile(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	root, archive := e.archive(false)
	a, aPath := e.file(archive, root, "a.jpg")
	b, bPath := e.file(archive, root, "b.jpg")
	srt, srtPath := e.file(archive, root, "blocked/b.srt")
	e.edge(b, srt, "PROXY_OF")
	ids := e.rejected(a, b)
	// The companion's .trash/ directory cannot be made.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".trash"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".trash", "blocked"), nil, 0o600))

	out := e.act("trash", ids...)
	assert.Equal(t, 1, out.Body.Succeeded, out.Body.Results)
	assert.Equal(t, 1, out.Body.Failed, out.Body.Results)
	assert.NoFileExists(t, aPath)
	assert.Equal(t, "TRASHED", e.state(a))
	assert.FileExists(t, bPath)
	assert.FileExists(t, srtPath)
	assert.Equal(t, "ACTIVE", e.state(b))
	assert.Equal(t, "ACTIVE", e.state(srt))
}

// A refused item does not spill into the preview of the ones after it.
func TestRetireTrashPreviewAfterRefusal(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	root, archive := e.archive(false)
	a, _ := e.file(archive, root, "a.arw")
	aJPEG, _ := e.file(archive, root, "a.jpg")
	film, _ := e.file(archive, root, "film.mp4")
	b, _ := e.file(archive, root, "b.jpg")
	e.edge(a, aJPEG, "CAMERA_PAIR")
	e.edge(aJPEG, film, "USED_IN")
	ids := e.rejected(a, b)

	preview := e.preview(ids...)
	assert.Equal(t, 1, preview.Body.Succeeded, preview.Body.Results)
	assert.Equal(t, 1, preview.Body.Failed)
	assert.Equal(t, 1, preview.Body.Trash.Files)
	out := e.act("trash", ids...)
	assert.Equal(t, preview.Body.Results, out.Body.Results)
	assert.Equal(t, preview.Body.Trash.Files, out.Body.Trash.Files)
}

func (e *retireEnv) purgeWorker() *prune.TrashWorker {
	return prune.NewTrashWorker(e.srv.guard, func() int { return 30 }, nil,
		prune.WithTrashTimes(pipeline.TrashTimeLookup(e.srv.db, nil)),
		prune.WithTrashHold(pipeline.TrashHoldLookup(e.srv.db)),
		prune.WithReconcile(pipeline.ReconcilePurgedTrash(e.srv.db, e.srv.guard, nil)))
}

// Not parallel: the clock is frozen for the whole process.
func TestRetireTrashedArchiveFileIsPurgedAfterRetention(t *testing.T) {
	trashedAt := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	clock.Freeze(trashedAt)
	t.Cleanup(clock.Unfreeze)
	e := newRetireEnv(t, true)
	root, archive := e.archive(false)
	gone, gonePath := e.file(archive, root, "gone.jpg")
	// master is the only verified copy of a proxy pruned from scratch.
	master, masterPath := e.file(archive, root, "master.mp4")
	proxy, proxyPath := e.file(e.loc, e.root, "proxy.mp4")
	e.edge(master, proxy, "PROXY_OF")
	require.NoError(t, os.Remove(proxyPath))
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(context.Background(), proxy) })

	ids := e.rejected(gone, master)
	preview := e.preview(ids...)
	assert.Equal(t, 1, preview.Body.Trash.Files)
	assert.Equal(t, trashedAt.Add(30*24*time.Hour).Unix(), preview.Body.Trash.DeleteAfter)
	assert.Equal(t, retireNoteHeld, preview.Body.Results[1].Note)
	out := e.act("trash", ids...)
	require.Equal(t, 2, out.Body.Succeeded, out.Body.Results)
	assert.Equal(t, preview.Body.Results, out.Body.Results)
	assert.Equal(t, 1, out.Body.Trash.Files)
	assert.NoFileExists(t, gonePath)
	assert.NoFileExists(t, masterPath)

	ctx := context.Background()
	clock.Freeze(trashedAt.Add(30*24*time.Hour - time.Minute))
	res, err := e.purgeWorker().PurgeOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.FilesPurged)
	assert.Empty(t, res.Held)
	assert.Len(t, trashCopies(t, root), 2)

	clock.Freeze(trashedAt.Add(30*24*time.Hour + time.Minute))
	res, err = e.purgeWorker().PurgeOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.FilesPurged)
	require.Len(t, res.Held, 1)
	assert.Contains(t, res.Held[0].Path, "master.")
	assert.Equal(t, []string{res.Held[0].Path}, trashCopies(t, root))
	purged, err := e.srv.db.Reader.IsNodePurged(ctx, gone)
	require.NoError(t, err)
	assert.True(t, purged)

	// A permanent delete by hand is refused too.
	_, err = pipeline.PurgeTrashedAsset(ctx, e.srv.db, e.srv.guard, nil, master, sql.NullInt64{})
	require.ErrorIs(t, err, pipeline.ErrPurgeOnlyVerifiedCopy)
	assert.Len(t, trashCopies(t, root), 1)
}
