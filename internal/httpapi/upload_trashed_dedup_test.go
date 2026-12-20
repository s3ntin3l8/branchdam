package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

func trashedTestHash(data []byte) string {
	h := blake3.New()
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// trashedUploadFixture builds a server with a writable archive and one
// uploaded-then-TRASHED node holding data.
type trashedUploadFixture struct {
	srv      *Server
	database *db.DB
	archive  string
	data     []byte
	hash     string
	nodeID   int64
	nodeUUID string
}

func newTrashedUploadFixture(t *testing.T) *trashedUploadFixture {
	t.Helper()
	srv, loc, archive := setupUploadTestArchive(t)
	_ = loc
	data := []byte("bytes the server trashed and a device offers again")
	f := &trashedUploadFixture{srv: srv, database: srv.db, archive: archive, data: data, hash: trashedTestHash(data)}

	rec := f.agentUpload(t, "ORIGINAL.JPG", data, true)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "UPLOADED", resp.Status)
	assert.Empty(t, resp.LifecycleState, "lifecycleState is omitted on UPLOADED")
	node, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	f.nodeID, f.nodeUUID = node.ID, node.NodeUuid
	return f
}

func (f *trashedUploadFixture) trash(t *testing.T) {
	t.Helper()
	require.NoError(t, f.database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.MarkNodeTrashed(context.Background(), f.nodeID)
	}))
}

func (f *trashedUploadFixture) purge(t *testing.T) {
	t.Helper()
	require.NoError(t, f.database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.RecordNodePurged(context.Background(), sqlcgen.RecordNodePurgedParams{NodeID: f.nodeID})
	}))
}

func (f *trashedUploadFixture) agentUpload(t *testing.T, name string, data []byte, withHeader bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(data))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", name)
	if withHeader {
		req.Header.Set("X-Blake3-Hash", trashedTestHash(data))
	}
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)
	return rec
}

// nodeCount counts the nodes (any state) holding the content: a new node for
// trashed content would add one.
func (f *trashedUploadFixture) nodeCount(t *testing.T) int {
	t.Helper()
	ctx := context.Background()
	n := 0
	if _, err := f.srv.db.Reader.GetMediaNodeByContentHash(ctx, &f.hash); err == nil {
		n++
	}
	if _, err := f.srv.db.Reader.GetTrashedNodeByContentHash(ctx, &f.hash); err == nil {
		n++
	}
	return n
}

// filesInArchive lists every regular file under the archive root (staging
// .part files included), excluding the .trash directory.
func (f *trashedUploadFixture) filesInArchive(t *testing.T) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.WalkDir(f.archive, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	}))
	return files
}

func TestAgentUpload_TrashedContentIsDeduplicated(t *testing.T) {
	t.Parallel()
	for _, withHeader := range []bool{true, false} {
		name := "post-stream"
		if withHeader {
			name = "pre-write"
		}
		t.Run(name, func(t *testing.T) {
			f := newTrashedUploadFixture(t)
			f.trash(t)
			nodesBefore := f.nodeCount(t)
			filesBefore := f.filesInArchive(t)

			rec := f.agentUpload(t, "AGAIN.JPG", f.data, withHeader)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "true", rec.Header().Get("X-Dedup"))
			var resp AgentUploadResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			assert.Equal(t, "DEDUPLICATED", resp.Status)
			assert.Equal(t, f.nodeUUID, resp.NodeUUID)
			assert.Equal(t, "TRASHED", resp.LifecycleState)
			assert.Equal(t, f.hash, resp.Blake3Hash)

			assert.Equal(t, nodesBefore, f.nodeCount(t), "no media_nodes row is created")
			assert.ElementsMatch(t, filesBefore, f.filesInArchive(t), "no file (nor .part) is left in storage")
			node, err := f.srv.db.Reader.GetMediaNodeByUUID(context.Background(), f.nodeUUID)
			require.NoError(t, err)
			assert.Equal(t, "TRASHED", node.LifecycleState, "an upload never restores")
		})
	}
}

func TestAgentUpload_PurgedTrashedContentIsNewAgain(t *testing.T) {
	t.Parallel()
	f := newTrashedUploadFixture(t)
	f.trash(t)
	f.purge(t)

	rec := f.agentUpload(t, "AGAIN.JPG", f.data, true)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "UPLOADED", resp.Status)
	assert.NotEqual(t, f.nodeUUID, resp.NodeUUID)
	assert.Empty(t, resp.LifecycleState)
}

func TestAgentUpload_LiveMatchWinsOverTrashed(t *testing.T) {
	t.Parallel()
	f := newTrashedUploadFixture(t)
	f.trash(t)
	// A second, live node with the same content (a browser upload creates
	// one for trashed content).
	req, _ := createMultipartUploadRequest(t, "LIVE.JPG", f.data, nil)
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var web WebUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &web))
	require.NotEqual(t, f.nodeUUID, web.NodeUUID)

	for _, withHeader := range []bool{true, false} {
		rec := f.agentUpload(t, "AGAIN.JPG", f.data, withHeader)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "DEDUPLICATED", resp.Status)
		assert.Equal(t, web.NodeUUID, resp.NodeUUID, "the live holder wins")
		assert.Equal(t, "ACTIVE", resp.LifecycleState)
	}
}

