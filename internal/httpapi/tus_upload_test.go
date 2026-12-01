package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

// setupTUSUploadServer builds the upload test server with a tus staging store
// wired the way cmd/branchdam wires it, so the routes, the ingest hook and the
// expiry sweep are the production ones.
func setupTUSUploadServer(t *testing.T) (*Server, *sqlcgen.StorageLocation, string) {
	t.Helper()
	srv, loc, archiveDir := setupUploadTestArchive(t)
	store, err := tusupload.NewStore(tusupload.Config{
		Root:    filepath.Join(t.TempDir(), "tus"),
		MaxSize: DefaultMaxUploadSizeBytes,
	})
	require.NoError(t, err)
	store.SetComplete(srv.completeTUSUpload)
	srv.tus = store
	return srv, loc, archiveDir
}

// tusMeta encodes Upload-Metadata header pairs (tus base64 key/value pairs).
func tusMeta(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, pairs[i]+" "+base64.StdEncoding.EncodeToString([]byte(pairs[i+1])))
	}
	return strings.Join(parts, ",")
}

// tusCreateUpload creates an upload for payloadLen bytes and returns its
// resource URL.
func tusCreateUpload(t *testing.T, endpoint, user string, payloadLen int64, metadata string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", strconv.FormatInt(payloadLen, 10))
	req.Header.Set("Upload-Metadata", metadata)
	if user != "" {
		req.Header.Set("X-Authentik-Username", user)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "%s", body)
	location := resp.Header.Get("Location")
	require.NotEmpty(t, location)
	return location
}

// tusPatch appends chunk at offset and returns the response.
func tusPatch(t *testing.T, location, user string, offset int64, chunk []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPatch, location, bytes.NewReader(chunk))
	require.NoError(t, err)
	req.ContentLength = int64(len(chunk))
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	if user != "" {
		req.Header.Set("X-Authentik-Username", user)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func tusHeadOffset(t *testing.T, location, user string) (int64, int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodHead, location, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	if user != "" {
		req.Header.Set("X-Authentik-Username", user)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	offset, _ := strconv.ParseInt(resp.Header.Get("Upload-Offset"), 10, 64)
	return offset, resp.StatusCode
}

func tusBlake3Hex(data []byte) string {
	h := blake3.New()
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func TestTUSUpload_ResumeAndIngest(t *testing.T) {
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("branchdam-tus-resume-"), 4096)
	half := len(payload) / 2

	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "resume.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false", "cameraModel", "TestCam"))

	// First half, then the "connection drops".
	resp := tusPatch(t, location, "alice", 0, payload[:half])
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, strconv.Itoa(half), resp.Header.Get("Upload-Offset"))

	// Resume: HEAD tells the client where to continue from.
	offset, status := tusHeadOffset(t, location, "alice")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, int64(half), offset)

	// A resumed upload does not start over, and no asset exists yet.
	_, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), filepath.Join(archiveDir, "resume.jpg"))
	require.Error(t, err, "a partial upload must not be indexed")

	resp2 := tusPatch(t, location, "alice", offset, payload[half:])
	defer func() { _ = resp2.Body.Close() }()
	body, _ := io.ReadAll(resp2.Body)
	require.Equal(t, http.StatusNoContent, resp2.StatusCode, "%s", body)
	assert.Equal(t, strconv.Itoa(len(payload)), resp2.Header.Get("Upload-Offset"))

	// The ingest result rides along on the final PATCH response.
	nodeUUID := resp2.Header.Get("X-Node-Uuid")
	require.NotEmpty(t, nodeUUID)
	assert.Equal(t, "UPLOADED", resp2.Header.Get("X-Upload-Status"))

	node, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), nodeUUID)
	require.NoError(t, err)
	wantHash := tusBlake3Hex(payload)
	require.NotNil(t, node.FullHash)
	assert.Equal(t, wantHash, *node.FullHash)
	assert.Equal(t, wantHash, resp2.Header.Get("X-Blake3-Hash"))
	assert.Equal(t, int64(len(payload)), node.SizeBytes)
	assert.Equal(t, filepath.Join(archiveDir, "resume.jpg"), node.FilePath)
	assert.Equal(t, "TestCam", node.CameraModel.String)

	onDisk, err := os.ReadFile(node.FilePath)
	require.NoError(t, err)
	assert.Equal(t, payload, onDisk)

	// Partial data never lands inside a storage location, and nothing is left
	// behind once the upload is ingested.
	var archiveFiles []string
	require.NoError(t, filepath.WalkDir(archiveDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() {
			archiveFiles = append(archiveFiles, p)
		}
		return walkErr
	}))
	assert.Equal(t, []string{node.FilePath}, archiveFiles)

	// Only the small completion record is kept (so a HEAD after the final
	// PATCH still answers); the staged bytes are gone.
	staged, err := os.ReadDir(srv.tus.Root())
	require.NoError(t, err)
	for _, entry := range staged {
		assert.NoFileExists(t, filepath.Join(srv.tus.Root(), entry.Name(), "data"), "the staging copy must be gone after ingest")
	}
}

