package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

func newLUTTestServer(t *testing.T) (*Server, *db.DB, *thumbs.Cache, *audit.Service) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "lut-test.db")
	database, err := db.Open(context.Background(), dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	usersSvc := attributionusers.NewService(database)
	_, err = usersSvc.EnsureSystemUser(context.Background())
	require.NoError(t, err)
	auditSvc := audit.NewService(database, usersSvc)

	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	cache.SetLUTDir(filepath.Join(t.TempDir(), "luts"))

	cfg := &config.Config{
		Auth:  config.Auth{Mode: "forward"},
		Authz: config.Authz{Groups: []string{"dam-admins"}},
	}
	srv := New(Deps{
		DB:             database,
		Config:         cfg,
		Hub:            sse.New(),
		Version:        "test",
		ThumbCache:     cache,
		Attribution:    usersSvc,
		Audit:          auditSvc,
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})
	return srv, database, cache, auditSvc
}

func makeLUTMultipart(t *testing.T, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	return &buf, mw.FormDataContentType()
}

func validTestCube() []byte {
	return []byte("LUT_3D_SIZE 2\n" +
		"0.0 0.0 0.0\n" +
		"1.0 0.0 0.0\n" +
		"0.0 1.0 0.0\n" +
		"1.0 1.0 0.0\n" +
		"0.0 0.0 1.0\n" +
		"1.0 0.0 1.0\n" +
		"0.0 1.0 1.0\n" +
		"1.0 1.0 1.0\n")
}

func withForwardHeaders(req *http.Request, user, groups string) *http.Request {
	req.Header.Set("X-Authentik-Username", user)
	req.Header.Set("X-Authentik-UID", user+"-uid")
	if groups != "" {
		req.Header.Set("X-Authentik-Groups", groups)
	}
	return req
}

