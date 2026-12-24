package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"github.com/tus/tusd/v2/pkg/handler"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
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
	// The server sends a host-relative Location; resolve it against the
	// endpoint the way a tus client resolves it against its base URL.
	base, err := url.Parse(endpoint)
	require.NoError(t, err)
	ref, err := url.Parse(location)
	require.NoError(t, err)
	return base.ResolveReference(ref).String()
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

// tusHeadOffset returns the Upload-Offset a HEAD reports and its status.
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

// tusDelete abandons an upload (the tus termination extension).
func tusDelete(t *testing.T, location, user string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, location, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	if user != "" {
		req.Header.Set("X-Authentik-Username", user)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func tusBlake3Hex(data []byte) string {
	h := blake3.New()
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func TestTUSUpload_ResumeAndIngest(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	abandoned, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	require.NoError(t, abandoned.Body.Close())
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
	assert.NotContains(t, string(body), archiveDir, "the refusal must not leak the target path")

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
	t.Parallel()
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

// A failed ingest must not leave the upload looking finished: tusd answers a
// PATCH at offset == size with 204 and never calls FinishUpload again, so the
// store re-runs the ingest from HEAD instead of losing the file.
func TestTUSUpload_FailedIngestIsRetriedOnResume(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	realComplete := srv.completeTUSUpload
	calls := 0
	srv.tus.SetComplete(func(ctx context.Context, params tusupload.Params, stagingPath string) (*tusupload.Result, error) {
		calls++
		if calls == 1 {
			return nil, tusError(http.StatusServiceUnavailable, "ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured")
		}
		return realComplete(ctx, params, stagingPath)
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("failed-ingest-retry-"), 2048)
	target := filepath.Join(archiveDir, "retry.jpg")
	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "retry.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false"))

	// The whole file arrives in one PATCH, but its ingest fails. The client
	// gets the mapped status and must not be told the upload is complete.
	resp := tusPatch(t, location, "alice", 0, payload)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "ERR_STORAGE_NOT_CONFIGURED")
	assert.NotContains(t, string(body), srv.tus.Root(), "the response must not leak server paths")

	_, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), target)
	require.Error(t, err, "a failed ingest must commit nothing")

	// HEAD recovers the upload: it does not answer "offset == length" for an
	// un-ingested upload, it runs the ingest and then reports the real state.
	offset, status := tusHeadOffset(t, location, "alice")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, int64(len(payload)), offset)
	assert.Equal(t, 2, calls)

	node, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), target)
	require.NoError(t, err)
	require.NotNil(t, node.FullHash)
	assert.Equal(t, tusBlake3Hex(payload), *node.FullHash)
}

// A permanent ingest failure is a 4xx with a stable code, not a retryable 500
// carrying the raw error text.
func TestTUSUpload_ChecksumMismatchIs400(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("checksum-mismatch-"), 512)
	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "bad-hash.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false", "blake3", strings.Repeat("0", 64)))

	resp := tusPatch(t, location, "alice", 0, payload)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "ERR_CHECKSUM_MISMATCH")
	assert.NotContains(t, string(body), "ERR_INTERNAL_SERVER_ERROR")

	archiveFiles, err := os.ReadDir(archiveDir)
	require.NoError(t, err)
	assert.Empty(t, archiveFiles, "a rejected upload leaves nothing in the storage location")
}

