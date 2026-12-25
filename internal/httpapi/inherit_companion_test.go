package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
)

// A DJI .LRF proxy is a camera original: after it links to its clip with
// auto-inherit on, the stored file must stay byte-identical, so the same
// card file deduplicates on the next upload instead of becoming a _1 orphan.
func TestWebUpload_CompanionIsNotRewritten(t *testing.T) {
	ctx := context.Background()
	writeLog := installExiftoolDouble(t) // before serverWithGuard's probe.New()
	srv, database, _, _, _, _ := serverWithGuard(t)
	srv.cfg().Metadata.AutoInherit = true
	srv.engine = graph.NewEngine(database, nil, graph.FilenameStemResolver{})

	archiveDir := t.TempDir()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "MasterArchive", RootPath: archiveDir, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	syncGuardFromDB(t, srv, database)
	handler := srv.Handler()

	upload := func(name string, content []byte, wantStatus int) WebUploadResponse {
		t.Helper()
		req, _ := createMultipartUploadRequest(t, name, content, map[string]string{
			"relativePath":        "card",
			"applyNamingTemplate": "false",
			// One camera and capture day, as on a card: with the shared
			// directory that puts the stem match over the auto-accept bar.
			"overrideCapturedAt":  "1786962318",
			"overrideCameraModel": "FC8482",
		})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, wantStatus, rec.Code, rec.Body.String())
		var resp WebUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp
	}

	master := upload("DJI_20260817102518_0072_D.MP4", []byte("master clip bytes\n"), http.StatusCreated)
	proxyBytes := []byte("low resolution proxy bytes\n")
	proxy := upload("DJI_20260817102518_0072_D.LRF", proxyBytes, http.StatusCreated)

	edges, err := database.Reader.ListEdgesByTarget(ctx, proxy.Asset.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	require.Equal(t, master.Asset.ID, edges[0].SourceNodeID)
	require.Equal(t, "PROXY_OF", edges[0].RelationshipType)
	require.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)

	node, err := database.Reader.GetMediaNodeByID(ctx, proxy.Asset.ID)
	require.NoError(t, err)
	onDisk, err := os.ReadFile(node.FilePath)
	require.NoError(t, err)
	assert.Equal(t, proxyBytes, onDisk)
	wantHash := hashOf(t, proxyBytes)
	require.NotNil(t, node.FullHash)
	assert.Equal(t, wantHash, *node.FullHash)
	assert.Zero(t, writtenTagCount(t, writeLog, "-XMP-xmpMM:DerivedFromDocumentID="+master.NodeUUID))

	again := upload("DJI_20260817102518_0072_D.LRF", proxyBytes, http.StatusOK)
	assert.Equal(t, "DEDUPLICATED", again.Status)
	assert.Equal(t, proxy.NodeUUID, again.NodeUUID)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(node.FilePath), "DJI_20260817102518_0072_D_1.LRF"))
}

func hashOf(t *testing.T, content []byte) string {
	t.Helper()
	h, err := hashing.FullHash(bytes.NewReader(content))
	require.NoError(t, err)
	return h
}

func TestInheritMetadataRefusesCompanionChild(t *testing.T) {
	fakeExiftoolOnPath(t)
	root := t.TempDir()
	srv, database, parent, _ := inheritTestServer(t, root)
	ctx := context.Background()
	resolved, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)

	path := filepath.Join(resolved, "parent.LRF")
	require.NoError(t, os.WriteFile(path, []byte("proxy"), 0o600))
	child := seedInheritNode(t, database, parent.StorageLocationID, path, "uuid-companion")
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	for _, query := range []string{"", "?dryRun=1"} {
		rr := doJSON(t, srv.Handler(), http.MethodPost,
			"/api/v1/assets/"+strconv.FormatInt(child.ID, 10)+"/inherit-metadata"+query, nil)
		assert.Equal(t, http.StatusConflict, rr.Code, "query %q: %s", query, rr.Body.String())
		assert.Contains(t, rr.Body.String(), "cannot inherit metadata into a camera companion file")
	}
}

// A device names file_name and file_path separately, so either one marking a
// companion is enough: the write goes to the path, the issue reported the name.
func TestInheritMetadataRefusesCompanionByNameOrPathAlone(t *testing.T) {
	tests := []struct{ label, pathBase, fileName string }{
		{"path only", "clip.LRF", "clip.mp4"},
		{"name only", "clip.mp4", "clip.LRF"},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			fakeExiftoolOnPath(t)
			root := t.TempDir()
			srv, database, _, child := inheritTestServer(t, root)
			ctx := context.Background()

			path := filepath.Join(filepath.Dir(child.FilePath), tt.pathBase)
			require.NoError(t, os.WriteFile(path, []byte("proxy"), 0o600))
			require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
				_, err := q.RebaseMissingNodePath(ctx, sqlcgen.RebaseMissingNodePathParams{
					ID: child.ID, FilePath: path, FileName: tt.fileName,
					StorageLocationID: child.StorageLocationID,
				})
				return err
			}))

			rr := doJSON(t, srv.Handler(), http.MethodPost,
				"/api/v1/assets/"+strconv.FormatInt(child.ID, 10)+"/inherit-metadata", nil)
			assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "cannot inherit metadata into a camera companion file")
		})
	}
}
