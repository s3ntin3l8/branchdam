package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func publishStatus(t *testing.T, srv *Server) publishStatusDTO {
	t.Helper()
	rec := publishReq(t, srv, http.MethodGet, "/api/v1/publish/status", "", "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var dto publishStatusDTO
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &dto))
	return dto
}

// TestPublishTrashAndRestore runs the worker against the web routes.
func TestPublishTrashAndRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	archive, exports := filepath.Join(root, "archive"), filepath.Join(root, "exports")
	require.NoError(t, os.MkdirAll(archive, 0o755))
	require.NoError(t, os.MkdirAll(exports, 0o755))
	guard := storage.NewGuard(nil)
	srv := newAuditWiredServer(t, true, true, func(d *Deps) { d.Guard = guard })

	source := filepath.Join(archive, "a.jpg")
	require.NoError(t, os.WriteFile(source, []byte("photo"), 0o644))
	var id int64
	var locs []storage.Location
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, l := range []storage.Location{
			{Name: "archive", RootPath: archive, Tier: "TIER3_MASTER_ARCHIVE"},
			{Name: "exports", RootPath: exports, Tier: "TIER2_EXPORTS"},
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
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: locs[0].ID, FilePath: source, FileName: "a.jpg",
			FileExt: "jpg", SizeBytes: 5, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED",
			LifecycleState: "ACTIVE",
		})
		id = node.ID
		return err
	}))
	require.NoError(t, guard.ReloadLocations(locs))

	enabled := false
	worker := publish.NewWorker(srv.db, guard, nil,
		func() bool { return enabled }, func() string { return exports })
	pass := func() sqlcgen.PublishedCopy {
		require.NoError(t, worker.Pass(ctx, false))
		row, err := srv.db.Reader.GetPublishedCopyBySource(ctx, id)
		require.NoError(t, err)
		return row
	}

	setPublish(t, srv, "publish", id)
	require.NoError(t, worker.Pass(ctx, true))
	assert.False(t, publishStatus(t, srv).Enabled)
	assert.EqualValues(t, 1, publishStatus(t, srv).PendingWork, "the override marked the group dirty")

	enabled = true
	row := pass()
	assert.FileExists(t, row.Path)
	status := publishStatus(t, srv)
	assert.EqualValues(t, 1, status.Counts.Published)
	assert.Zero(t, status.PendingWork)
	assert.Empty(t, status.Problems)

	// keepExports=false cascades to legacy exports, but not to this copy.
	rec := publishReq(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", id), "", "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	copyNode, err := srv.db.Reader.GetMediaNodeByID(ctx, row.CopyNodeID.Int64)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", copyNode.LifecycleState)
	assert.FileExists(t, row.Path)
	assert.NoDirExists(t, filepath.Join(exports, ".trash"))

	removed := pass()
	assert.Equal(t, publish.StateRemoved, removed.State, removed.Error)
	assert.NoFileExists(t, row.Path)
	assert.FileExists(t, source)

	// An archived copy is not restored by hand.
	rec = publishReq(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", copyNode.ID), "", "dam-admins")
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	rec = publishReq(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", id), "", "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	again := pass()
	assert.Equal(t, publish.StatePublished, again.State, again.Error)
	assert.Equal(t, row.Path, again.Path)
	assert.Equal(t, row.CopyNodeID, again.CopyNodeID)
	assert.FileExists(t, row.Path)

	require.NoError(t, os.Remove(row.Path))
	require.NoError(t, os.WriteFile(row.Path, []byte("mine"), 0o644))
	setPublish(t, srv, "unpublish", id)
	pass()
	status = publishStatus(t, srv)
	assert.EqualValues(t, 1, status.Counts.Conflict)
	require.Len(t, status.Problems, 1)
	assert.Equal(t, id, status.Problems[0].NodeID)
	assert.Equal(t, row.Path, status.Problems[0].Path)
}

func TestPublishStatusNeedsAdmin(t *testing.T) {
	t.Parallel()
	srv, _, _, _ := publishLibrary(t)
	rec := publishReq(t, srv, http.MethodGet, "/api/v1/publish/status", "", "nobody")
	assert.Equal(t, http.StatusForbidden, rec.Code)
}
