package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

type frameUpload struct {
	name, sourceFolder, content string
	captured                    time.Time
}

// setupFrameUploadServer is setupTUSUploadServer with no probe tools. The
// frames are not real media and every upload states its camera and capture
// time, so exiftool would only add a process per step.
func setupFrameUploadServer(t *testing.T) (*Server, *sqlcgen.StorageLocation, string) {
	t.Helper()
	srv, loc, archiveDir := setupTUSUploadServer(t)
	srv.prober = &probe.Prober{}
	return srv, loc, archiveDir
}

// frameUploaders sends one frame through each real upload route and returns
// the location-relative path it was stored at.
var frameUploaders = map[string]func(t *testing.T, h http.Handler, f frameUpload) string{
	"multipart": func(t *testing.T, h http.Handler, f frameUpload) string {
		t.Helper()
		fields := map[string]string{
			"overrideCameraModel": "DJI-Pocket-3",
			"overrideCapturedAt":  strconv.FormatInt(f.captured.Unix(), 10),
		}
		if f.sourceFolder != "" {
			fields["sourceFolder"] = f.sourceFolder
		}
		req, _ := createMultipartUploadRequest(t, f.name, []byte(f.content), fields)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp WebUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.RelativePath
	},
	"tus": func(t *testing.T, h http.Handler, f frameUpload) string {
		t.Helper()
		ts := httptest.NewServer(h)
		defer ts.Close()
		location := tusCreateUpload(t, ts.URL+tusBrowserBasePath, "alice", int64(len(f.content)), tusMeta(
			"filename", f.name, "cameraModel", "DJI-Pocket-3",
			"capturedAt", strconv.FormatInt(f.captured.Unix(), 10), "sourceFolder", f.sourceFolder))
		resp := tusPatch(t, location, "alice", 0, []byte(f.content))
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusNoContent, resp.StatusCode, "%s", body)
		return resp.Header.Get("X-Relative-Path")
	},
	"agent": func(t *testing.T, h http.Handler, f frameUpload) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader([]byte(f.content)))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", f.name)
		req.Header.Set("X-Camera-Model", "DJI-Pocket-3")
		req.Header.Set("X-Capture-Timestamp", strconv.FormatInt(f.captured.Unix(), 10))
		req.Header.Set("X-Source-Folder", f.sourceFolder)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.RelativePath
	},
}

func TestUploadFrameSetFolders(t *testing.T) {
	t.Parallel()
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC)
	september := august.Add(4 * time.Second)

	for route, upload := range frameUploaders {
		t.Run(route, func(t *testing.T) {
			var srv *Server
			var loc *sqlcgen.StorageLocation
			srv, loc, _ = setupFrameUploadServer(t)
			require.NotNil(t, loc)
			handler := srv.Handler()

			const first = "2026/2026-08-31_DJI-Pocket-3/timelapse_DJI-Pocket-3_001_0189"
			const second = "2026/2026-08-31_DJI-Pocket-3/timelapse_DJI-Pocket-3_001_0190"

			// Two sets with the same frame name stay apart, unrenamed.
			assert.Equal(t, first+"/TIMELAPSE_0001.JPG",
				upload(t, handler, frameUpload{"TIMELAPSE_0001.JPG", "001_0189", "a", august}))
			assert.Equal(t, second+"/TIMELAPSE_0001.JPG",
				upload(t, handler, frameUpload{"TIMELAPSE_0001.JPG", "001_0190", "b", august}))

			// A frame past midnight and the month end joins its set.
			assert.Equal(t, first+"/TIMELAPSE_0002.JPG",
				upload(t, handler, frameUpload{"TIMELAPSE_0002.JPG", "001_0189", "c", september}))

			// A set with nothing placed yet is filed by its own date.
			assert.Equal(t, "2026/2026-09-01_DJI-Pocket-3/panorama_DJI-Pocket-3_001_0023/PANO_0001.JPG",
				upload(t, handler, frameUpload{"PANO_0001.JPG", "001_0023", "d", september}))

			// An invalid source folder is ignored.
			for i, bad := range []string{"DJI_001", "../001_0189", "001_0189/x"} {
				got := upload(t, handler, frameUpload{"TIMELAPSE_0009.JPG", bad, "bad" + strconv.Itoa(i), september})
				assert.Equal(t, "2026/2026-09-01_DJI-Pocket-3", path.Dir(got), bad)
			}
		})
	}
}

