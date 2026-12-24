package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// requireBroadcasts runs do and asserts how many times it nudged the hub.
// The subscriber channel coalesces nudges, so the count comes from the hub's
// generation; the channel proves a subscriber was actually nudged.
func requireBroadcasts(t *testing.T, hub *sse.Hub, want uint64, do func()) {
	t.Helper()
	notify, unsubscribe := hub.Subscribe()
	defer unsubscribe()
	before := hub.Generation()
	do()
	assert.Equal(t, want, hub.Generation()-before, "broadcast count")
	assert.Equal(t, want > 0, len(notify) == 1, "subscriber nudged")
}

func TestAssetMutationsBroadcast(t *testing.T) {
	fakeExiftoolOnPath(t)
	root := t.TempDir()
	srv, database, parent, child := inheritTestServer(t, root)
	resolved, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		})
	}))

	seedFile := func(name string) sqlcgen.MediaNode {
		path := filepath.Join(resolved, name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0o600))
		return seedInheritNode(t, database, child.StorageLocationID, path, "uuid-"+name)
	}
	deleted := seedFile("deleted.jpg")
	archived := seedFile("archived.jpg")
	_, err = database.ExecInTx(ctx, "UPDATE media_nodes SET lifecycle_state = 'ARCHIVED' WHERE id = ?1", archived.ID)
	require.NoError(t, err)
	seedSyncState(t, database, child.ID, "IMMICH", "PUSH_FAILED", "boom", 1)

	assetURL := func(id int64, suffix string) string {
		return fmt.Sprintf("/api/v1/assets/%d%s", id, suffix)
	}
	// Order matters: the child is inherited into and retried before it is
	// trashed, then restored from TRASHED.
	steps := []struct {
		name   string
		method string
		url    string
		body   any
		status int
		events uint64
	}{
		{"inherit dry run", http.MethodPost, assetURL(child.ID, "/inherit-metadata?dryRun=1"), nil, http.StatusOK, 0},
		{"inherit", http.MethodPost, assetURL(child.ID, "/inherit-metadata"), nil, http.StatusOK, 1},
		{"sync retry", http.MethodPost, assetURL(child.ID, "/sync/retry"), nil, http.StatusOK, 1},
		{"trash unknown id", http.MethodPost, assetURL(999999, "/trash"), map[string]any{"keepExports": false}, http.StatusNotFound, 0},
		{"trash", http.MethodPost, assetURL(child.ID, "/trash"), map[string]any{"keepExports": false}, http.StatusOK, 1},
		{"restore trashed", http.MethodPost, assetURL(child.ID, "/restore"), nil, http.StatusOK, 1},
		{"delete", http.MethodDelete, assetURL(deleted.ID, ""), nil, http.StatusOK, 1},
		{"restore archived", http.MethodPost, assetURL(archived.ID, "/restore"), nil, http.StatusOK, 1},
	}
	handler := srv.Handler()
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			requireBroadcasts(t, srv.hub, step.events, func() {
				rr := doJSON(t, handler, step.method, step.url, step.body)
				require.Equal(t, step.status, rr.Code, rr.Body.String())
			})
		})
	}
}

func TestMCPTrashAssetBroadcasts(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(root, "mcp-trash.jpg")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))

	hub := sse.New()
	var locID int64
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true, func(d *Deps) {
		ctx := context.Background()
		require.NoError(t, d.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "mcp-trash", RootPath: root, Tier: "TIER2_EXPORTS",
			})
			locID = loc.ID
			return err
		}))
		d.Hub = hub
		d.Guard = storage.NewGuard([]storage.Location{{ID: locID, Name: "mcp-trash", RootPath: root, Tier: "TIER2_EXPORTS"}})
	})
	node := seedInheritNode(t, database, locID, path, "uuid-mcp-trash")

	_, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	token, _, err := patSvc.Mint(context.Background(), adminID, "reviewer", []string{"mcp:read", "mcp:review"}, 0)
	require.NoError(t, err)
	session := dialMCP(t, srv.Handler(), token)

	requireBroadcasts(t, hub, 1, func() {
		res := callMCP(t, session, "trash_asset", map[string]any{"id": node.ID})
		require.False(t, res.IsError, mcpText(res))
	})
}
