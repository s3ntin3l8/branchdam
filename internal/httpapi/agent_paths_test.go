package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// pathVariants returns dir/name spelled with redundant segments, without the
// cleaning filepath.Join would do.
func pathVariants(dir, name string) map[string]string {
	return map[string]string{
		"dot segment":    dir + "/./" + name,
		"double slash":   dir + "//" + name,
		"parent segment": dir + "/x/../" + name,
	}
}

func TestAgentRebaseRefusesReservedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, database, _ := streamTestServer(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".trash", "sub"), 0o755))
	for _, f := range []string{".trash/a.jpg", ".trash/sub/b.jpg", ".upload-1.part", "clip.mov.PART"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600))
	}
	require.NoError(t, os.Symlink(filepath.Join(dir, ".trash"), filepath.Join(dir, "alias")))
	require.NoError(t, os.Symlink(filepath.Join(dir, ".trash", "a.jpg"), filepath.Join(dir, "alias.jpg")))

	for name, target := range map[string]string{
		"trash":             dir + "/.trash/a.jpg",
		"nested trash":      dir + "/.trash/sub/b.jpg",
		"trash itself":      dir + "/.trash",
		"trash via dots":    dir + "/x/.././/.trash/a.jpg",
		"trash not present": dir + "/.trash/later.jpg",
		"upload staging":    dir + "/.upload-1.part",
		"part upper case":   dir + "/clip.mov.PART",
		"symlinked dir":     dir + "/alias/a.jpg",
		"symlinked file":    dir + "/alias.jpg",
	} {
		t.Run(name, func(t *testing.T) {
			const id = "00000000-0000-4000-8000-0000000ab001"
			rec := agentRequest(t, srv.Handler(), http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey,
				map[string]any{"nodeUuid": id, "targetPath": target})
			requireAgentProblem(t, rec, http.StatusBadRequest, "PATH_RESERVED")
			_, err := database.Reader.GetMediaNodeByUUID(context.Background(), id)
			assert.Error(t, err, "no node may be registered")
		})
	}
}