// TestTUSIngestErrorMapping pins the status and code every documented ingest
// failure maps to, and that no message carries a server path.
func TestTUSIngestErrorMapping(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)

	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"checksum", &ChecksumMismatchError{Expected: "a", Got: "b"}, http.StatusBadRequest, "ERR_CHECKSUM_MISMATCH"},
		{"invalid path", fmt.Errorf("%w: escapes root", ErrInvalidPath), http.StatusBadRequest, "ERR_INVALID_PATH"},
		{"invalid filename", ErrInvalidFilename, http.StatusBadRequest, "ERR_INVALID_FILENAME"},
		{"invalid camera model", ErrInvalidCameraModel, http.StatusBadRequest, "ERR_INVALID_CAMERA_MODEL"},
		{"too large", ErrFileTooLarge, http.StatusRequestEntityTooLarge, "ERR_UPLOAD_SIZE_EXCEEDED"},
		{"read-only location", &StorageLocationReadOnlyError{Location: "archive", Tier: "TIER3_MASTER_ARCHIVE"}, http.StatusForbidden, "ERR_READ_ONLY_TARGET"},
		{"read-only tier", &storage.ErrReadOnlyTier{Path: "/data/master/x.jpg", Location: "archive"}, http.StatusForbidden, "ERR_READ_ONLY_TARGET"},
		{"no writable location", ErrNoWritableLocation, http.StatusServiceUnavailable, "ERR_STORAGE_NOT_CONFIGURED"},
		{"database down", fmt.Errorf("commit: %w", ErrDatabaseUnavailable), http.StatusServiceUnavailable, "ERR_STORAGE_NOT_CONFIGURED"},
		{"internal", errors.New("failed to create directory: mkdir /data/master/2026: permission denied"), http.StatusInternalServerError, "ERR_INTERNAL_SERVER_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tusErr handler.Error
			require.True(t, errors.As(srv.tusIngestError(context.Background(), tc.err), &tusErr))
			assert.Equal(t, tc.status, tusErr.HTTPResponse.StatusCode)
			assert.Equal(t, tc.code, tusErr.ErrorCode)
			assert.NotContains(t, tusErr.Message, "/data/", "the message must not leak a server path")
		})
	}
}

func TestTUSUpload_DeleteAbandonsTheUpload(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", 32,
		tusMeta("filename", "abandoned.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false"))
	resp := tusPatch(t, location, "alice", 0, bytes.Repeat([]byte("a"), 16))
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	id := filepath.Base(location)
	stagingDir := filepath.Join(srv.tus.Root(), id)
	stagedData := filepath.Join(stagingDir, "data")
	require.DirExists(t, stagingDir)
	require.FileExists(t, stagedData)

	// Another device that knows the ID cannot abandon it, and the bytes stay.
	other := tusDelete(t, location, "bob")
	_ = other.Body.Close()
	require.Equal(t, http.StatusNotFound, other.StatusCode)
	require.FileExists(t, stagedData, "a foreign DELETE must not free another owner's bytes")

	// The owner's DELETE frees the partial data...
	own := tusDelete(t, location, "alice")
	_ = own.Body.Close()
	require.Equal(t, http.StatusNoContent, own.StatusCode)
	assert.NoDirExists(t, stagingDir)

	// ...and the upload resource is gone, so a second DELETE is 404.
	again := tusDelete(t, location, "alice")
	_ = again.Body.Close()
	assert.Equal(t, http.StatusNotFound, again.StatusCode)

	// Abandoning never commits a node.
	_, err := srv.db.Reader.GetLiveNodeByPath(context.Background(), filepath.Join(archiveDir, "abandoned.jpg"))
	require.Error(t, err)
}

// TestTUSUpload_TooManyInFlightUploadsIs429 pins the per-device cap: the
// store's tus error reaches the client as a 429 with a stable code, and
// DELETE frees the slot.
func TestTUSUpload_TooManyInFlightUploadsIs429(t *testing.T) {
	srv, _, _ := setupTUSUploadServer(t)
	store, err := tusupload.NewStore(tusupload.Config{
		Root:               filepath.Join(t.TempDir(), "tus"),
		MaxSize:            DefaultMaxUploadSizeBytes,
		MaxUploadsPerOwner: 1,
	})
	require.NoError(t, err)
	store.SetComplete(srv.completeTUSUpload)
	srv.tus = store

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	first := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", 16, tusMeta("filename", "first.jpg"))
	tusCreateUpload(t, ts.URL+tusBrowserBasePath, "bob", 16, tusMeta("filename", "bob.jpg"))

	// Alice's second in-flight upload is refused before any bytes.
	req, err := http.NewRequest(http.MethodPost, ts.URL+tusBrowserBasePath, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", "16")
	req.Header.Set("Upload-Metadata", tusMeta("filename", "second.jpg"))
	req.Header.Set("X-Authentik-Username", "alice")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "ERR_TOO_MANY_UPLOADS")

	// Abandoning the first upload frees the slot.
	del := tusDelete(t, first, "alice")
	_ = del.Body.Close()
	require.Equal(t, http.StatusNoContent, del.StatusCode)
	tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", 16, tusMeta("filename", "second.jpg"))
}