func TestTUSUpload_ClientDisconnectThenResume(t *testing.T) {
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("disconnect-and-resume-"), 8192)

	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "drop.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false"))

	// Send half the advertised body over a raw socket, then half-close it
	// mid-chunk -- what a lost network really looks like from the server's
	// side (the body ends early, the upload resource stays).
	u, err := url.Parse(location)
	require.NoError(t, err)
	conn, err := net.Dial("tcp", strings.TrimPrefix(ts.URL, "http://"))
	require.NoError(t, err)
	tcpConn, ok := conn.(*net.TCPConn)
	require.True(t, ok)
	sent := len(payload) / 2
	_, err = fmt.Fprintf(conn,
		"PATCH %s HTTP/1.1\r\nHost: %s\r\nTus-Resumable: 1.0.0\r\nUpload-Offset: 0\r\n"+
			"Content-Type: application/offset+octet-stream\r\nContent-Length: %d\r\n"+
			"X-Authentik-Username: alice\r\n\r\n",
		u.RequestURI(), u.Host, len(payload))
	require.NoError(t, err)
	_, err = conn.Write(payload[:sent])
	require.NoError(t, err)
	require.NoError(t, tcpConn.CloseWrite())
	// Wait for the server's error response before touching the upload again,
	// so the abandoned PATCH is really finished.
	_, err = http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	// Whatever survived the disconnect is the new resume point.
	var offset int64
	deadline := time.Now().Add(5 * time.Second)
	for {
		offset, _ = tusHeadOffset(t, location, "alice")
		if offset > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.Greater(t, offset, int64(0), "bytes received before the disconnect must be resumable")
	require.LessOrEqual(t, offset, int64(sent))

	resp := tusPatch(t, location, "alice", offset, payload[offset:])
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, "%s", body)

	node, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), filepath.Join(archiveDir, "drop.jpg"))
	require.NoError(t, err)
	require.NotNil(t, node.FullHash)
	assert.Equal(t, tusBlake3Hex(payload), *node.FullHash)
}

