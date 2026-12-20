package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func lutRequest(t *testing.T, h http.Handler, method, url string, cube []byte) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if cube != nil {
		body, ct := makeLUTMultipart(t, "my.cube", cube)
		req = httptest.NewRequest(method, url, body)
		req.Header.Set("Content-Type", ct)
	} else {
		req = httptest.NewRequest(method, url, nil)
	}
	req = withForwardHeaders(req, "admin", "dam-admins")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSettingsLUTPerCamera(t *testing.T) {
	t.Parallel()
	srv, database, cache, auditSvc := newLUTTestServer(t)
	h := srv.Handler()
	ctx := context.Background()
	const pocket3, action4 = "Osmo Pocket 3", "Osmo Action 4"

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "master", RootPath: "/media", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		for i, c := range []struct{ key, cam string }{{"p3", pocket3}, {"p3b", pocket3}, {"a4", action4}} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "0198abcd-0000-7000-8000-00000000010" + string(rune('0'+i)), StorageLocationID: loc.ID,
				FilePath: "/media/" + c.key + ".mp4", FileName: c.key + ".mp4", FileExt: "mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
				CameraModel: sql.NullString{String: c.cam, Valid: true},
			})
			if err != nil {
				return err
			}
			ids[c.key] = n.ID
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: n.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: probe.ColorProfileDLogM,
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	markReady := func() {
		t.Helper()
		_, err := database.ExecInTx(ctx, "UPDATE media_nodes SET thumb_state = 'READY', preview_clip_state = 'READY'")
		require.NoError(t, err)
	}
	state := func(key string) string {
		t.Helper()
		n, err := database.Reader.GetMediaNodeByID(ctx, ids[key])
		require.NoError(t, err)
		return n.ThumbState + "/" + n.PreviewClipState
	}
	markReady()

	// A camera LUT requeues only that camera's nodes.
	rr := lutRequest(t, h, http.MethodPut, "/api/v1/settings/luts/dlog_m?camera="+url.QueryEscape(pocket3), validTestCube())
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var up LUTEntry
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &up))
	assert.Equal(t, pocket3, up.Camera)
	assert.Equal(t, "my.cube", up.FileName)
	assert.Equal(t, "PENDING/PENDING", state("p3"))
	assert.Equal(t, "PENDING/PENDING", state("p3b"))
	assert.Equal(t, "READY/READY", state("a4"))
	markReady()

	// The default now requeues only cameras without a LUT of their own.
	rr = lutRequest(t, h, http.MethodPut, "/api/v1/settings/luts/dlog_m", validTestCube())
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "READY/READY", state("p3"))
	assert.Equal(t, "PENDING/PENDING", state("a4"))
	markReady()

	// GET lists the default, the camera LUT and the cameras with counts.
	rr = lutRequest(t, h, http.MethodGet, "/api/v1/settings/luts", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var list struct {
		LUTs    []LUTEntry          `json:"luts"`
		Footage []LUTProfileFootage `json:"footage"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.LUTs, 2)
	assert.Equal(t, "", list.LUTs[0].Camera)
	assert.True(t, list.LUTs[0].Configured)
	assert.Equal(t, pocket3, list.LUTs[1].Camera)
	require.Len(t, list.Footage, 1)
	assert.Equal(t, []LUTFootageCamera{
		{Camera: action4, Count: 1, Configured: false},
		{Camera: pocket3, Count: 2, Configured: true},
	}, list.Footage[0].Cameras)

	// Deleting the camera LUT requeues that camera's nodes only.
	rr = lutRequest(t, h, http.MethodDelete, "/api/v1/settings/luts/dlog_m?camera="+url.QueryEscape(pocket3), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "PENDING/PENDING", state("p3"))
	assert.Equal(t, "READY/READY", state("a4"))
	left, _ := os.ReadDir(filepath.Join(cache.LUTDir(), "dlog_m"))
	assert.Empty(t, left, "the camera LUT file is gone, the default stays")
	assert.FileExists(t, filepath.Join(cache.LUTDir(), "dlog_m.cube"))
	rr = lutRequest(t, h, http.MethodDelete, "/api/v1/settings/luts/dlog_m?camera="+url.QueryEscape(pocket3), nil)
	assert.Equal(t, http.StatusNotFound, rr.Code)

	rows, _, err := auditSvc.ListActivity(ctx, audit.Filter{Event: audit.EventLUTRemoved}, 10, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].DetailsJSON, pocket3)

	// A camera LUT whose camera has no footage left is still listed, count 0.
	_, err = database.ExecInTx(ctx, "UPDATE media_nodes SET lifecycle_state = 'TRASHED' WHERE camera_model = ?", action4)
	require.NoError(t, err)
	rr = lutRequest(t, h, http.MethodPut, "/api/v1/settings/luts/dlog_m?camera="+url.QueryEscape(action4), validTestCube())
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = lutRequest(t, h, http.MethodGet, "/api/v1/settings/luts", nil)
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	assert.Contains(t, list.Footage[0].Cameras, LUTFootageCamera{Camera: action4, Count: 0, Configured: true})
}

func TestSettingsLUTCameraRejectsInvalid(t *testing.T) {
	t.Parallel()
	srv, _, cache, _ := newLUTTestServer(t)
	h := srv.Handler()

	rr := lutRequest(t, h, http.MethodPut, "/api/v1/settings/luts/dlog_m?camera=Cam", []byte("garbage"))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
	entries, _ := os.ReadDir(filepath.Join(cache.LUTDir(), "dlog_m"))
	assert.Empty(t, entries, "an invalid .cube must leave no file behind")

	for _, cam := range []string{"%20%20", "a%0Ab", strings.Repeat("x", 129)} {
		rr = lutRequest(t, h, http.MethodPut, "/api/v1/settings/luts/dlog_m?camera="+cam, validTestCube())
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, cam)
		rr = lutRequest(t, h, http.MethodDelete, "/api/v1/settings/luts/dlog_m?camera="+cam, nil)
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, cam)
	}
	entries, _ = os.ReadDir(filepath.Join(cache.LUTDir(), "dlog_m"))
	assert.Empty(t, entries)
}