func TestWebUpload_TrashedContentStillCreatesLiveNode(t *testing.T) {
	t.Parallel()
	f := newTrashedUploadFixture(t)
	f.trash(t)

	req, _ := createMultipartUploadRequest(t, "AGAIN.JPG", f.data, nil)
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var web WebUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &web))
	assert.Equal(t, "UPLOADED", web.Status)
	assert.NotEqual(t, f.nodeUUID, web.NodeUUID)
	node, err := f.srv.db.Reader.GetMediaNodeByUUID(context.Background(), web.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", node.LifecycleState)
}

// A trashed node matched by the hash its file had before an in-place rewrite
// behaves like a full_hash match.
func TestAgentUpload_TrashedIngestFullHashMatches(t *testing.T) {
	t.Parallel()
	f := newTrashedUploadFixture(t)
	rewritten := strings.Repeat("9", 64)
	ctx := context.Background()
	require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		fast := "0123456789abcdef"
		if err := q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: f.nodeID, SizeBytes: 999, MtimeUnix: 2, FastHash: &fast,
		}); err != nil {
			return err
		}
		if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{ID: f.nodeID, FullHash: &rewritten}); err != nil {
			return err
		}
		return q.MarkNodeTrashed(ctx, f.nodeID)
	}))
	got, err := f.srv.db.Reader.GetMediaNodeByID(ctx, f.nodeID)
	require.NoError(t, err)
	require.NotNil(t, got.IngestFullHash)
	require.Equal(t, f.hash, *got.IngestFullHash)

	rec := f.agentUpload(t, "AGAIN.JPG", f.data, true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "DEDUPLICATED", resp.Status)
	assert.Equal(t, f.nodeUUID, resp.NodeUUID)
	assert.Equal(t, "TRASHED", resp.LifecycleState)
	assert.Equal(t, rewritten, resp.Blake3Hash, "blake3Hash is the node's current hash, not the offered one")
}

func tusAgentDo(t *testing.T, method, target string, hdr map[string]string, body []byte) *http.Response {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, target, rdr)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func (f *trashedUploadFixture) tusUpload(t *testing.T, ts *httptest.Server, name string) *http.Response {
	t.Helper()
	create := tusAgentDo(t, http.MethodPost, ts.URL+tusAgentBasePath, map[string]string{
		"Upload-Length":   strconv.Itoa(len(f.data)),
		"Upload-Metadata": tusMeta("filename", name),
	}, nil)
	_, _ = io.Copy(io.Discard, create.Body)
	_ = create.Body.Close()
	require.Equal(t, http.StatusCreated, create.StatusCode)
	base, err := url.Parse(ts.URL + tusAgentBasePath)
	require.NoError(t, err)
	ref, err := url.Parse(create.Header.Get("Location"))
	require.NoError(t, err)
	return tusAgentDo(t, http.MethodPatch, base.ResolveReference(ref).String(), map[string]string{
		"Upload-Offset": "0",
		"Content-Type":  "application/offset+octet-stream",
	}, f.data)
}

func setupTUSTrashedFixture(t *testing.T) (*trashedUploadFixture, *httptest.Server) {
	t.Helper()
	f := newTrashedUploadFixture(t)
	store, err := tusupload.NewStore(tusupload.Config{
		Root:    filepath.Join(t.TempDir(), "tus"),
		MaxSize: DefaultMaxUploadSizeBytes,
	})
	require.NoError(t, err)
	store.SetComplete(f.srv.completeTUSUpload)
	f.srv.tus = store
	ts := httptest.NewServer(f.srv.Handler())
	t.Cleanup(ts.Close)
	return f, ts
}

func TestTUSUpload_TrashedContentIsDeduplicated(t *testing.T) {
	t.Parallel()
	f, ts := setupTUSTrashedFixture(t)
	f.trash(t)
	nodesBefore := f.nodeCount(t)
	filesBefore := f.filesInArchive(t)

	resp := f.tusUpload(t, ts, "AGAIN.JPG")
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "DEDUPLICATED", resp.Header.Get("X-Upload-Status"))
	assert.Equal(t, f.nodeUUID, resp.Header.Get("X-Node-Uuid"))
	assert.Equal(t, "TRASHED", resp.Header.Get("X-Lifecycle-State"))
	assert.Equal(t, nodesBefore, f.nodeCount(t))
	assert.ElementsMatch(t, filesBefore, f.filesInArchive(t))
}