func TestSettingsLUTHandlers(t *testing.T) {
	srv, _, cache, auditSvc := newLUTTestServer(t)
	h := srv.Handler()
	ctx := context.Background()

	t.Run("non-admin gets 403 on GET, PUT and DELETE", func(t *testing.T) {
		getReq := withForwardHeaders(httptest.NewRequest(http.MethodGet, "/api/v1/settings/luts", nil), "viewer", "dam-viewers")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, getReq)
		assert.Equal(t, http.StatusForbidden, rr.Code)

		body, ct := makeLUTMultipart(t, "dlog_m.cube", validTestCube())
		putReq := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "viewer", "dam-viewers")
		putReq.Header.Set("Content-Type", ct)
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, putReq)
		assert.Equal(t, http.StatusForbidden, rr.Code)

		delReq := withForwardHeaders(httptest.NewRequest(http.MethodDelete, "/api/v1/settings/luts/dlog_m", nil), "viewer", "dam-viewers")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, delReq)
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})

	t.Run("invalid, wrong-size and oversized LUTs get 422", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{"malformed", []byte("not a cube file")},
			{"wrong row count", []byte("LUT_3D_SIZE 2\n0 0 0\n")},
			{"size too large", []byte("LUT_3D_SIZE 66\n")},
			{"oversized", bytes.Repeat([]byte("a"), thumbs.MaxLUTBytes+1)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body, ct := makeLUTMultipart(t, "bad.cube", tc.data)
				req := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
				req.Header.Set("Content-Type", ct)
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, req)
				assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
			})
		}
	})

	t.Run("valid upload stores file, audits, lists and deletes", func(t *testing.T) {
		cube := validTestCube()
		body, ct := makeLUTMultipart(t, "DJI_DLogM.cube", cube)
		putReq := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
		putReq.Header.Set("Content-Type", ct)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, putReq)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		var uploaded LUTEntry
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &uploaded))
		assert.True(t, uploaded.Configured)
		assert.Equal(t, "dlog_m.cube", uploaded.FileName)
		assert.Equal(t, int64(len(cube)), uploaded.SizeBytes)

		saved, err := os.ReadFile(filepath.Join(cache.LUTDir(), "dlog_m.cube"))
		require.NoError(t, err)
		assert.Equal(t, cube, saved)

		// GET lists it as configured.
		getReq := withForwardHeaders(httptest.NewRequest(http.MethodGet, "/api/v1/settings/luts", nil), "admin", "dam-admins")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, getReq)
		require.Equal(t, http.StatusOK, rr.Code)
		var list struct {
			LUTs []LUTEntry `json:"luts"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
		require.Len(t, list.LUTs, 1)
		assert.True(t, list.LUTs[0].Configured)

		// Audit recorded upload.
		rows, _, err := auditSvc.ListActivity(ctx, audit.Filter{Event: audit.EventLUTUploaded}, 10, 0)
		require.NoError(t, err)
		assert.Len(t, rows, 1)

		// DELETE removes file and audits.
		delReq := withForwardHeaders(httptest.NewRequest(http.MethodDelete, "/api/v1/settings/luts/dlog_m", nil), "admin", "dam-admins")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, delReq)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		_, err = os.Stat(filepath.Join(cache.LUTDir(), "dlog_m.cube"))
		assert.True(t, os.IsNotExist(err))

		delRows, _, err := auditSvc.ListActivity(ctx, audit.Filter{Event: audit.EventLUTRemoved}, 10, 0)
		require.NoError(t, err)
		assert.Len(t, delRows, 1)
	})
}

func TestSettingsLUTUploadRequeuesOnlyDLogM(t *testing.T) {
	srv, database, _, _ := newLUTTestServer(t)
	h := srv.Handler()
	ctx := context.Background()

	var dlogID, dlogNoClipID, normalID, hlgID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "master", RootPath: "/media", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		insertNode := func(uuid, name, clipState, profile string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID,
				FilePath: "/media/" + name, FileName: name, FileExt: "mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			if err := q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{
				ID: n.ID, ThumbState: "READY", ThumbVersion: thumbs.GenerationVersion,
			}); err != nil {
				return 0, err
			}
			if clipState != "NONE" {
				if _, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
					ID: n.ID, FromState: "NONE", State: clipState, Version: thumbs.PreviewClipVersion,
				}); err != nil {
					return 0, err
				}
			}
			if profile != "" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: profile,
				}); err != nil {
					return 0, err
				}
			}
			return n.ID, nil
		}
		if dlogID, err = insertNode("0198abcd-0000-7000-8000-000000000001", "dlog.mp4", "READY", probe.ColorProfileDLogM); err != nil {
			return err
		}
		if dlogNoClipID, err = insertNode("0198abcd-0000-7000-8000-000000000002", "dlog_noclip.mp4", "NONE", probe.ColorProfileDLogM); err != nil {
			return err
		}
		if normalID, err = insertNode("0198abcd-0000-7000-8000-000000000003", "normal.mp4", "READY", probe.ColorProfileNormal); err != nil {
			return err
		}
		if hlgID, err = insertNode("0198abcd-0000-7000-8000-000000000004", "hlg.mp4", "READY", probe.ColorProfileHLG); err != nil {
			return err
		}
		return nil
	}))

	body, ct := makeLUTMultipart(t, "dlog_m.cube", validTestCube())
	putReq := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
	putReq.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, putReq)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	checkNode := func(id int64, wantThumb, wantClip string) {
		t.Helper()
		n, err := database.Reader.GetMediaNodeByID(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, wantThumb, n.ThumbState, "node %d thumb_state", id)
		assert.Equal(t, wantClip, n.PreviewClipState, "node %d preview_clip_state", id)
	}
	checkNode(dlogID, "PENDING", "PENDING")
	checkNode(dlogNoClipID, "PENDING", "NONE")
	checkNode(normalID, "READY", "READY")
	checkNode(hlgID, "READY", "READY")
}

func TestSettingsLUTHandlerRollsBackDiskOnDBError(t *testing.T) {
	t.Run("fresh upload failure removes staged file", func(t *testing.T) {
		srv, database, cache, _ := newLUTTestServer(t)
		h := srv.Handler()
		require.NoError(t, database.Close())

		body, ct := makeLUTMultipart(t, "dlog_m.cube", validTestCube())
		putReq := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
		putReq.Header.Set("Content-Type", ct)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, putReq)
		assert.Equal(t, http.StatusInternalServerError, rr.Code)

		_, err := os.Stat(filepath.Join(cache.LUTDir(), "dlog_m.cube"))
		assert.True(t, os.IsNotExist(err), "expected no LUT file after failed fresh upload")
	})

	t.Run("replace and delete failures restore previous file", func(t *testing.T) {
		srv, database, cache, _ := newLUTTestServer(t)
		h := srv.Handler()

		initial := validTestCube()
		body, ct := makeLUTMultipart(t, "initial.cube", initial)
		putReq := withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
		putReq.Header.Set("Content-Type", ct)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, putReq)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		// Close DB so requeueLUTProfileAndAudit fails on subsequent PUT/DELETE.
		require.NoError(t, database.Close())

		replacement := append([]byte("# replacement\n"), initial...)
		body, ct = makeLUTMultipart(t, "replacement.cube", replacement)
		putReq = withForwardHeaders(httptest.NewRequest(http.MethodPut, "/api/v1/settings/luts/dlog_m", body), "admin", "dam-admins")
		putReq.Header.Set("Content-Type", ct)
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, putReq)
		assert.Equal(t, http.StatusInternalServerError, rr.Code)

		saved, err := os.ReadFile(filepath.Join(cache.LUTDir(), "dlog_m.cube"))
		require.NoError(t, err)
		assert.Equal(t, initial, saved)

		delReq := withForwardHeaders(httptest.NewRequest(http.MethodDelete, "/api/v1/settings/luts/dlog_m", nil), "admin", "dam-admins")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, delReq)
		assert.Equal(t, http.StatusInternalServerError, rr.Code)

		saved, err = os.ReadFile(filepath.Join(cache.LUTDir(), "dlog_m.cube"))
		require.NoError(t, err)
		assert.Equal(t, initial, saved)
	})
}
