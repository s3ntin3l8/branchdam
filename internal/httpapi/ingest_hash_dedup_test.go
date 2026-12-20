package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
)

func TestReimportOfARewrittenFileDeduplicates(t *testing.T) {
	t.Parallel()
	srv, _, archiveDir := setupUploadTestArchive(t)
	ctx := context.Background()
	original := []byte("\xff\xd8\xff\xe0 the bytes as they came off the card")
	rewritten := []byte("\xff\xd8\xff\xe0 the same picture after exiftool wrote tags into it")
	sum := func(b []byte) string {
		h := blake3.Sum256(b)
		return hex.EncodeToString(h[:])
	}

	upload := func(name, expected string) (int, AgentUploadResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(original))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", name)
		if expected != "" {
			req.Header.Set("X-Blake3-Hash", expected)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		var res AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res), rec.Body.String())
		return rec.Code, res
	}
	files := func() []string {
		t.Helper()
		var out []string
		require.NoError(t, filepath.WalkDir(archiveDir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				out = append(out, filepath.Base(path))
			}
			return err
		}))
		return out
	}

	code, first := upload("DSC_0001.JPG", "")
	require.Equal(t, http.StatusCreated, code)
	node, err := srv.db.Reader.GetMediaNodeByUUID(ctx, first.NodeUUID)
	require.NoError(t, err)

	// Stand in for metadata inheritance: rewrite the file, then record it the
	// way pipeline.InheritMetadata does.
	require.NoError(t, os.WriteFile(node.FilePath, rewritten, 0o644))
	fastHash, err := hashing.FastHash(bytes.NewReader(rewritten), int64(len(rewritten)))
	require.NoError(t, err)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: node.ID, SizeBytes: int64(len(rewritten)), MtimeUnix: node.MtimeUnix + 1, FastHash: &fastHash,
		})
	}))

	// Fast-hash pre-screen matches both the original bytes and the rewritten bytes.
	origFast, err := hashing.FastHash(bytes.NewReader(original), int64(len(original)))
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		fast     string
		size     int64
		expected bool
	}{
		{"original fastHash and size", origFast, int64(len(original)), true},
		{"original fastHash without size", origFast, 0, true},
		{"original fastHash with wrong size", origFast, int64(len(original)) + 1, false},
		{"rewritten fastHash and size", fastHash, int64(len(rewritten)), true},
	} {
		q := url.Values{}
		q.Set("fastHash", tc.fast)
		if tc.size > 0 {
			q.Set("sizeBytes", strconv.FormatInt(tc.size, 10))
		}
		code, res, raw := getCheckContent(t, srv.Handler(), q)
		require.Equal(t, http.StatusOK, code, tc.name)
		assert.Equal(t, tc.expected, res.PossibleMatch, tc.name)
		assert.False(t, res.Found, tc.name)
		assertNoNodeIdentity(t, raw)
	}

	// Both dedup lookups: with the pre-flight hash header and without it.
	for _, expected := range []string{sum(original), ""} {
		code, res := upload("DSC_0001.JPG", expected)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, "DEDUPLICATED", res.Status)
		assert.Equal(t, first.NodeUUID, res.NodeUUID)
		assert.Equal(t, first.RelativePath, res.RelativePath)
		assert.Empty(t, res.Blake3Hash, "the offered hash is not the stored file's hash")
		assert.Equal(t, []string{"DSC_0001.JPG"}, files(), "no second copy, no _1 file")
	}

	check := httptest.NewRequest(http.MethodGet, "/api/v1/agent/check-content?fullHash="+sum(original), nil)
	check.Header.Set("X-API-Key", routeTestAgentKey)
	checkRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(checkRec, check)
	var found AgentCheckContentResult
	require.NoError(t, json.Unmarshal(checkRec.Body.Bytes(), &found))
	assert.True(t, found.Found)
	assert.Equal(t, first.NodeUUID, found.NodeUUID)

	nodeStatus := func() string {
		t.Helper()
		status := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
			"nodeUuids": []string{first.NodeUUID},
		}))
		status.Header.Set("X-API-Key", routeTestAgentKey)
		status.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, status)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	assert.Contains(t, nodeStatus(), `"verified":false`)

	// Once the backfill has hashed the rewritten bytes, that hash is echoed.
	current := sum(rewritten)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{ID: node.ID, FullHash: &current}); err != nil {
			return err
		}
		return db.RecordFullHashSource(ctx, q, node.ID, &current, db.HashSourceServer)
	}))
	// verified then speaks for the rewritten bytes, which is what fullHash shows.
	assert.Contains(t, nodeStatus(), `"verified":true`)
	assert.Contains(t, nodeStatus(), `"fullHash":"`+current+`"`)
	_, res := upload("DSC_0001.JPG", sum(original))
	assert.Equal(t, "DEDUPLICATED", res.Status)
	assert.Equal(t, current, res.Blake3Hash)
	assert.Equal(t, []string{"DSC_0001.JPG"}, files())
}