// A refused rebase of a node the device owns leaves the row where it was, and
// a redundant spelling is stored in its canonical form.
func TestAgentRebaseKnownNodePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, database, locID := streamTestServer(t, dir)
	const id = "00000000-0000-4000-8000-0000000ab002"
	orig := filepath.Join(dir, "orig.jpg")
	agentContentNode(t, database, locID, id, orig, "orig.jpg", "ACTIVE")
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetNodeCreator(context.Background(), sqlcgen.SetNodeCreatorParams{NodeUuid: id, AgentID: "test-device"})
	}))
	rebase := func(target string) *httptest.ResponseRecorder {
		return agentRequest(t, srv.Handler(), http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey,
			map[string]any{"nodeUuid": id, "targetPath": target})
	}
	stored := func() string {
		n, err := database.Reader.GetMediaNodeByUUID(context.Background(), id)
		require.NoError(t, err)
		return n.FilePath
	}

	requireAgentProblem(t, rebase(dir+"/.trash/orig.jpg"), http.StatusBadRequest, "PATH_RESERVED")
	assert.Equal(t, orig, stored())
	requireAgentProblem(t, rebase(dir+"/../../outside.jpg"), http.StatusBadRequest, "PATH_OUTSIDE_STORAGE")
	assert.Equal(t, orig, stored())

	for name, variant := range pathVariants(dir, "moved.jpg") {
		t.Run(name, func(t *testing.T) {
			rec := rebase(variant)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"filePath":"`+filepath.Join(dir, "moved.jpg")+`"`)
			assert.Equal(t, filepath.Join(dir, "moved.jpg"), stored())
		})
	}
}

// Another spelling of a live node's path never becomes a second node.
func TestAgentRebaseVariantOfLivePathIsNoDuplicate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, database, locID := streamTestServer(t, dir)
	live := filepath.Join(dir, "live.jpg")
	agentContentNode(t, database, locID, "00000000-0000-4000-8000-0000000ab003", live, "live.jpg", "ACTIVE")
	for name, variant := range pathVariants(dir, "live.jpg") {
		t.Run(name, func(t *testing.T) {
			const id = "00000000-0000-4000-8000-0000000ab004"
			rec := agentRequest(t, srv.Handler(), http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey,
				map[string]any{"nodeUuid": id, "targetPath": variant})
			requireAgentProblem(t, rec, http.StatusConflict, "PATH_CONFLICT")
			_, err := database.Reader.GetMediaNodeByUUID(context.Background(), id)
			assert.Error(t, err, "no second node for the same file")
		})
	}
}

// Rows recorded before paths were validated must not be served either.
func TestStreamRefusesReservedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, database, locID := streamTestServer(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".trash"), 0o755))
	for i, rel := range []string{"/.trash/a.jpg", "/x/../.trash/b.jpg", "/.upload-1.part"} {
		path := dir + rel
		require.NoError(t, os.WriteFile(filepath.Clean(path), []byte("reserved-bytes"), 0o600))
		id := "00000000-0000-4000-8000-0000000ab01" + string(rune('0'+i))
		node := agentContentNode(t, database, locID, id, path, "a.jpg", "ACTIVE")

		rec := agentContentGet(srv, id, map[string]string{"X-API-Key": routeTestAgentKey})
		requireAgentProblem(t, rec, http.StatusNotFound, "NOT_FOUND")

		direct := httptest.NewRecorder()
		srv.serveMasterFile(direct, httptest.NewRequest(http.MethodGet, "/", nil), node, false)
		assert.Equal(t, http.StatusNotFound, direct.Code, rel)
		assert.NotContains(t, direct.Body.String(), "reserved-bytes")
	}
}

func TestResolveSnapshotCanonicalisesTimelinePath(t *testing.T) {
	t.Parallel()
	srv, database, timelineUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(timelineUUID, sourceUUID, "/storage/media/a.mov", "clip")
	body["timelines"].([]map[string]any)[0]["filePath"] = "/virtual/resolve/x/..//Edit"
	for range 2 { // the second pass finds the stored row
		rec := postResolveSnapshot(t, srv, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	node, err := database.Reader.GetMediaNodeByUUID(context.Background(), timelineUUID)
	require.NoError(t, err)
	assert.Equal(t, "/virtual/resolve/Edit", node.FilePath)
}

func TestUploadRelativePathRefusesTrash(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{".trash", "/.trash/x", "a/../.trash", "a/.TRASH/b"} {
		_, err := resolveUploadRelativePath(rel, "a.jpg")
		require.ErrorIs(t, err, ErrInvalidPath, rel)
		_, _, err = validateTargetPath("/srv", filepath.Join(rel, "a.jpg"))
		require.ErrorIs(t, err, ErrInvalidPath, rel)
	}
	got, err := resolveUploadRelativePath("2026/trip", "a.jpg")
	require.NoError(t, err)
	assert.Equal(t, "2026/trip/a.jpg", got)
}

func TestUploadTargetRefusesLinkIntoTrash(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, _, _ := streamTestServer(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".trash"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(dir, ".trash"), filepath.Join(dir, "alias")))
	_, _, err := srv.validateUploadTarget(dir, "alias/a.jpg")
	require.ErrorIs(t, err, ErrInvalidPath)
	_, target, err := srv.validateUploadTarget(dir, "2026/a.jpg")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "2026", "a.jpg"), target)
}

func TestResolveSnapshotOccupiedPathIsConflict(t *testing.T) {
	t.Parallel()
	srv, _, timelineUUID, sourceUUID := resolveSnapshotServer(t)
	body := resolveSnapshotBody(timelineUUID, sourceUUID, "/storage/media/a.mov", "clip")
	timeline := body["timelines"].([]map[string]any)[0]
	timeline["filePath"] = "/virtual/resolve/Edit"
	rec := postResolveSnapshot(t, srv, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	timeline["nodeUuid"] = "018f0000-0000-7000-8000-000000000103"
	timeline["filePath"] = "/virtual/resolve/./Edit"
	requireAgentProblem(t, postResolveSnapshot(t, srv, body), http.StatusConflict, "SNAPSHOT_CONFLICT")
}