func TestTUSUpload_UnauthenticatedIs401(t *testing.T) {
	srv, _, _ := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, path := range []string{tusBrowserBasePath, tusBrowserBasePath + "/0123456789abcdef0123456789abcdef"} {
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, nil)
		require.NoError(t, err)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", "10")
		req.Header.Set("Upload-Metadata", tusMeta("filename", "x.jpg"))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "POST %s", path)

		head, err := http.NewRequest(http.MethodHead, ts.URL+path, nil)
		require.NoError(t, err)
		head.Header.Set("Tus-Resumable", "1.0.0")
		headResp, err := http.DefaultClient.Do(head)
		require.NoError(t, err)
		_ = headResp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, headResp.StatusCode, "HEAD %s", path)
	}

	// The agent mount is behind AgentChain: no paired key, no upload.
	req, err := http.NewRequest(http.MethodPost, ts.URL+tusAgentBasePath, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", "10")
	req.Header.Set("Upload-Metadata", tusMeta("filename", "x.jpg"))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestTUSUpload_ReadOnlyLocationRefusedBeforeAnyByte(t *testing.T) {
	srv, database, _, _, _, archiveDir := serverWithGuard(t)
	// The read-only Tier-3 archive from the shared fixture.
	locs, err := database.Reader.ListStorageLocations(context.Background())
	require.NoError(t, err)
	var readOnlyID int64
	for _, l := range locs {
		if l.Tier == "TIER3_MASTER_ARCHIVE" && l.ReadOnly != 0 {
			readOnlyID = l.ID
		}
	}
	require.NotZero(t, readOnlyID)

	store, err := tusupload.NewStore(tusupload.Config{Root: filepath.Join(t.TempDir(), "tus"), MaxSize: DefaultMaxUploadSizeBytes})
	require.NoError(t, err)
	store.SetComplete(srv.completeTUSUpload)
	srv.tus = store

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+tusBrowserBasePath, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", "1024")
	req.Header.Set("Upload-Metadata", tusMeta("filename", "nope.jpg", "storageLocationId", strconv.FormatInt(readOnlyID, 10)))
	req.Header.Set("X-Authentik-Username", "alice")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode, "%s", body)

	// Refused at creation: no staging directory, no bytes in the location.
	staged, err := os.ReadDir(store.Root())
	require.NoError(t, err)
	assert.Empty(t, staged)
	archiveFiles, err := os.ReadDir(archiveDir)
	require.NoError(t, err)
	assert.Empty(t, archiveFiles)
}

func TestTUSUpload_ExpiredPartialIsCleanedUp(t *testing.T) {
	srv, loc, _ := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", 4096,
		tusMeta("filename", "abandoned.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false"))
	resp := tusPatch(t, location, "alice", 0, bytes.Repeat([]byte("a"), 1024))
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	// A fresh partial upload survives a sweep at the current time.
	removed, err := srv.tus.CleanupExpired(clock.Now())
	require.NoError(t, err)
	assert.Zero(t, removed)

	staged, err := os.ReadDir(srv.tus.Root())
	require.NoError(t, err)
	require.Len(t, staged, 1)

	// Past the TTL the abandoned upload's bytes are reclaimed.
	removed, err = srv.tus.CleanupExpired(clock.Now().Add(tusupload.DefaultPartialTTL + time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	staged, err = os.ReadDir(srv.tus.Root())
	require.NoError(t, err)
	assert.Empty(t, staged)

	// And the upload resource is gone with it.
	_, status := tusHeadOffset(t, location, "alice")
	assert.Equal(t, http.StatusNotFound, status)
}

func TestTUSUpload_UploadIDNotUsableByAnotherUser(t *testing.T) {
	srv, loc, _ := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", 32,
		tusMeta("filename", "private.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10)))
	resp := tusPatch(t, location, "alice", 0, bytes.Repeat([]byte("a"), 16))
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	// Bob knows the ID but may neither inspect nor append to it.
	_, status := tusHeadOffset(t, location, "bob")
	assert.Equal(t, http.StatusNotFound, status)

	bobPatch := tusPatch(t, location, "bob", 16, bytes.Repeat([]byte("b"), 16))
	defer func() { _ = bobPatch.Body.Close() }()
	assert.Equal(t, http.StatusNotFound, bobPatch.StatusCode)

	// Alice still can.
	offset, status := tusHeadOffset(t, location, "alice")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, int64(16), offset)
}

func TestTUSUpload_StagingRootInsideStorageLocationIsRefused(t *testing.T) {
	srv, database, guard, _, _, archiveDir := serverWithGuard(t)

	// A staging root inside a storage location would be walked by the indexer
	// and could be exported or pruned, so the server refuses to serve
	// resumable uploads at all rather than risk it.
	store, err := tusupload.NewStore(tusupload.Config{Root: filepath.Join(archiveDir, "tus")})
	require.NoError(t, err)

	guarded := New(Deps{Config: srv.cfg(), DB: database, Guard: guard, TUS: store})
	assert.Nil(t, guarded.tus, "a staging root inside a storage location must disable the mounts")

	// The refused mounts answer 503, not the SPA shell or a 404.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, tusBrowserBasePath, nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("Tus-Resumable", "1.0.0")
	guarded.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