func TestTUSUpload_PurgedTrashedContentIsNewAgain(t *testing.T) {
	t.Parallel()
	f, ts := setupTUSTrashedFixture(t)
	f.trash(t)
	f.purge(t)

	resp := f.tusUpload(t, ts, "AGAIN.JPG")
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "UPLOADED", resp.Header.Get("X-Upload-Status"))
	assert.NotEqual(t, f.nodeUUID, resp.Header.Get("X-Node-Uuid"))
	assert.Empty(t, resp.Header.Get("X-Lifecycle-State"))
}

func TestTUSUpload_LiveDedupCarriesLifecycleState(t *testing.T) {
	t.Parallel()
	f, ts := setupTUSTrashedFixture(t)
	resp := f.tusUpload(t, ts, "AGAIN.JPG")
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "DEDUPLICATED", resp.Header.Get("X-Upload-Status"))
	assert.Equal(t, "ACTIVE", resp.Header.Get("X-Lifecycle-State"))
}

func TestAgentCheckContent_TrashedContent(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, archive := serverWithGuard(t)
	h := srv.Handler()
	const (
		trashedFull = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		purgedFull  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		trashedFast = "1111111111111111"
		purgedFast  = "2222222222222222"
		trashedUUID = "018d3b2f-7630-7e50-9844-3d96e9592411"
		purgedUUID  = "018d3b2f-7630-7e50-9844-3d96e9592412"
	)
	seedCheckContentNode(t, database, archive, trashedUUID, trashedFast, trashedFull, 100, "TRASHED")
	seedCheckContentNode(t, database, archive, purgedUUID, purgedFast, purgedFull, 100, "TRASHED")
	ctx := context.Background()
	purged, err := database.Reader.GetMediaNodeByUUID(ctx, purgedUUID)
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.RecordNodePurged(ctx, sqlcgen.RecordNodePurgedParams{NodeID: purged.ID, PurgedByUserID: sql.NullInt64{}})
	}))

	t.Run("full hash of trashed content", func(t *testing.T) {
		code, res, raw := getCheckContent(t, h, url.Values{"fullHash": {trashedFull}})
		require.Equal(t, http.StatusOK, code)
		assert.False(t, res.Found, "found keeps meaning a live node")
		assert.False(t, res.PossibleMatch)
		assert.True(t, res.Trashed)
		assert.Equal(t, trashedUUID, res.NodeUUID)
		assert.NotContains(t, raw, "filePath")
		assert.NotContains(t, raw, "lifecycleState")
	})
	t.Run("full hash of purged content", func(t *testing.T) {
		code, res, raw := getCheckContent(t, h, url.Values{"fullHash": {purgedFull}})
		require.Equal(t, http.StatusOK, code)
		assert.False(t, res.Found)
		assert.False(t, res.Trashed)
		assert.NotContains(t, raw, "trashed")
		assert.NotContains(t, raw, "nodeUuid")
	})
	t.Run("fast hash of trashed content", func(t *testing.T) {
		code, res, raw := getCheckContent(t, h, url.Values{"fastHash": {trashedFast}, "sizeBytes": {"100"}})
		require.Equal(t, http.StatusOK, code)
		assert.False(t, res.Found)
		assert.True(t, res.PossibleMatch)
		assertNoNodeIdentity(t, raw)
	})
	t.Run("fast hash size mismatch", func(t *testing.T) {
		_, res, _ := getCheckContent(t, h, url.Values{"fastHash": {trashedFast}, "sizeBytes": {"5"}})
		assert.False(t, res.PossibleMatch)
	})
	t.Run("fast hash of purged content", func(t *testing.T) {
		_, res, _ := getCheckContent(t, h, url.Values{"fastHash": {purgedFast}})
		assert.False(t, res.PossibleMatch)
	})
	t.Run("live match wins over trashed", func(t *testing.T) {
		seedCheckContentNode(t, database, archive, "018d3b2f-7630-7e50-9844-3d96e9592413", "", trashedFull+"", 100, "ACTIVE")
		_, res, _ := getCheckContent(t, h, url.Values{"fullHash": {trashedFull}})
		assert.True(t, res.Found)
		assert.False(t, res.Trashed)
		assert.Equal(t, "ACTIVE", res.LifecycleState)
	})
}

// failingBody errors on the first Read: a pre-write dedup answer must not
// touch the body at all.
type failingBody struct{ read bool }

func (b *failingBody) Read([]byte) (int, error) {
	b.read = true
	return 0, errors.New("body must not be read")
}

func TestAgentUpload_TrashedPreWriteAnswersBeforeReadingBody(t *testing.T) {
	t.Parallel()
	f := newTrashedUploadFixture(t)
	f.trash(t)
	filesBefore := f.filesInArchive(t)

	body := &failingBody{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", body)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "AGAIN.JPG")
	req.Header.Set("X-Blake3-Hash", f.hash)
	rec := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "DEDUPLICATED", resp.Status)
	assert.Equal(t, "TRASHED", resp.LifecycleState)
	assert.False(t, body.read, "no body bytes are consumed on a pre-write trashed hit")
	assert.ElementsMatch(t, filesBefore, f.filesInArchive(t))
}
