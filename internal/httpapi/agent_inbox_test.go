package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	inboxKeyA = "inbox-device-a-key"
	inboxKeyB = "inbox-device-b-key"
)

type inboxEnv struct {
	h            http.Handler
	srv          *Server
	db           *db.DB
	guard        *storage.Guard
	box, archive string
	archiveID    int64
}

func newInboxEnv(t *testing.T, withInbox bool) *inboxEnv {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	e := &inboxEnv{box: filepath.Join(root, "box"), archive: filepath.Join(root, "archive")}
	require.NoError(t, os.MkdirAll(e.box, 0o755))
	require.NoError(t, os.MkdirAll(e.archive, 0o755))
	e.db, err = db.Open(ctx, filepath.Join(root, "inbox.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = e.db.Close() })

	var boxID int64
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		arch, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		e.archiveID = arch.ID
		box, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "box", RootPath: e.box, Tier: "TIER1_LOCAL_SCRATCH", Inbox: 1,
		})
		boxID = box.ID
		return err
	}))
	locs := []storage.Location{{ID: e.archiveID, Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"}}
	if withInbox {
		locs = append(locs, storage.Location{ID: boxID, Name: "box", RootPath: e.box, Tier: "TIER1_LOCAL_SCRATCH", Inbox: true})
	}
	e.guard = storage.NewGuard(locs)
	e.srv = New(Deps{
		Config: &config.Config{}, DB: e.db, Guard: e.guard, Version: "test",
		agentKeyLookup: NewStubAgentKeyLookup(map[string]string{inboxKeyA: "device-a", inboxKeyB: "device-b"}),
	})
	e.h = e.srv.Handler()
	return e
}

func inboxHash(data string) string {
	sum := blake3.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func (e *inboxEnv) post(key, name string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/inbox", body)
	req.Header.Set("X-API-Key", key)
	req.Header.Set("X-Filename", name)
	req.Header.Set("X-File-Mtime", "1760000000")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *inboxEnv) upload(t *testing.T, key, name, content string, want int) AgentInboxUploadResponse {
	t.Helper()
	rec := e.post(key, name, bytes.NewReader([]byte(content)), "X-Blake3-Hash", inboxHash(content))
	require.Equal(t, want, rec.Code, rec.Body.String())
	var res AgentInboxUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	return res
}

func (e *inboxEnv) list(t *testing.T, key string) []agentInboxItemDTO {
	t.Helper()
	rec := agentRequest(t, e.h, http.MethodGet, "/api/v1/agent/inbox", key, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Items []agentInboxItemDTO `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Items
}

func (e *inboxEnv) files(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(e.box)
	require.NoError(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (e *inboxEnv) archiveNode(t *testing.T, name, content, lifecycle string) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(e.archive, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	hash := inboxHash(content)
	uuid := "node-" + name
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid, StorageLocationID: e.archiveID, FilePath: path, FileName: name,
			SizeBytes: int64(len(content)), FullHash: &hash,
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: lifecycle,
		})
		return err
	}))
	return uuid
}

func TestAgentInboxUploadThenFiledByPoller(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	ctx := context.Background()

	res := e.upload(t, inboxKeyA, "clip.mov", "film bytes", http.StatusCreated)
	assert.Equal(t, "RECEIVED", res.Status)
	assert.Equal(t, "WAITING", res.State)
	assert.NotZero(t, res.ItemID)
	assert.Equal(t, []string{"clip.mov"}, e.files(t))
	info, err := os.Stat(filepath.Join(e.box, "clip.mov"))
	require.NoError(t, err)
	assert.Equal(t, int64(1760000000), info.ModTime().Unix())

	item, err := e.db.Reader.GetInboxItem(ctx, res.ItemID)
	require.NoError(t, err)
	assert.Equal(t, "device-a", item.AgentID.String)
	assert.Equal(t, "agent", item.OriginKind)

	node := e.archiveNode(t, "kept.mov", "film bytes", "ACTIVE")
	require.NoError(t, inbox.NewPoller(e.db, e.guard, nil).Poll(ctx))

	assert.Empty(t, e.files(t))
	items := e.list(t, inboxKeyA)
	require.Len(t, items, 1)
	assert.Equal(t, res.ItemID, items[0].ItemID)
	assert.Equal(t, "FILED", items[0].State)
	assert.Equal(t, node, items[0].NodeUUID)

	again := e.upload(t, inboxKeyA, "clip.mov", "film bytes", http.StatusOK)
	assert.Equal(t, "DEDUPLICATED", again.Status)
	assert.Equal(t, res.ItemID, again.ItemID)
	assert.Equal(t, "FILED", again.State)
	assert.Equal(t, node, again.NodeUUID)
	assert.Empty(t, e.files(t))
}

func TestAgentInboxSameContentTwice(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	first := e.upload(t, inboxKeyA, "a.jpg", "same", http.StatusCreated)

	again := e.upload(t, inboxKeyA, "b.jpg", "same", http.StatusOK)
	assert.Equal(t, "DEDUPLICATED", again.Status)
	assert.Equal(t, first.ItemID, again.ItemID)

	// Without the claimed hash the body is read, and the answer is the same.
	rec := e.post(inboxKeyA, "c.jpg", bytes.NewReader([]byte("same")))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "true", rec.Header().Get("X-Dedup"))
	assert.Equal(t, []string{"a.jpg"}, e.files(t))

	// A removed file is no longer a reason to drop the content.
	require.NoError(t, os.Remove(filepath.Join(e.box, "a.jpg")))
	e.upload(t, inboxKeyA, "a.jpg", "same", http.StatusCreated)
}

func TestAgentInboxDeduplicatesOntoLibraryNodes(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	live := e.archiveNode(t, "live.jpg", "live bytes", "ACTIVE")
	res := e.upload(t, inboxKeyA, "x.jpg", "live bytes", http.StatusOK)
	assert.Equal(t, live, res.NodeUUID)
	assert.Equal(t, "FILED", res.State)

	trashed := e.archiveNode(t, "trashed.jpg", "trashed bytes", "TRASHED")
	res = e.upload(t, inboxKeyA, "y.jpg", "trashed bytes", http.StatusOK)
	assert.Equal(t, trashed, res.NodeUUID)
	assert.Equal(t, "TRASHED", res.LifecycleState)
	assert.Empty(t, e.files(t))

	// A row whose file is gone proves nothing: the bytes are taken.
	e.archiveNode(t, "lost.jpg", "lost bytes", "ACTIVE")
	require.NoError(t, os.Remove(filepath.Join(e.archive, "lost.jpg")))
	rec := e.post(inboxKeyA, "z.jpg", bytes.NewReader([]byte("lost bytes")))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

func TestAgentInboxTwoDevicesSameName(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	ctx := context.Background()
	a := e.upload(t, inboxKeyA, "IMG_1.jpg", "from a", http.StatusCreated)
	b := e.upload(t, inboxKeyB, "IMG_1.jpg", "from b", http.StatusCreated)
	require.NotEqual(t, a.ItemID, b.ItemID)
	e.upload(t, inboxKeyA, "cut.mov.dam.json", "{}", http.StatusCreated)
	e.upload(t, inboxKeyB, "cut.mov.dam.json", "{ }", http.StatusCreated)
	assert.ElementsMatch(t, []string{"IMG_1.jpg", "IMG_1_1.jpg", "cut.mov.dam.json", "cut_1.mov.dam.json"}, e.files(t))
	first, err := os.ReadFile(filepath.Join(e.box, "IMG_1.jpg"))
	require.NoError(t, err)
	assert.Equal(t, "from a", string(first))

	// Each keeps the original name and sees only its own items.
	for key, id := range map[string]int64{inboxKeyA: a.ItemID, inboxKeyB: b.ItemID} {
		items := e.list(t, key)
		require.Len(t, items, 2)
		assert.Equal(t, id, items[1].ItemID)
		assert.Equal(t, "IMG_1.jpg", items[1].FileName)
	}

	// The poller takes all four and leaves the device on each.
	require.NoError(t, inbox.NewPoller(e.db, e.guard, nil).Poll(ctx))
	for _, item := range e.list(t, inboxKeyB) {
		assert.Equal(t, "HELD", item.State)
		assert.Equal(t, "no_match", item.Reason)
	}
}

func TestAgentInboxSameContentFromTwoDevices(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	a := e.upload(t, inboxKeyA, "a.jpg", "shared", http.StatusCreated)

	b := e.upload(t, inboxKeyB, "b.jpg", "shared", http.StatusOK)
	assert.Equal(t, "DEDUPLICATED", b.Status)
	assert.Equal(t, a.ItemID, b.ItemID)
	assert.Equal(t, a.State, b.State)
	assert.Equal(t, []string{"a.jpg"}, e.files(t))
	assert.Empty(t, e.list(t, inboxKeyB))
	assert.Len(t, e.list(t, inboxKeyA), 1)
}

func TestAgentInboxPhoneOrigin(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	ctx := context.Background()
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{AgentID: "device-a", Kind: "PHONE"})
	}))

	res := e.upload(t, inboxKeyA, "a.jpg", "from phone", http.StatusCreated)
	item, err := e.db.Reader.GetInboxItem(ctx, res.ItemID)
	require.NoError(t, err)
	assert.Equal(t, "mobile", item.OriginKind)
}

func TestAgentInboxRefusals(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	for _, name := range []string{
		"", "../escape.jpg", "sub/a.jpg", `sub\a.jpg`, "..", ".hidden.jpg", "~draft.jpg", "a.part", "a.tmp",
		string(bytes.Repeat([]byte("a"), maxInboxNameBytes+1)),
	} {
		rec := e.post(inboxKeyA, name, bytes.NewReader([]byte("x")))
		requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)
	}
	requireAgentProblem(t, e.post(inboxKeyA, "Thumbs.db", bytes.NewReader([]byte("x"))),
		http.StatusUnprocessableEntity, apierr.CodeSkippedFile)
	requireAgentProblem(t, e.post(inboxKeyA, "a.jpg", bytes.NewReader([]byte("x")), "X-File-Mtime", "soon"),
		http.StatusBadRequest, apierr.CodeValidationFailed)
	requireAgentProblem(t, e.post(inboxKeyA, "a.jpg", bytes.NewReader([]byte("x")), "X-Blake3-Hash", inboxHash("y")),
		http.StatusBadRequest, apierr.CodeChecksumMismatch)
	requireAgentProblem(t, e.post("wrong-key", "a.jpg", bytes.NewReader([]byte("x"))),
		http.StatusUnauthorized, apierr.CodeAuthInvalidKey)
	assert.Empty(t, e.files(t))

	// A symlink waiting under the name is neither followed nor replaced.
	outside := filepath.Join(t.TempDir(), "outside.jpg")
	require.NoError(t, os.Symlink(outside, filepath.Join(e.box, "a.jpg")))
	e.upload(t, inboxKeyA, "a.jpg", "x", http.StatusCreated)
	assert.ElementsMatch(t, []string{"a.jpg", "a_1.jpg"}, e.files(t))
	assert.NoFileExists(t, outside)
}

func TestAgentInboxInterruptedUpload(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	ctx := context.Background()
	var midway []string
	body := io.MultiReader(
		bytes.NewReader([]byte("half")),
		readerFunc(func([]byte) (int, error) { midway = e.files(t); return 0, io.EOF }),
		iotest.ErrReader(errors.New("connection lost")),
	)
	rec := e.post(inboxKeyA, "a.jpg", body)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	require.Len(t, midway, 1)
	assert.True(t, inbox.SkipName(midway[0]), "the poller must ignore %q", midway[0])
	assert.Empty(t, e.files(t))
	require.NoError(t, inbox.NewPoller(e.db, e.guard, nil).Poll(ctx))
	assert.Empty(t, e.list(t, inboxKeyA))
}

func TestAgentInboxOverwrittenFileLosesItsDevice(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, true)
	ctx := context.Background()
	res := e.upload(t, inboxKeyA, "a.mov", "from the device", http.StatusCreated)
	require.NoError(t, os.WriteFile(filepath.Join(e.box, "a.mov"), []byte("written over the share"), 0o644))
	require.NoError(t, inbox.NewPoller(e.db, e.guard, nil).Poll(ctx))

	assert.Empty(t, e.list(t, inboxKeyA))
	item, err := e.db.Reader.GetInboxItem(ctx, res.ItemID)
	require.NoError(t, err)
	assert.Equal(t, "share", item.OriginKind)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }

func TestAgentInboxPlacementWithoutHardlinks(t *testing.T) {
	t.Parallel()
	for _, renameOK := range []bool{true, false} {
		t.Run(strconv.FormatBool(renameOK), func(t *testing.T) {
			e := newInboxEnv(t, true)
			e.srv.linkUploadFile = func(string, string) error { return syscall.EPERM }
			if !renameOK {
				e.srv.renameNoReplace = func(string, string) error { return syscall.EINVAL }
			}
			e.upload(t, inboxKeyA, "a.jpg", "one", http.StatusCreated)
			e.upload(t, inboxKeyA, "a.jpg", "two", http.StatusCreated)
			assert.ElementsMatch(t, []string{"a.jpg", "a_1.jpg"}, e.files(t))
		})
	}
}

func TestAgentInboxNotConfigured(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t, false)
	requireAgentProblem(t, e.post(inboxKeyA, "a.jpg", bytes.NewReader([]byte("x"))),
		http.StatusConflict, apierr.CodeInboxNotConfigured)
	assert.Empty(t, e.files(t))

	gone := newInboxEnv(t, true)
	require.NoError(t, os.Remove(gone.box))
	requireAgentProblem(t, gone.post(inboxKeyA, "a.jpg", bytes.NewReader([]byte("x"))),
		http.StatusConflict, apierr.CodeInboxNotConfigured)

	for _, c := range []struct {
		env  *inboxEnv
		want bool
	}{{e, false}, {newInboxEnv(t, true), true}} {
		rec := agentRequest(t, c.env.h, http.MethodPost, "/api/v1/agent/handshake", inboxKeyA,
			map[string]any{"agentId": "device-a"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Equal(t, c.want, out["inboxConfigured"])
	}
}