func TestTUSUpload_StagingRootInsideStorageLocationIsRefused(t *testing.T) {
	t.Parallel()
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

// decodeRelativePathHeader reverses escapeRelativePathHeader: split on "/",
// percent-decode each segment.
func decodeRelativePathHeader(t *testing.T, v string) string {
	t.Helper()
	segments := strings.Split(v, "/")
	for i, seg := range segments {
		dec, err := url.PathUnescape(seg)
		require.NoError(t, err)
		segments[i] = dec
	}
	return strings.Join(segments, "/")
}

func TestTUSUpload_ReportsEscapedRelativePath(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("branchdam-tus-relpath-"), 512)
	const subdir = "Shoot Day/Café"
	const filename = "Über clip 01.MOV"
	location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", filename, "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false", "relativePath", subdir))

	resp := tusPatch(t, location, "alice", 0, payload)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, "%s", body)
	assert.Equal(t, "UPLOADED", resp.Header.Get("X-Upload-Status"))

	raw := resp.Header.Get("X-Relative-Path")
	wantRel := subdir + "/" + filename
	assert.Equal(t, "Shoot%20Day/Caf%C3%A9/%C3%9Cber%20clip%2001.MOV", raw)
	assert.Equal(t, wantRel, decodeRelativePathHeader(t, raw))

	node, err := srv.db.Reader.GetMediaNodeByUUID(context.Background(), resp.Header.Get("X-Node-Uuid"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(archiveDir, filepath.FromSlash(wantRel)), node.FilePath)
}

func TestTUSUpload_DedupReportsLocationRelativePath(t *testing.T) {
	t.Parallel()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := bytes.Repeat([]byte("branchdam-tus-dedup-relpath-"), 512)
	first := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "first take.MOV", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false", "relativePath", "originals"))
	resp1 := tusPatch(t, first, "alice", 0, payload)
	defer func() { _ = resp1.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp1.StatusCode)
	require.Equal(t, "UPLOADED", resp1.Header.Get("X-Upload-Status"))

	// Same bytes under another name and directory: the answer names the
	// existing node, relative to its location root.
	second := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)),
		tusMeta("filename", "copy.MOV", "storageLocationId", strconv.FormatInt(loc.ID, 10),
			"applyNamingTemplate", "false", "relativePath", "elsewhere"))
	resp2 := tusPatch(t, second, "alice", 0, payload)
	defer func() { _ = resp2.Body.Close() }()
	require.Equal(t, http.StatusNoContent, resp2.StatusCode)
	assert.Equal(t, "DEDUPLICATED", resp2.Header.Get("X-Upload-Status"))
	assert.Equal(t, resp1.Header.Get("X-Node-Uuid"), resp2.Header.Get("X-Node-Uuid"))

	raw := resp2.Header.Get("X-Relative-Path")
	assert.Equal(t, resp1.Header.Get("X-Relative-Path"), raw)
	rel := decodeRelativePathHeader(t, raw)
	assert.Equal(t, "originals/first take.MOV", rel)
	assert.False(t, filepath.IsAbs(rel))
	assert.NotContains(t, rel, archiveDir)
}

func TestTUSPreFinish_OmitsEmptyRelativePath(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "", escapeRelativePathHeader(""))
	assert.Equal(t, "a/b%20c", escapeRelativePathHeader("a/b c"))
	assert.Equal(t, "a%3Fb/%25", escapeRelativePathHeader("a?b/%"))
}

