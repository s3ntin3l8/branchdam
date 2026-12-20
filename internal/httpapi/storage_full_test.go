package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

// enospcWriter fails every write the way a full disk does.
type enospcWriter struct{ err error }

func (w enospcWriter) Write([]byte) (int, error) { return 0, w.err }

func fakeDisk(free, total uint64, calls *int) func(string) (uint64, uint64, error) {
	return func(string) (uint64, uint64, error) {
		if calls != nil {
			*calls++
		}
		return free, total, nil
	}
}

func TestAgentHandshake_IngestTargetAndTrashPolicy(t *testing.T) {
	t.Parallel()
	srv, loc, _ := setupUploadTestArchive(t)
	cfg := &config.Config{}
	if cur := srv.cfg(); cur != nil {
		c := *cur
		cfg = &c
	}
	cfg.Agent.TrashOnDeviceDeletion = true
	srv.cfgProvider = staticConfigProvider{cfg: cfg}
	calls := 0
	const gib = uint64(1) << 30
	srv.diskUsage = fakeDisk(10*gib, 100*gib, &calls)

	handshake := func() map[string]any {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", strings.NewReader(`{"agentId":"test-device"}`))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body
	}

	body := handshake()
	assert.Equal(t, true, body["trashOnDeviceDeletion"])
	target, ok := body["ingestTarget"].(map[string]any)
	require.True(t, ok, "ingestTarget missing: %v", body)
	assert.EqualValues(t, loc.ID, target["storageLocationId"])
	assert.EqualValues(t, 10*gib, target["freeBytes"])
	assert.EqualValues(t, 100*gib, target["totalBytes"])
	assert.Equal(t, true, target["lowSpace"], "10 GiB free is under the 20 GiB line")

	// A second handshake inside the TTL reuses the cached figures.
	handshake()
	assert.Equal(t, 1, calls)
}

func TestFreeSpaceCache_ExpiresAfterTTL(t *testing.T) {
	srv, _, _ := setupUploadTestArchive(t)
	calls := 0
	srv.diskUsage = fakeDisk(1, 2, &calls)
	_, _, err := srv.freeSpace("/x")
	require.NoError(t, err)
	_, _, _ = srv.freeSpace("/x")
	assert.Equal(t, 1, calls)

	srv.freeSpaceCache.mu.Lock()
	e := srv.freeSpaceCache.entries["/x"]
	e.at = clock.Real().Add(-freeSpaceTTL - time.Second)
	srv.freeSpaceCache.entries["/x"] = e
	srv.freeSpaceCache.mu.Unlock()
	_, _, _ = srv.freeSpace("/x")
	assert.Equal(t, 2, calls)
}

func TestLowSpaceThreshold(t *testing.T) {
	t.Parallel()
	const gib = uint64(1) << 30
	low, crit := lowSpaceThreshold(500*gib, 1000*gib)
	assert.False(t, low)
	assert.False(t, crit)
	low, crit = lowSpaceThreshold(15*gib, 100*gib)
	assert.True(t, low)
	assert.False(t, crit)
	low, crit = lowSpaceThreshold(3*gib, 100*gib)
	assert.True(t, low)
	assert.True(t, crit)
	low, crit = lowSpaceThreshold(0, 0)
	assert.False(t, low || crit)
}

func TestAgentUpload_ENOSPCIs507StorageFull(t *testing.T) {
	t.Parallel()
	for name, errno := range map[string]error{"ENOSPC": syscall.ENOSPC, "EDQUOT": syscall.EDQUOT} {
		t.Run(name, func(t *testing.T) {
			srv, _, archiveDir := setupUploadTestArchive(t)
			srv.wrapUploadWriter = func(io.Writer) io.Writer { return enospcWriter{err: errno} }

			req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("some bytes")))
			req.Header.Set("X-API-Key", routeTestAgentKey)
			req.Header.Set("X-Filename", "full.jpg")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			p := requireAgentProblem(t, rec, http.StatusInsufficientStorage, apierr.CodeStorageFull)
			assert.NotContains(t, p.Detail, archiveDir)

			// Nothing half-written stays: no final file, no .part.
			var left []string
			require.NoError(t, filepath.WalkDir(archiveDir, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					left = append(left, p)
				}
				return err
			}))
			assert.Empty(t, left)
		})
	}
}