func TestUploadFrameSetMediaTypeToken(t *testing.T) {
	t.Parallel()
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC)
	september := august.Add(4 * time.Second)
	for route, upload := range frameUploaders {
		t.Run(route, func(t *testing.T) {
			srv, _, _ := setupFrameUploadServer(t)
			srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
				Ingest: config.Ingest{NamingTemplate: "{media_type}/{yyyy}/{mm}/{original_name}"},
			}}
			handler := srv.Handler()
			assert.Equal(t, "timelapse/2026/08/DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
				upload(t, handler, frameUpload{"TIMELAPSE_0001.JPG", "001_0189", "frame", august}))
			assert.Equal(t, "timelapse/2026/08/DJI-Pocket-3_001_0189/TIMELAPSE_0002.JPG",
				upload(t, handler, frameUpload{"TIMELAPSE_0002.JPG", "001_0189", "frame2", september}))
			assert.Equal(t, "photo/2026/08/DJI_0001.JPG",
				upload(t, handler, frameUpload{"DJI_0001.JPG", "DJI_001", "photo", august}))
		})
	}
}

// Two first frames of one new set, either side of a month boundary, must not
// pick two directories. Several rounds give the race a chance to happen.
func TestUploadFrameSetConcurrentFirstFrames(t *testing.T) {
	t.Parallel()
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC)
	srv, _, _ := setupFrameUploadServer(t)
	handler := srv.Handler()

	for round := range 5 {
		folder := "001_020" + strconv.Itoa(round)
		var recs [2]*httptest.ResponseRecorder
		var reqs [2]*http.Request
		for i, at := range []time.Time{august, august.Add(4 * time.Second)} {
			name := "TIMELAPSE_000" + strconv.Itoa(i+1) + ".JPG"
			reqs[i], _ = createMultipartUploadRequest(t, name, []byte(folder+name), map[string]string{
				"overrideCameraModel": "DJI-Pocket-3",
				"overrideCapturedAt":  strconv.FormatInt(at.Unix(), 10),
				"sourceFolder":        folder,
			})
			recs[i] = httptest.NewRecorder()
		}

		var wg sync.WaitGroup
		for i := range reqs {
			wg.Go(func() { handler.ServeHTTP(recs[i], reqs[i]) })
		}
		wg.Wait()

		var dirs [2]string
		for i, rec := range recs {
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			var resp WebUploadResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			dirs[i] = path.Dir(resp.RelativePath)
		}
		assert.Equal(t, dirs[0], dirs[1], folder)
	}
}

// A sidecar named like a frame is both a companion and a frame. It probes the
// process-wide FileRewriteLock, so it stays serial: parallel uploads would hold
// the read side.
func TestUploadFrameSetSidecars(t *testing.T) {
	at := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	upload := frameUploaders["agent"]
	srv, _, _ := setupFrameUploadServer(t)
	handler := srv.Handler()
	const base = "2026/2026-08-31_DJI-Pocket-3/timelapse_DJI-Pocket-3_001_"
	lockIsFree := func() {
		t.Helper()
		require.True(t, pipeline.FileRewriteLock.TryLock(), "FileRewriteLock still read-held after upload")
		pipeline.FileRewriteLock.Unlock()
	}

	// Before any master: filed as a frame of its set.
	assert.Equal(t, base+"0189/TIMELAPSE_0001.xmp",
		upload(t, handler, frameUpload{"TIMELAPSE_0001.xmp", "001_0189", "early", at}))
	lockIsFree()

	// After two sets with the same frame name: follows its own set's master,
	// not the newest one.
	upload(t, handler, frameUpload{"TIMELAPSE_0002.DNG", "001_0189", "first", at})
	upload(t, handler, frameUpload{"TIMELAPSE_0002.DNG", "001_0190", "second", at})
	assert.Equal(t, base+"0189/TIMELAPSE_0002.xmp",
		upload(t, handler, frameUpload{"TIMELAPSE_0002.xmp", "001_0189", "sidecar", at}))
	assert.Equal(t, base+"0189/TIMELAPSE_0002.DNG.xmp",
		upload(t, handler, frameUpload{"TIMELAPSE_0002.DNG.xmp", "001_0189", "long sidecar", at}))
	lockIsFree()
}