// TestTUSCreate_LocationIsHostRelative covers a create that arrives over plain
// HTTP from a TLS-terminating proxy (r.TLS == nil): tusd would build
// http://<host>/..., which a client pinned to its https:// base URL refuses.
// Both mounts must answer with a path-only Location instead.
func TestTUSCreate_LocationIsHostRelative(t *testing.T) {
	t.Parallel()
	srv, loc, _ := setupTUSUploadServer(t)

	for _, base := range tusUploadBasePaths {
		t.Run(base, func(t *testing.T) {
			h, err := srv.newTUSHandler(base)
			require.NoError(t, err)
			guarded := srv.tusAuthGuard(h)

			req := httptest.NewRequest(http.MethodPost, "http://dam.example.com"+base, nil)
			require.Nil(t, req.TLS)
			req.Header.Set("Tus-Resumable", "1.0.0")
			req.Header.Set("Upload-Length", "10")
			req.Header.Set("Upload-Metadata", tusMeta("filename", "proxied.jpg",
				"storageLocationId", strconv.FormatInt(loc.ID, 10)))
			req = req.WithContext(auth.WithPrincipal(req.Context(),
				auth.Principal{Kind: auth.KindMachine, Name: "device-1"}))

			rec := httptest.NewRecorder()
			guarded.ServeHTTP(rec, req)
			require.Equal(t, http.StatusCreated, rec.Code, "%s", rec.Body.String())

			location := rec.Header().Get("Location")
			assert.False(t, strings.HasPrefix(location, "http://"), "Location %q is http-absolute", location)
			u, err := url.Parse(location)
			require.NoError(t, err)
			assert.False(t, u.IsAbs(), "Location %q must be host-relative", location)
			assert.Empty(t, u.Host)
			assert.Regexp(t, "^"+base+"/[0-9a-f]+$", location)

			// Against the client's public base URL it resolves to the https
			// origin the client used.
			public, err := url.Parse("https://dam.example.org")
			require.NoError(t, err)
			assert.Equal(t, "https://dam.example.org"+location, public.ResolveReference(u).String())
		})
	}
}

func TestRelativeLocationWriter(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"http://dam.internal:8080/api/v1/uploads/tus/abc":  "/api/v1/uploads/tus/abc",
		"https://dam.example.org/api/v1/uploads/tus/abc?x": "/api/v1/uploads/tus/abc?x",
		"/api/v1/uploads/tus/abc":                          "/api/v1/uploads/tus/abc",
	}
	for in, want := range cases {
		rec := httptest.NewRecorder()
		w := &relativeLocationWriter{ResponseWriter: rec}
		w.Header().Set("Location", in)
		_, _ = w.Write([]byte("x"))
		assert.Equal(t, want, rec.Header().Get("Location"), "Write: %s", in)

		for name, send := range map[string]func(w *relativeLocationWriter){
			"WriteHeader": func(w *relativeLocationWriter) { w.WriteHeader(http.StatusCreated) },
			"Flush":       func(w *relativeLocationWriter) { require.NoError(t, http.NewResponseController(w).Flush()) },
			"Flusher":     func(w *relativeLocationWriter) { w.Flush() },
			// An informational response first: the final status must still
			// go out with the relative form.
			"104 then 201": func(w *relativeLocationWriter) {
				w.WriteHeader(104)
				w.Header().Set("Location", in)
				w.WriteHeader(http.StatusCreated)
			},
		} {
			rec := httptest.NewRecorder()
			w := &relativeLocationWriter{ResponseWriter: rec}
			w.Header().Set("Location", in)
			send(w)
			assert.Equal(t, want, rec.Header().Get("Location"), "%s: %s", name, in)
		}
	}
}

