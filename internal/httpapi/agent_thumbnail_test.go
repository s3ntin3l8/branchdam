package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

var agentThumbJPEG = []byte{0xFF, 0xD8, 0xFF, 0xD9}

func agentThumbSeed(t *testing.T, database *db.DB, cache *thumbs.Cache, loc int64, i int, name, lifecycle, thumbState string) sqlcgen.MediaNode {
	t.Helper()
	var n sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("00000000-0000-4000-8000-%012d", 7000+i), StorageLocationID: loc,
			FilePath: "/tmp/agent_thumb/" + name, FileName: name, FileExt: strings.TrimPrefix(filepath.Ext(name), "."),
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: lifecycle,
		})
		if err != nil {
			return err
		}
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{ID: n.ID, ThumbState: thumbState})
	}))
	if thumbState == "READY" {
		require.NoError(t, cache.Write(n.NodeUuid, agentThumbJPEG))
	}
	return n
}

func agentThumbGet(srv *Server, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return serve(srv, req)
}

func TestAgentThumbnail(t *testing.T) {
	srv, database, patSvc, userSvc := newAuditAttributionServer(t)
	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	srv.thumbs = cache
	sl := agentAssetsLocation(t, database)
	device := map[string]string{"X-API-Key": routeTestAgentKey}

	ready := agentThumbSeed(t, database, cache, sl.ID, 1, "ready.jpg", "ACTIVE", "READY")
	hidden := agentThumbSeed(t, database, cache, sl.ID, 2, "hidden.jpg", "HIDDEN", "READY")
	pending := agentThumbSeed(t, database, cache, sl.ID, 3, "pending.jpg", "ACTIVE", "PENDING")
	trashed := agentThumbSeed(t, database, cache, sl.ID, 4, "trashed.jpg", "TRASHED", "READY")
	archived := agentThumbSeed(t, database, cache, sl.ID, 5, "archived.jpg", "ARCHIVED", "READY")
	parent := agentThumbSeed(t, database, cache, sl.ID, 6, "parent.jpg", "ACTIVE", "READY")
	comp := agentThumbSeed(t, database, cache, sl.ID, 7, "parent.srt", "ACTIVE", "READY")
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: comp.ID, RelationshipType: "PROXY_OF",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	path := func(uuid string) string { return "/api/v1/agent/assets/" + uuid + "/thumbnail" }

	t.Run("device key gets the cached bytes", func(t *testing.T) {
		for _, n := range []sqlcgen.MediaNode{ready, hidden, parent} {
			rr := agentThumbGet(srv, path(n.NodeUuid), device)
			require.Equal(t, http.StatusOK, rr.Code, n.FileName)
			assert.Equal(t, "image/jpeg", rr.Header().Get("Content-Type"))
			assert.NotEmpty(t, rr.Header().Get("ETag"))
			assert.Equal(t, "private, no-cache", rr.Header().Get("Cache-Control"))
			assert.Equal(t, agentThumbJPEG, rr.Body.Bytes())
		}
	})

	t.Run("not served is a plain 404 problem", func(t *testing.T) {
		cases := map[string]string{
			"unknown uuid": "00000000-0000-4000-8000-00000000ffff",
			"not ready":    pending.NodeUuid,
			"trashed":      trashed.NodeUuid,
			"archived":     archived.NodeUuid,
			"companion":    comp.NodeUuid,
		}
		for name, uuid := range cases {
			rr := agentThumbGet(srv, path(uuid), device)
			assert.Equal(t, http.StatusNotFound, rr.Code, name)
			assert.Contains(t, rr.Header().Get("Content-Type"), "application/problem+json", name)
			assert.Contains(t, rr.Body.String(), "NOT_FOUND", name)
		}
	})

	t.Run("non-device principals are refused", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, agentThumbGet(srv, path(ready.NodeUuid), nil).Code)
		assert.Equal(t, http.StatusUnauthorized, agentThumbGet(srv, path(ready.NodeUuid),
			map[string]string{"X-Authentik-Username": "operator", "X-Authentik-Groups": "dam-admins"}).Code)
		assert.Equal(t, http.StatusUnauthorized, agentThumbGet(srv, path(ready.NodeUuid),
			map[string]string{"X-API-Key": "not-a-device-key"}).Code)

		cookie, adminID := mintSessionForUser(t, database, userSvc, "localadmin", true, "local")
		req := withSessionCookie(http.MethodGet, path(ready.NodeUuid), cookie, nil)
		assert.Equal(t, http.StatusUnauthorized, serve(srv, req).Code)

		token, _, err := patSvc.Mint(context.Background(), adminID, "pat", []string{"*"}, 0)
		require.NoError(t, err)
		assert.Equal(t, http.StatusUnauthorized, agentThumbGet(srv, path(ready.NodeUuid),
			map[string]string{"Authorization": "Bearer " + token}).Code)
	})

	t.Run("device key does not widen the user route", func(t *testing.T) {
		rr := agentThumbGet(srv, fmt.Sprintf("/api/v1/assets/%d/thumbnail", ready.ID), device)
		assert.NotEqual(t, http.StatusOK, rr.Code)
		assert.NotEqual(t, agentThumbJPEG, rr.Body.Bytes())
	})

	t.Run("missing cache file self-heals like the browser route", func(t *testing.T) {
		require.NoError(t, os.Remove(cache.Path(ready.NodeUuid)))
		rr := agentThumbGet(srv, path(ready.NodeUuid), device)
		assert.Equal(t, http.StatusNotFound, rr.Code)
		got, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), ready.NodeUuid)
		require.NoError(t, err)
		assert.Equal(t, "PENDING", got.ThumbState)
	})
}
