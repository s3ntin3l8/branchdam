package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const agentContentTestHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func agentContentNode(t *testing.T, database *db.DB, locID int64, uuid, path, name, state string) sqlcgen.MediaNode {
	t.Helper()
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	var n sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid, StorageLocationID: locID, FilePath: path, FileName: name,
			FileExt: ext, IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: state,
		})
		if err != nil {
			return err
		}
		if state != "ACTIVE" || name != "IMG 1.jpg" {
			return nil
		}
		h := agentContentTestHash
		return q.UpdateMediaNodeFullHash(context.Background(), sqlcgen.UpdateMediaNodeFullHashParams{ID: n.ID, FullHash: &h})
	}))
	return n
}

func agentContentGet(srv *Server, uuid string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets/"+uuid+"/content", nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAgentAssetContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	content := []byte("0123456789-the-exact-master-bytes")
	path := filepath.Join(dir, "IMG 1.jpg")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	srv, database, locID := streamTestServer(t, dir)
	live := agentContentNode(t, database, locID, "00000000-0000-4000-8000-00000000c001", path, "IMG 1.jpg", "ACTIVE")
	key := map[string]string{"X-API-Key": routeTestAgentKey}

	t.Run("full body", func(t *testing.T) {
		rec := agentContentGet(srv, live.NodeUuid, key)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, content, rec.Body.Bytes())
		assert.Equal(t, "33", rec.Header().Get("Content-Length"))
		assert.Equal(t, agentContentTestHash, rec.Header().Get("X-Blake3-Hash"))
		assert.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
		assert.Equal(t, "attachment; filename*=UTF-8''IMG%201.jpg", rec.Header().Get("Content-Disposition"))
	})

	t.Run("range", func(t *testing.T) {
		rec := agentContentGet(srv, live.NodeUuid, map[string]string{"X-API-Key": routeTestAgentKey, "Range": "bytes=10-"})
		require.Equal(t, http.StatusPartialContent, rec.Code)
		assert.Equal(t, content[10:], rec.Body.Bytes())
		assert.Equal(t, "bytes 10-32/33", rec.Header().Get("Content-Range"))
	})

	t.Run("not servable", func(t *testing.T) {
		for i, state := range []string{"TRASHED", "ARCHIVED", "MISSING"} {
			// A real file backs every fixture, so a row leaked past the
			// query filter would be served as 200 rather than masked as 404.
			p := filepath.Join(dir, state+".jpg")
			require.NoError(t, os.WriteFile(p, content, 0o600))
			n := agentContentNode(t, database, locID, "00000000-0000-4000-8000-00000000c1"+string(rune('0'+i))+"0", p, state+".jpg", state)
			rec := agentContentGet(srv, n.NodeUuid, key)
			assert.Equal(t, http.StatusNotFound, rec.Code, state)
			assert.Contains(t, rec.Header().Get("Content-Type"), "json", state)
			assert.Contains(t, rec.Body.String(), "NOT_FOUND", state)
		}
		rec := agentContentGet(srv, "00000000-0000-4000-8000-00000000dead", key)
		assert.Equal(t, http.StatusNotFound, rec.Code)

		// A live companion of a live parent is folded away.
		compPath := filepath.Join(dir, "IMG 1.srt")
		require.NoError(t, os.WriteFile(compPath, content, 0o600))
		comp := agentContentNode(t, database, locID, "00000000-0000-4000-8000-00000000c0cc", compPath, "IMG 1.srt", "ACTIVE")
		require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: live.ID, TargetNodeID: comp.ID, RelationshipType: "PROXY_OF",
				Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		}))
		assert.Equal(t, http.StatusNotFound, agentContentGet(srv, comp.NodeUuid, key).Code)
	})

	t.Run("signed requests", func(t *testing.T) {
		signedSrv := New(Deps{
			Config:         &config.Config{Agent: config.Agent{SignedRequests: true, ReplayWindowSecs: 300}},
			DB:             database,
			Guard:          storage.NewGuard([]storage.Location{{ID: locID, Name: "exports", RootPath: dir, Tier: "TIER2_EXPORTS"}}),
			Version:        "test",
			agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
		do := func(sign bool) *httptest.ResponseRecorder {
			p := "/api/v1/agent/assets/" + live.NodeUuid + "/content"
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-API-Key", routeTestAgentKey)
			if sign {
				ts, nonce := agentStyleReplayFields(t)
				req.Header.Set("X-Timestamp", ts)
				req.Header.Set("X-Nonce", nonce)
				req.Header.Set("X-Signature", agentStyleSignRequest(routeTestAgentKey, http.MethodGet, p, nonce, ts, nil))
			}
			rec := httptest.NewRecorder()
			signedSrv.Handler().ServeHTTP(rec, req)
			return rec
		}
		rec := do(true)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, content, rec.Body.Bytes())
		assert.Equal(t, http.StatusUnauthorized, do(false).Code)
	})

	t.Run("only device keys", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, agentContentGet(srv, live.NodeUuid, nil).Code)
		assert.Equal(t, http.StatusUnauthorized, agentContentGet(srv, live.NodeUuid, map[string]string{"X-Authentik-Username": "operator"}).Code)
		assert.Equal(t, http.StatusUnauthorized, agentContentGet(srv, live.NodeUuid, map[string]string{"Authorization": "Bearer bdam_pat_notadevicekey"}).Code)

	})
}