func TestTUSUpload_PatchENOSPCIs507StorageFull(t *testing.T) {
	t.Parallel()
	srv, _, archiveDir := setupTUSUploadServer(t)
	srv.tus.SetChunkWriterWrapper(func(io.Writer) io.Writer { return enospcWriter{err: syscall.ENOSPC} })
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := []byte("0123456789")
	loc := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)), tusMeta("filename", "full.jpg"))
	resp := tusPatch(t, loc, "alice", 0, payload)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusInsufficientStorage, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "STORAGE_FULL")

	files, err := os.ReadDir(archiveDir)
	require.NoError(t, err)
	assert.Empty(t, files, "nothing may be live in the archive")
	assert.Nil(t, srv.tus.Completion(strings.TrimPrefix(loc, ts.URL+tusBrowserBasePath+"/")))
}

func TestTUSUpload_FinalizationENOSPCIs507StorageFull(t *testing.T) {
	t.Parallel()
	srv, _, archiveDir := setupTUSUploadServer(t)
	srv.wrapUploadWriter = func(io.Writer) io.Writer { return enospcWriter{err: syscall.ENOSPC} }
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	payload := []byte("0123456789")
	loc := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(payload)), tusMeta("filename", "full.jpg"))
	resp := tusPatch(t, loc, "alice", 0, payload)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusInsufficientStorage, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "STORAGE_FULL")
	files, err := os.ReadDir(archiveDir)
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestTUSCreate_RefusesWhenUploadExceedsFreeSpaceMinusMargin(t *testing.T) {
	srv, _, _ := setupTUSUploadServer(t)
	const gib = uint64(1) << 30
	srv.diskUsage = fakeDisk(5*gib, 100*gib, nil)
	srv.sameVolume = func(string, string) bool { return false }
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	create := func(size uint64) *http.Response {
		req, err := http.NewRequest(http.MethodPost, ts.URL+tusBrowserBasePath, nil)
		require.NoError(t, err)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", strconv.FormatUint(size, 10))
		req.Header.Set("Upload-Metadata", tusMeta("filename", "big.mov"))
		req.Header.Set("X-Authentik-Username", "alice")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}

	// 4 GiB + 1 GiB margin == 5 GiB free: fits exactly.
	ok := create(4 * gib)
	_ = ok.Body.Close()
	assert.Equal(t, http.StatusCreated, ok.StatusCode)

	// One byte more does not.
	resp := create(4*gib + 1)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusInsufficientStorage, resp.StatusCode, "%s", body)
	assert.Contains(t, string(body), "STORAGE_FULL")
}

func TestTUSCreate_SharedVolumeNeedsTwiceTheSize(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)
	const gib = uint64(1) << 30
	srv.diskUsage = fakeDisk(10*gib, 100*gib, nil)
	srv.sameVolume = func(string, string) bool { return true }
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 4 GiB twice + 1 GiB margin = 9 GiB <= 10 GiB free: fits.
	status, body := tusCreateRaw(t, ts.URL, 4*gib, "a.mov")
	require.Equal(t, http.StatusCreated, status, body)
	// 5 GiB alone would fit (6 <= 10) but twice does not (11 > 10).
	status, body = tusCreateRaw(t, ts.URL, 5*gib, "b.mov")
	require.Equal(t, http.StatusInsufficientStorage, status, body)
	assert.Contains(t, body, "STORAGE_FULL")
}

func TestTUSIngestErrorMapping_StorageFull(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)
	err := srv.tusIngestError(t.Context(), syscall.ENOSPC)
	assert.Equal(t, tusupload.ErrStorageFull, err)
}

func tusCreateRaw(t *testing.T, base string, size uint64, filename string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+tusBrowserBasePath, nil)
	require.NoError(t, err)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Upload-Length", strconv.FormatUint(size, 10))
	req.Header.Set("Upload-Metadata", tusMeta("filename", filename))
	req.Header.Set("X-Authentik-Username", "alice")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, string(body)
}

func TestTUSCreate_RefusesWhenStagingVolumeIsFull(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)
	const gib = uint64(1) << 30
	stagingRoot := srv.tus.Root()
	srv.sameVolume = func(string, string) bool { return false }
	srv.diskUsage = func(p string) (uint64, uint64, error) {
		if p == stagingRoot {
			return 2 * gib, 10 * gib, nil
		}
		return 1000 * gib, 2000 * gib, nil
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, body := tusCreateRaw(t, ts.URL, 10*gib, "big.mov")
	require.Equal(t, http.StatusInsufficientStorage, status, body)
	assert.Contains(t, body, "STORAGE_FULL")
}

func TestTUSCreate_InputErrorsOutrankStorageFull(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTUSUploadServer(t)
	const gib = uint64(1) << 30
	srv.diskUsage = fakeDisk(gib/2, 10*gib, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, body := tusCreateRaw(t, ts.URL, 100, "Thumbs.db")
	assert.NotEqual(t, http.StatusInsufficientStorage, status, body)
	assert.Contains(t, body, "ERR_SKIPPED_FILE")
}