func TestListUploads(t *testing.T) {
	srv, _, _ := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	listUploads := func() (int, string, struct {
		Uploads          []InFlightUploadDTO `json:"uploads"`
		Total            int                 `json:"total"`
		TotalOffsetBytes int64               `json:"totalOffsetBytes"`
		TotalSizeBytes   int64               `json:"totalSizeBytes"`
	}) {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/uploads", nil)
		require.NoError(t, err)
		req.Header.Set("X-Authentik-Username", "admin")
		req.Header.Set("X-Authentik-Groups", "branchdam-admins")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var out struct {
			Uploads          []InFlightUploadDTO `json:"uploads"`
			Total            int                 `json:"total"`
			TotalOffsetBytes int64               `json:"totalOffsetBytes"`
			TotalSizeBytes   int64               `json:"totalSizeBytes"`
		}
		if resp.StatusCode == http.StatusOK {
			require.NoError(t, json.Unmarshal(raw, &out))
		}
		return resp.StatusCode, string(raw), out
	}

	// Start two uploads: one will finish, one will be deleted.
	payload1 := []byte("hello world!")
	loc1 := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "admin", int64(len(payload1)), tusMeta("filename", "clip1.mp4"))
	patch1 := tusPatch(t, loc1, "admin", 0, payload1[:5])
	_ = patch1.Body.Close()
	require.Equal(t, http.StatusNoContent, patch1.StatusCode)

	loc2 := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "admin", 20, tusMeta("filename", "clip2.mp4"))
	patch2 := tusPatch(t, loc2, "admin", 0, []byte("12345678"))
	_ = patch2.Body.Close()
	require.Equal(t, http.StatusNoContent, patch2.StatusCode)

	status, raw, listed := listUploads()
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 2, listed.Total)
	assert.Equal(t, int64(13), listed.TotalOffsetBytes)
	assert.Equal(t, int64(32), listed.TotalSizeBytes)
	assert.NotContains(t, raw, "user:forward:")
	assert.NotContains(t, raw, srv.tus.Root())

	byName := make(map[string]InFlightUploadDTO, len(listed.Uploads))
	for _, u := range listed.Uploads {
		byName[u.Filename] = u
	}
	assert.Equal(t, int64(5), byName["clip1.mp4"].Offset)
	assert.Equal(t, int64(12), byName["clip1.mp4"].Size)
	assert.Equal(t, "browser", byName["clip1.mp4"].Source)
	assert.Empty(t, byName["clip1.mp4"].Device)
	assert.Equal(t, int64(8), byName["clip2.mp4"].Offset)
	assert.Equal(t, int64(20), byName["clip2.mp4"].Size)

	// Final PATCH finishes clip1.mp4; it disappears from the list.
	finalPatch := tusPatch(t, loc1, "admin", 5, payload1[5:])
	_ = finalPatch.Body.Close()
	require.Equal(t, http.StatusNoContent, finalPatch.StatusCode)

	_, _, listed = listUploads()
	assert.Equal(t, 1, listed.Total)
	require.Len(t, listed.Uploads, 1)
	assert.Equal(t, "clip2.mp4", listed.Uploads[0].Filename)

	// DELETE terminates clip2.mp4; it also disappears.
	delReq, err := http.NewRequest(http.MethodDelete, loc2, nil)
	require.NoError(t, err)
	delReq.Header.Set("Tus-Resumable", "1.0.0")
	delReq.Header.Set("X-Authentik-Username", "admin")
	delResp, err := http.DefaultClient.Do(delReq)
	require.NoError(t, err)
	_ = delResp.Body.Close()
	require.Equal(t, http.StatusNoContent, delResp.StatusCode)

	_, _, listed = listUploads()
	assert.Equal(t, 0, listed.Total)
	assert.Empty(t, listed.Uploads)

	// Nil tus store returns an empty list rather than an error.
	srv.tus = nil
	status, _, listed = listUploads()
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 0, listed.Total)
	assert.Empty(t, listed.Uploads)
}

