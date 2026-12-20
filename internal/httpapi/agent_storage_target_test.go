package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// addStorageLocation creates a location row under a fresh temp root and
// optionally deactivates it. It returns the row and its resolved root.
func addStorageLocation(t *testing.T, database *db.DB, name, tier string, readOnly, active, virtual bool) (sqlcgen.StorageLocation, string) {
	t.Helper()
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(root, 0o755))
	root, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	b2i := func(b bool) int64 {
		if b {
			return 1
		}
		return 0
	}
	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: name, RootPath: root, Tier: tier, ReadOnly: b2i(readOnly), IsVirtual: b2i(virtual),
		})
		if err != nil {
			return err
		}
		if !active {
			return q.SetStorageLocationActive(ctx, sqlcgen.SetStorageLocationActiveParams{ID: loc.ID, IsActive: 0})
		}
		return nil
	}))
	return loc, root
}

// TestAgentHandshake_StorageLocations: the handshake lists exactly the
// active Tier-0 locations (virtual by default, so listed regardless) and the
// active non-virtual Tier-3 locations in id order, read-only Tier-3 included
// with its flag.
func TestAgentHandshake_StorageLocations(t *testing.T) {
	t.Parallel()
	// serverWithGuard seeds staging (Tier-0), exports (Tier-2) and a
	// read-only Tier-3 archive.
	srv, database, _, staging, _, archive := serverWithGuard(t)
	virtualT0, virtualT0Root := addStorageLocation(t, database, "virtual-t0", "TIER0_LOCAL_STAGING", false, true, true)
	writable, writableRoot := addStorageLocation(t, database, "writable-t3", "TIER3_MASTER_ARCHIVE", false, true, false)
	addStorageLocation(t, database, "inactive-t3", "TIER3_MASTER_ARCHIVE", false, false, false)
	addStorageLocation(t, database, "inactive-t0", "TIER0_LOCAL_STAGING", false, false, true)
	addStorageLocation(t, database, "scratch-t1", "TIER1_LOCAL_SCRATCH", false, true, false)
	addStorageLocation(t, database, "virtual-t3", "TIER3_MASTER_ARCHIVE", false, true, true)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]string{"agentId": "test-device"}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var res struct {
		StorageLocations []agentStorageLocationDTO `json:"storageLocations"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))

	locs, err := database.Reader.ListStorageLocations(context.Background())
	require.NoError(t, err)
	idByName := map[string]int64{}
	for _, l := range locs {
		idByName[l.Name] = l.ID
	}
	assert.Equal(t, []agentStorageLocationDTO{
		{ID: idByName["staging"], Name: "staging", Tier: "TIER0_LOCAL_STAGING", RootPath: staging, ReadOnly: false},
		{ID: idByName["archive"], Name: "archive", Tier: "TIER3_MASTER_ARCHIVE", RootPath: archive, ReadOnly: true},
		{ID: virtualT0.ID, Name: "virtual-t0", Tier: "TIER0_LOCAL_STAGING", RootPath: virtualT0Root, ReadOnly: false},
		{ID: writable.ID, Name: "writable-t3", Tier: "TIER3_MASTER_ARCHIVE", RootPath: writableRoot, ReadOnly: false},
	}, res.StorageLocations)
}

// regularFiles lists the regular files under root.
func regularFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	}))
	return out
}

// TestAgentUpload_StorageLocationHeader: X-Storage-Location-Id picks the
// target Tier-3 location; an unusable or malformed id is refused with a
// problem document before any byte is stored; no header keeps the first
// writable Tier-3 location, as does an explicit 0.
func TestAgentUpload_StorageLocationHeader(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	_, firstRoot := addStorageLocation(t, database, "first-t3", "TIER3_MASTER_ARCHIVE", false, true, false)
	second, secondRoot := addStorageLocation(t, database, "second-t3", "TIER3_MASTER_ARCHIVE", false, true, false)
	inactive, inactiveRoot := addStorageLocation(t, database, "inactive-t3", "TIER3_MASTER_ARCHIVE", false, false, false)
	syncGuardFromDB(t, srv, database)

	locs, err := database.Reader.ListStorageLocations(context.Background())
	require.NoError(t, err)
	idByName := map[string]int64{}
	for _, l := range locs {
		idByName[l.Name] = l.ID
	}

	upload := func(name, locHeader string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(body))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", name)
		if locHeader != "" {
			req.Header.Set("X-Storage-Location-Id", locHeader)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	refusals := []struct {
		name   string
		header string
		status int
		code   string
	}{
		{"read-only Tier-3", strconv.FormatInt(idByName["archive"], 10), http.StatusForbidden, "READ_ONLY_TARGET"},
		{"inactive Tier-3", strconv.FormatInt(inactive.ID, 10), http.StatusBadRequest, "VALIDATION_FAILED"},
		{"Tier-0", strconv.FormatInt(idByName["staging"], 10), http.StatusBadRequest, "VALIDATION_FAILED"},
		{"Tier-2", strconv.FormatInt(idByName["exports"], 10), http.StatusBadRequest, "VALIDATION_FAILED"},
		{"unknown id", "999999", http.StatusBadRequest, "VALIDATION_FAILED"},
		{"non-numeric", "archive", http.StatusBadRequest, "VALIDATION_FAILED"},
		{"negative", "-3", http.StatusBadRequest, "VALIDATION_FAILED"},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			rec := upload("refused.jpg", tc.header, []byte("refused payload "+tc.name))
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			assert.True(t, strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json"), rec.Header().Get("Content-Type"))
			var prob struct {
				Code string `json:"code"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &prob))
			assert.Equal(t, tc.code, prob.Code)
		})
	}
	for _, root := range []string{firstRoot, secondRoot, inactiveRoot} {
		assert.Empty(t, regularFiles(t, root), "refused uploads must store nothing under %s", root)
	}

	// Named target: the file lands under the second writable Tier-3 root.
	rec := upload("second.jpg", strconv.FormatInt(second.ID, 10), []byte("bytes for the second archive"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	node, err := database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, second.ID, node.StorageLocationID)
	assert.True(t, strings.HasPrefix(node.FilePath, secondRoot+string(filepath.Separator)), node.FilePath)
	assert.Len(t, regularFiles(t, secondRoot), 1)
	assert.Empty(t, regularFiles(t, firstRoot))

	// The named target is checked before the pre-write dedup shortcut: the
	// same bytes with a matching X-Blake3-Hash and a read-only target are
	// refused, not answered 200 DEDUPLICATED.
	dupReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte("bytes for the second archive")))
	dupReq.Header.Set("X-API-Key", routeTestAgentKey)
	dupReq.Header.Set("X-Filename", "dup.jpg")
	dupReq.Header.Set("X-Blake3-Hash", resp.Blake3Hash)
	dupReq.Header.Set("X-Storage-Location-Id", strconv.FormatInt(idByName["archive"], 10))
	dupRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dupRec, dupReq)
	assert.Equal(t, http.StatusForbidden, dupRec.Code, dupRec.Body.String())

	// No header: unchanged, the first writable Tier-3 location.
	rec = upload("default.jpg", "", []byte("bytes for the default archive"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	node, err = database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, idByName["first-t3"], node.StorageLocationID)
	assert.True(t, strings.HasPrefix(node.FilePath, firstRoot+string(filepath.Separator)), node.FilePath)

	// An explicit 0 means the default target, as tus's storageLocationId does.
	rec = upload("zero.jpg", "0", []byte("bytes for the zero-id default"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	node, err = database.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(t, err)
	assert.Equal(t, idByName["first-t3"], node.StorageLocationID)
}
