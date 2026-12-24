package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// Cached files of a row recorded with a reserved path are neither served nor
// advertised; the same row at a normal path is unaffected.
func TestReservedPathCachesNotServed(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc := newAuditAttributionServer(t)
	cookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	ctx := context.Background()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "reserved", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	srv.guard = storage.NewGuard([]storage.Location{{ID: loc.ID, Name: loc.Name, RootPath: root, Tier: loc.Tier}})
	srv.thumbs = thumbs.New(t.TempDir(), srv.guard, probe.New(), 0)
	srv.faceCrops = faces.NewCrops(t.TempDir())

	const cached = "cached-bytes"
	device := map[string]string{"X-API-Key": routeTestAgentKey}
	get := func(path string) *httptest.ResponseRecorder {
		return serve(srv, withSessionCookie(http.MethodGet, path, cookie, nil))
	}

	cases := []struct {
		name, rel string
		reserved  bool
	}{
		{"trash", ".trash/clip.mp4", true},
		{"part", "clip.mp4.part", true},
		{"normal", "clip.mp4", false},
	}
	for i, tc := range cases {
		var node sqlcgen.MediaNode
		var appearances []int64
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198dddd-0000-7000-8000-00000000000%d", i), StorageLocationID: loc.ID,
				FilePath: filepath.Join(root, tc.rel), FileName: "clip.mp4", FileExt: "mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{ID: node.ID, ThumbState: "READY", ThumbVersion: "1"}); err != nil {
				return err
			}
			if _, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
				ID: node.ID, FromState: "NONE", State: "READY", Version: "1",
			}); err != nil {
				return err
			}
			_, appearances, err = new(faces.Worker).RescanTx(ctx, q, node.ID, []faces.Track{faceTrack(i + 1)}, "buffalo_l", 0.6)
			return err
		}))
		require.NoError(t, srv.thumbs.Write(node.NodeUuid, []byte(cached)))
		require.NoError(t, os.MkdirAll(filepath.Dir(srv.thumbs.ClipPath(node.NodeUuid)), 0o755))
		require.NoError(t, os.WriteFile(srv.thumbs.ClipPath(node.NodeUuid), []byte(cached), 0o600))
		require.NoError(t, srv.faceCrops.Write(appearances[0], []byte(cached)))

		t.Run(tc.name, func(t *testing.T) {
			want := http.StatusOK
			if tc.reserved {
				want = http.StatusNotFound
			}
			routes := map[string]*httptest.ResponseRecorder{
				"thumbnail":    get(fmt.Sprintf("/api/v1/assets/%d/thumbnail", node.ID)),
				"agent":        agentThumbGet(srv, "/api/v1/agent/assets/"+node.NodeUuid+"/thumbnail", device),
				"preview clip": get(fmt.Sprintf("/api/v1/assets/%d/preview-clip", node.ID)),
				"face crop":    get(fmt.Sprintf("/api/v1/faces/appearances/%d/crop", appearances[0])),
			}
			for route, rr := range routes {
				assert.Equal(t, want, rr.Code, route)
				if tc.reserved {
					assert.NotContains(t, rr.Body.String(), cached, route)
				} else {
					assert.Equal(t, cached, rr.Body.String(), route)
				}
			}

			// A refused request leaves the cache files where they are.
			for _, file := range []string{
				srv.thumbs.Path(node.NodeUuid), srv.thumbs.ClipPath(node.NodeUuid), srv.faceCrops.Path(appearances[0]),
			} {
				kept, err := os.ReadFile(file)
				require.NoError(t, err)
				assert.Equal(t, cached, string(kept), file)
			}

			data, found, err := mcpBackend{s: srv}.ViewAsset(ctx, node.ID)
			require.NoError(t, err)
			assert.Equal(t, !tc.reserved, found)
			if tc.reserved {
				assert.Empty(t, data)
			}

			for path, rr := range map[string]*httptest.ResponseRecorder{
				"asset":       get(fmt.Sprintf("/api/v1/assets/%d", node.ID)),
				"agent asset": agentThumbGet(srv, "/api/v1/agent/assets/"+node.NodeUuid, device),
			} {
				require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
				state := `"thumbState":"READY"`
				if tc.reserved {
					state = `"thumbState":"UNSUPPORTED"`
				}
				assert.Contains(t, rr.Body.String(), state, path)
			}
			row, err := database.Reader.GetMediaNodeByID(ctx, node.ID)
			require.NoError(t, err)
			dto := srv.assetDTOFor(row)
			assert.Equal(t, !tc.reserved, dto.PreviewClip)
			assert.Equal(t, !tc.reserved, dto.ThumbVersion != "")
			assert.Equal(t, !tc.reserved, dto.ThumbUpdatedAt != 0)
		})
	}
}