func TestListUploads_AgentDeviceLabel(t *testing.T) {
	srv, _, pairSvc, _ := newPairingUploadTestServer(t)
	store, err := tusupload.NewStore(tusupload.Config{
		Root:    filepath.Join(t.TempDir(), "tus"),
		MaxSize: DefaultMaxUploadSizeBytes,
	})
	require.NoError(t, err)
	store.SetComplete(srv.completeTUSUpload)
	srv.tus = store

	ctx := context.Background()
	_, key, err := pairSvc.CreatePairing(ctx, "Field Rig", "test-admin", 0, stubQRPayloadForAttrTest)
	require.NoError(t, err)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Create and partially PATCH an upload through the agent tus mount.
	createReq, err := http.NewRequest(http.MethodPost, ts.URL+tusAgentBasePath, nil)
	require.NoError(t, err)
	createReq.Header.Set("Tus-Resumable", "1.0.0")
	createReq.Header.Set("Upload-Length", "10")
	createReq.Header.Set("Upload-Metadata", tusMeta("filename", "clip_agent.mp4"))
	createReq.Header.Set("X-API-Key", key.Plaintext)
	createResp, err := http.DefaultClient.Do(createReq)
	require.NoError(t, err)
	body, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	require.Equal(t, http.StatusCreated, createResp.StatusCode, "%s", body)

	base, err := url.Parse(ts.URL + tusAgentBasePath)
	require.NoError(t, err)
	ref, err := url.Parse(createResp.Header.Get("Location"))
	require.NoError(t, err)
	loc := base.ResolveReference(ref).String()

	patchReq, err := http.NewRequest(http.MethodPatch, loc, bytes.NewReader([]byte("abcd")))
	require.NoError(t, err)
	patchReq.Header.Set("Tus-Resumable", "1.0.0")
	patchReq.Header.Set("Upload-Offset", "0")
	patchReq.Header.Set("Content-Type", "application/offset+octet-stream")
	patchReq.Header.Set("X-API-Key", key.Plaintext)
	patchResp, err := http.DefaultClient.Do(patchReq)
	require.NoError(t, err)
	_ = patchResp.Body.Close()
	require.Equal(t, http.StatusNoContent, patchResp.StatusCode)

	// Stage a second agent upload whose agent ID has no pairing row.
	_, err = store.NewUpload(tusupload.WithOwner(ctx, "agent:unknown-agent"), handler.FileInfo{
		Size:    6,
		Storage: map[string]string{tusupload.StorageKeyParams: `{"filename":"orphan.mp4"}`},
	})
	require.NoError(t, err)

	resp, err := http.Get(ts.URL + "/api/v1/uploads")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var listed struct {
		Uploads []InFlightUploadDTO `json:"uploads"`
		Total   int                 `json:"total"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&listed))
	require.Equal(t, 2, listed.Total)

	byName := make(map[string]InFlightUploadDTO, len(listed.Uploads))
	for _, u := range listed.Uploads {
		byName[u.Filename] = u
	}
	assert.Equal(t, "agent", byName["clip_agent.mp4"].Source)
	assert.Equal(t, "Field Rig", byName["clip_agent.mp4"].Device)
	assert.Equal(t, int64(4), byName["clip_agent.mp4"].Offset)
	assert.Equal(t, int64(10), byName["clip_agent.mp4"].Size)

	assert.Equal(t, "agent", byName["orphan.mp4"].Source)
	assert.Empty(t, byName["orphan.mp4"].Device)
	assert.Equal(t, int64(0), byName["orphan.mp4"].Offset)
	assert.Equal(t, int64(6), byName["orphan.mp4"].Size)
}

func TestTUSPreCreateSkipsHousekeepingFiles(t *testing.T) {
	srv, loc, _ := setupTUSUploadServer(t)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	endpoint := ts.URL + tusBrowserBasePath

	// Housekeeping file is rejected in pre-create with 422 ERR_SKIPPED_FILE before storing any bytes.
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", "128")
	req.Header.Set("Upload-Metadata", tusMeta(
		"filename", "DJI_0001_D.SCR",
		"storageLocationId", strconv.FormatInt(loc.ID, 10),
	))
	req.Header.Set("X-Authentik-Username", "admin")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "ERR_SKIPPED_FILE")

	items, err := srv.tus.List()
	require.NoError(t, err)
	assert.Empty(t, items, "rejected housekeeping upload must not create staged state")

	// Normal media file is accepted.
	location := tusCreateUpload(t, endpoint, "admin", 128, tusMeta(
		"filename", "DJI_0001_D.MP4",
		"storageLocationId", strconv.FormatInt(loc.ID, 10),
	))
	assert.NotEmpty(t, location)
}
