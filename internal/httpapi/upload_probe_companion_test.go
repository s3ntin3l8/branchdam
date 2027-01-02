package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/repath"
)

// installUploadExiftoolDouble installs a test double for exiftool on PATH
// before probe.New() resolves it. The double reads TAG=VALUE lines from the
// probed file (including .part staging files) and emits a single JSON row.
// If the file contains "FAIL_PROBE=1", the double exits with status 1.
func installUploadExiftoolDouble(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	script := `#!/bin/sh
path=""
seen=0
for arg in "$@"; do
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ -z "$path" ] || [ ! -f "$path" ]; then
  exit 1
fi
tags=""
while IFS= read -r line; do
  case "$line" in
    FAIL_PROBE=1)
      exit 1
      ;;
    *:*=*)
      name="${line%%=*}"
      value="${line#*=}"
      escaped=$(printf '%s' "$value" | sed 's/\\/\\\\/g; s/"/\\"/g')
      tags="${tags},\"${name}\":\"${escaped}\""
      ;;
  esac
done < "$path"
printf '[{"SourceFile":"%s"%s}]\n' "$path" "$tags"
`
	binPath := filepath.Join(binDir, "exiftool")
	require.NoError(t, os.WriteFile(binPath, []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func assertNoPartFiles(t *testing.T, root string) {
	t.Helper()
	var partFiles []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".part") {
			partFiles = append(partFiles, p)
		}
		return nil
	}))
	assert.Empty(t, partFiles, "no .part staging files may remain in %s", root)
}

func TestAgentUpload_ProbesQuickTimeEncoderAndDateBeforePathing(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New().WithGuard(srv.guard)
	srv.engine = graph.NewEngine(srv.db, slog.New(slog.DiscardHandler), graph.FilenameStemResolver{Guard: srv.guard})

	videoPayload := []byte("QuickTime:Encoder=DJI NEO2\nQuickTime:CreateDate=2026:08:15 12:34:56\n")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(videoPayload))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "DJI_0001.MP4")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var videoResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &videoResp))
	assert.Equal(t, "2026/2026-08-15_Neo 2/DJI_0001.MP4", videoResp.RelativePath)

	// Upload the matching .SRT without camera model or timestamp: it must land
	// in the same directory as its master and gain a PROXY_OF edge.
	srtPayload := []byte("1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.335120] [longitude: -81.655480]\n")
	srtReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(srtPayload))
	srtReq.Header.Set("X-API-Key", routeTestAgentKey)
	srtReq.Header.Set("X-Filename", "DJI_0001.SRT")
	srtRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(srtRec, srtReq)
	require.Equal(t, http.StatusCreated, srtRec.Code, srtRec.Body.String())

	var srtResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(srtRec.Body.Bytes(), &srtResp))
	assert.Equal(t, "2026/2026-08-15_Neo 2/DJI_0001.SRT", srtResp.RelativePath)

	// Upload the matching .LRF proxy even with a different client camera model:
	// companion placement must still keep it in the master's directory.
	lrfPayload := []byte("lrf-proxy-bytes\n")
	lrfReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(lrfPayload))
	lrfReq.Header.Set("X-API-Key", routeTestAgentKey)
	lrfReq.Header.Set("X-Filename", "DJI_0001.LRF")
	lrfReq.Header.Set("X-Camera-Model", "SomeOtherCam")
	lrfRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(lrfRec, lrfReq)
	require.Equal(t, http.StatusCreated, lrfRec.Code, lrfRec.Body.String())

	var lrfResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(lrfRec.Body.Bytes(), &lrfResp))
	assert.Equal(t, "2026/2026-08-15_Neo 2/DJI_0001.LRF", lrfResp.RelativePath)

	ctx := context.Background()
	videoNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, videoResp.NodeUUID)
	require.NoError(t, err)
	srtNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, srtResp.NodeUUID)
	require.NoError(t, err)

	edges, err := srv.db.Reader.ListEdgesForNodes(ctx, "["+strconv.FormatInt(videoNode.ID, 10)+","+strconv.FormatInt(srtNode.ID, 10)+"]")
	require.NoError(t, err)
	var foundProxyEdge bool
	for _, e := range edges {
		if e.SourceNodeID == videoNode.ID && e.TargetNodeID == srtNode.ID && e.RelationshipType == "PROXY_OF" {
			foundProxyEdge = true
		}
	}
	assert.True(t, foundProxyEdge, "expected PROXY_OF edge from master video to .SRT companion, got %+v", edges)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_CameraMakeTemplateAndCompanion(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New().WithGuard(srv.guard)
	srv.engine = graph.NewEngine(srv.db, slog.New(slog.DiscardHandler), graph.FilenameStemResolver{Guard: srv.guard})
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: "{yyyy}/{camera_make}/{camera_model}/{original_name}"},
	}}

	// 1. Even when X-Camera-Model and X-Captured-At are sent, {camera_make}
	// triggers probe-before-path and sanitizes a hostile make.
	videoPayload := []byte("QuickTime:Make=DJI/Hostile\nQuickTime:Model=NEO2\nQuickTime:CreateDate=2026:08:15 12:34:56\n")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(videoPayload))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "DJI_0002.MP4")
	req.Header.Set("X-Camera-Model", "NEO2")
	req.Header.Set("X-Captured-At", "1786797296")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var videoResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &videoResp))
	assert.Equal(t, "2026/DJI_Hostile/NEO2/DJI_0002.MP4", videoResp.RelativePath)

	// 2. A following .SRT lands beside its video.
	srtPayload := []byte("1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.335120] [longitude: -81.655480]\n")
	srtReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(srtPayload))
	srtReq.Header.Set("X-API-Key", routeTestAgentKey)
	srtReq.Header.Set("X-Filename", "DJI_0002.SRT")
	srtRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(srtRec, srtReq)
	require.Equal(t, http.StatusCreated, srtRec.Code, srtRec.Body.String())

	var srtResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(srtRec.Body.Bytes(), &srtResp))
	assert.Equal(t, "2026/DJI_Hostile/NEO2/DJI_0002.SRT", srtResp.RelativePath)

	// 3. A file without a make lands under unknown_make.
	noMakePayload := []byte("EXIF:Model=MysteryCam\nEXIF:DateTimeOriginal=2026:08:15 12:34:56\n")
	noMakeReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(noMakePayload))
	noMakeReq.Header.Set("X-API-Key", routeTestAgentKey)
	noMakeReq.Header.Set("X-Filename", "IMG_0003.JPG")
	noMakeRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(noMakeRec, noMakeReq)
	require.Equal(t, http.StatusCreated, noMakeRec.Code, noMakeRec.Body.String())

	var noMakeResp AgentUploadResponse
	require.NoError(t, json.Unmarshal(noMakeRec.Body.Bytes(), &noMakeResp))
	assert.Equal(t, "2026/unknown_make/MysteryCam/IMG_0003.JPG", noMakeResp.RelativePath)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_AudioCompanionNaming(t *testing.T) {
	t.Parallel()
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: "{yyyy}/{camera_model}/{original_name}"},
	}}

	upload := func(filename, camera, payload string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader(payload))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", filename)
		req.Header.Set("X-Camera-Model", camera)
		req.Header.Set("X-Capture-Timestamp", "1786797296")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.FileExists(t, filepath.Join(archiveDir, resp.RelativePath))
		return resp.RelativePath
	}

	require.Equal(t, "2026/ProxyCam/slow.LRF", upload("slow.LRF", "ProxyCam", "low-res proxy"))
	require.Equal(t, "2026/Action4/slow.MP4", upload("slow.MP4", "Action4", "silent video"))
	require.Equal(t, "2026/Action4/slow.AAC", upload("slow.AAC", "Recorder", "real-time audio"))
	require.Equal(t, "2026/Recorder/notes.JPG", upload("notes.JPG", "Recorder", "still photo"))
	require.Equal(t, "2026/VoiceRecorder/notes.AAC", upload("notes.AAC", "VoiceRecorder", "voice notes"))
	require.Equal(t, "2026/VoiceRecorder/notes.AAC.xmp", upload("notes.AAC.xmp", "Editor", "audio metadata"))
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_TimeMediaTypeAndLensTemplate(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New()
	const template = "{media_type}/{lens_model}/{yyyy}-{mm}-{dd}/{hh}-{min}-{ss}/{original_name}"
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: template},
	}}

	upload := func(server *Server, filename, payload string, captureTime *time.Time) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader(payload))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", filename)
		if captureTime != nil {
			req.Header.Set("X-Camera-Model", "ClientCam")
			req.Header.Set("X-Capture-Timestamp", strconv.FormatInt(captureTime.Unix(), 10))
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.RelativePath
	}

	// Complete client metadata still leaves the lens to the staged-file probe.
	capturedAt := time.Date(2026, time.August, 15, 1, 2, 3, 0, time.UTC)
	video := "EXIF:LensModel=DJI 24mm/2.8\n"
	videoPath := upload(srv, "DJI_0004.MP4", video, &capturedAt)
	assert.Equal(t, "video/DJI 24mm_2.8/2026-08-15/01-02-03/DJI_0004.MP4", videoPath)

	// DJI footage and stills can share a stem. The newer still must not
	// take the video's flight log or low-resolution proxy.
	photo := "EXIF:Model=Alpha1\nEXIF:LensModel=FE 35mm\nEXIF:DateTimeOriginal=2026:08:16 04:05:06\nEXIF:OffsetTimeOriginal=+00:00\n"
	photoPath := upload(srv, "DJI_0004.JPG", photo, nil)
	assert.Equal(t, "photo/FE 35mm/2026-08-16/04-05-06/DJI_0004.JPG", photoPath)

	srt := "1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.335120] [longitude: -81.655480]\n"
	srtPath := upload(srv, "DJI_0004.SRT", srt, nil)
	assert.Equal(t, filepath.Join(filepath.Dir(videoPath), "DJI_0004.SRT"), srtPath)
	lrfPath := upload(srv, "DJI_0004.LRF", "low-resolution proxy", nil)
	assert.Equal(t, filepath.Join(filepath.Dir(videoPath), "DJI_0004.LRF"), lrfPath)

	// An explicit master filename wins over a newer stem-only match.
	upload(srv, "DJI_0004.JPG.MP4", "different video", &capturedAt)
	xmpPath := upload(srv, "DJI_0004.JPG.xmp", "<xmp/>", nil)
	assert.Equal(t, filepath.Join(filepath.Dir(photoPath), "DJI_0004.JPG.xmp"), xmpPath)
	for _, rel := range []string{videoPath, photoPath, srtPath, lrfPath, xmpPath} {
		assert.FileExists(t, filepath.Join(archiveDir, rel))
	}
}

func TestAgentUpload_StandaloneAudioMediaType(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New()
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: "{media_type}/{original_name}"},
	}}

	// A .aac is a companion name, but without a master it is templated too.
	for _, name := range []string{"note.wav", "DJI_0009.aac"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("audio "+name))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", name)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "audio/"+name, resp.RelativePath)
		assert.FileExists(t, filepath.Join(archiveDir, resp.RelativePath))
	}

	// A paired .aac still follows its video, not the audio directory.
	for _, name := range []string{"DJI_0010.MP4", "DJI_0010.AAC"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("paired "+name))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", name)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "video/"+name, resp.RelativePath)
		assert.FileExists(t, filepath.Join(archiveDir, resp.RelativePath))
	}
}

func TestRepathPlan_MatchesUploadNamingTemplate(t *testing.T) {
	installUploadExiftoolDouble(t)
	legacy, loc, root := setupUploadTestArchive(t)
	legacy.prober = probe.New()
	current, _, _ := setupUploadTestArchive(t)
	current.prober = probe.New()
	const template = "{media_type}/{lens_model}/{yyyy}-{mm}-{dd}/{hh}-{min}-{ss}/{original_name}"
	current.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Ingest: config.Ingest{NamingTemplate: template},
	}}

	const metadata = "EXIF:Model=Alpha1\nEXIF:DateTimeOriginal=2026:08:16 04:05:06\nEXIF:OffsetTimeOriginal=+00:00\n"
	upload := func(srv *Server, filename, payload string) *UploadResult {
		t.Helper()
		res, err := srv.processUploadedStream(context.Background(), UploadParams{
			Filename:            filename,
			Body:                strings.NewReader(payload),
			ApplyNamingTemplate: true,
			CreatorAgentID:      "repath-test-agent",
		})
		require.NoError(t, err)
		return res
	}
	storedOlderVideo := upload(legacy, "IMG_0005.MOV", metadata+"EXIF:LensModel=FE 50mm\n")
	storedPhoto := upload(legacy, "IMG_0005.JPG", metadata+"EXIF:LensModel=FE 35mm\n")
	storedVideo := upload(legacy, "IMG_0005.MP4", metadata+"EXIF:LensModel=FE 24mm\n")
	storedAudio := upload(legacy, "IMG_0005.WAV", metadata+"voice note\n")
	sourceDir := filepath.Dir(storedPhoto.RelativePath)
	require.Equal(t, sourceDir, filepath.Dir(storedVideo.RelativePath))
	require.Equal(t, sourceDir, filepath.Dir(storedOlderVideo.RelativePath))
	require.Equal(t, sourceDir, filepath.Dir(storedAudio.RelativePath))
	newOlderVideo := upload(current, "IMG_0005.MOV", metadata+"EXIF:LensModel=FE 50mm\n")
	newPhoto := upload(current, "IMG_0005.JPG", metadata+"EXIF:LensModel=FE 35mm\n")
	newVideo := upload(current, "IMG_0005.MP4", metadata+"EXIF:LensModel=FE 24mm\n")
	newAudio := upload(current, "IMG_0005.WAV", metadata+"voice note\n")
	assert.Equal(t, "photo/FE 35mm/2026-08-16/04-05-06/IMG_0005.JPG", newPhoto.RelativePath)
	assert.Equal(t, "video/FE 24mm/2026-08-16/04-05-06/IMG_0005.MP4", newVideo.RelativePath)
	assert.Equal(t, "audio/unknown_lens/2026-08-16/04-05-06/IMG_0005.WAV", newAudio.RelativePath)

	want := []repath.Item{
		{NodeID: storedOlderVideo.NodeID, From: storedOlderVideo.RelativePath, To: newOlderVideo.RelativePath, Status: repath.StatusMove},
		{NodeID: storedPhoto.NodeID, From: storedPhoto.RelativePath, To: newPhoto.RelativePath, Status: repath.StatusMove},
		{NodeID: storedVideo.NodeID, From: storedVideo.RelativePath, To: newVideo.RelativePath, Status: repath.StatusMove},
		{NodeID: storedAudio.NodeID, From: storedAudio.RelativePath, To: newAudio.RelativePath, Status: repath.StatusMove},
	}
	for _, companion := range []struct{ name, payload, masterPath string }{
		{"IMG_0005.SRT", "1\n00:00:00,000 --> 00:00:01,000\nflight log\n", newVideo.RelativePath},
		{"IMG_0005.JPG.xmp", "<xmp/>", newPhoto.RelativePath},
		{"IMG_0005.xmp", "<xmp>plain stem</xmp>", newAudio.RelativePath},
	} {
		from := filepath.Join(sourceDir, companion.name)
		require.NoError(t, os.WriteFile(filepath.Join(root, from), []byte(companion.payload), 0o644))
		newUpload := upload(current, companion.name, companion.payload)
		assert.Equal(t, filepath.Join(filepath.Dir(companion.masterPath), companion.name), newUpload.RelativePath)
		want = append(want, repath.Item{From: from, To: newUpload.RelativePath, Status: repath.StatusMove})
	}
	plan, err := repath.Plan(context.Background(), legacy.db.Reader, repath.PlanParams{
		Location:       *loc,
		NamingTemplate: template,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, want, plan.Items)

	// A collision blocks the photo and its explicit XMP. The other
	// same-stem files still have clear destinations.
	occupied := filepath.Join(root, newPhoto.RelativePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(occupied), 0o755))
	require.NoError(t, os.WriteFile(occupied, []byte("occupied"), 0o644))
	plan, err = repath.Plan(context.Background(), legacy.db.Reader, repath.PlanParams{
		Location:       *loc,
		NamingTemplate: template,
		PathPrefix:     sourceDir,
	})
	require.NoError(t, err)
	assert.Equal(t, repath.Counts{Move: 5, Collision: 2}, plan.Counts)
	for _, item := range plan.Items {
		if filepath.Dir(item.To) == filepath.Dir(newPhoto.RelativePath) {
			assert.Equal(t, repath.StatusCollision, item.Status, item.From)
		} else {
			assert.Equal(t, repath.StatusMove, item.Status, item.From)
		}
	}
}

func TestTUSUpload_ProbesAndKeepsSidecarWithMaster(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, loc, archiveDir := setupTUSUploadServer(t)
	srv.prober = probe.New().WithGuard(srv.guard)
	srv.engine = graph.NewEngine(srv.db, slog.New(slog.DiscardHandler), graph.FilenameStemResolver{Guard: srv.guard})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	tusAgentUpload := func(filename string, payload []byte) (string, string) {
		req, err := http.NewRequest(http.MethodPost, ts.URL+tusAgentBasePath, nil)
		require.NoError(t, err)
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", strconv.Itoa(len(payload)))
		req.Header.Set("Upload-Metadata", tusMeta("filename", filename, "storageLocationId", strconv.FormatInt(loc.ID, 10)))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		base, err := url.Parse(ts.URL + tusAgentBasePath)
		require.NoError(t, err)
		ref, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		uploadURL := base.ResolveReference(ref).String()

		patchReq, err := http.NewRequest(http.MethodPatch, uploadURL, bytes.NewReader(payload))
		require.NoError(t, err)
		patchReq.ContentLength = int64(len(payload))
		patchReq.Header.Set("X-API-Key", routeTestAgentKey)
		patchReq.Header.Set("Tus-Resumable", "1.0.0")
		patchReq.Header.Set("Upload-Offset", "0")
		patchReq.Header.Set("Content-Type", "application/offset+octet-stream")
		patchResp, err := http.DefaultClient.Do(patchReq)
		require.NoError(t, err)
		defer func() { _ = patchResp.Body.Close() }()
		body, _ := io.ReadAll(patchResp.Body)
		require.Equal(t, http.StatusNoContent, patchResp.StatusCode, "%s", body)
		return patchResp.Header.Get("X-Node-Uuid"), patchResp.Header.Get("X-Relative-Path")
	}

	videoUUID, videoRel := tusAgentUpload("DJI_0002.MP4", []byte("QuickTime:Encoder=DJI NEO2\nQuickTime:CreateDate=2026:08:16 09:10:11\n"))
	assert.Equal(t, "2026/2026-08-16_Neo%202/DJI_0002.MP4", videoRel)

	srtUUID, srtRel := tusAgentUpload("DJI_0002.SRT", []byte("1\n00:00:00,000 --> 00:00:01,000\n[latitude: 30.335120] [longitude: -81.655480]\n"))
	assert.Equal(t, "2026/2026-08-16_Neo%202/DJI_0002.SRT", srtRel)

	ctx := context.Background()
	videoNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, videoUUID)
	require.NoError(t, err)
	srtNode, err := srv.db.Reader.GetMediaNodeByUUID(ctx, srtUUID)
	require.NoError(t, err)

	edges, err := srv.db.Reader.ListEdgesForNodes(ctx, "["+strconv.FormatInt(videoNode.ID, 10)+","+strconv.FormatInt(srtNode.ID, 10)+"]")
	require.NoError(t, err)
	var foundProxyEdge bool
	for _, e := range edges {
		if e.SourceNodeID == videoNode.ID && e.TargetNodeID == srtNode.ID && e.RelationshipType == "PROXY_OF" {
			foundProxyEdge = true
		}
	}
	assert.True(t, foundProxyEdge, "expected PROXY_OF edge from tus master video to .SRT companion, got %+v", edges)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_ExifTimeWinsOverClientTimestamp(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New()

	payload := []byte("QuickTime:Encoder=DJI NEO2\nQuickTime:CreateDate=2026:08:15 12:34:56\n")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "DJI_0003.MP4")
	req.Header.Set("X-Camera-Model", "ClientCam")
	req.Header.Set("X-Capture-Timestamp", strconv.FormatInt(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC).Unix(), 10))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	// EXIF outranks the client timestamp; the client camera still names the folder.
	assert.Equal(t, "2026/2026-08-15_ClientCam/DJI_0003.MP4", resp.RelativePath)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_ClientCameraAndTimestampStillMapThroughMake(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, archiveDir := setupUploadTestArchive(t)
	srv.prober = probe.New()

	// The client supplies both the model and the time, so only the make-bound
	// DJI default (NEO2 -> Neo 2) needs the probe, for the file's make.
	payload := []byte("EXIF:Make=DJI\nEXIF:Model=NEO2\n")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", bytes.NewReader(payload))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "DJI_0009.MP4")
	req.Header.Set("X-Camera-Model", "NEO2")
	req.Header.Set("X-Capture-Timestamp", strconv.FormatInt(time.Date(2026, 8, 15, 3, 4, 5, 0, time.UTC).Unix(), 10))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "2026/2026-08-15_Neo 2/DJI_0009.MP4", resp.RelativePath)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_CompanionIsolatedByDeviceIdentity(t *testing.T) {
	srv, _, archiveDir := setupUploadTestArchive(t)

	const keyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const keyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	srv.agentKeyLookup = NewStubAgentKeyLookup(map[string]string{
		keyA: "device-a",
		keyB: "device-b",
	})

	uploadAs := func(key, filename, cam string, ts time.Time, body string) AgentUploadResponse {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader(body))
		req.Header.Set("X-API-Key", key)
		req.Header.Set("X-Filename", filename)
		if cam != "" {
			req.Header.Set("X-Camera-Model", cam)
		}
		if !ts.IsZero() {
			req.Header.Set("X-Capture-Timestamp", strconv.FormatInt(ts.Unix(), 10))
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp
	}

	// Device A and Device B both upload IMG_1000.ARW under different folders.
	masterA := uploadAs(keyA, "IMG_1000.ARW", "Alpha1", time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC), "raw-a")
	assert.Equal(t, "2026/2026-01-10_Alpha1/IMG_1000.ARW", masterA.RelativePath)

	masterB := uploadAs(keyB, "IMG_1000.ARW", "Beta2", time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC), "raw-b")
	assert.Equal(t, "2026/2026-02-20_Beta2/IMG_1000.ARW", masterB.RelativePath)

	// Device B uploads IMG_1000.ARW.xmp -> must go to Device B's folder, not A's.
	xmpB := uploadAs(keyB, "IMG_1000.ARW.xmp", "", time.Time{}, "<x:xmpmeta/>-b")
	assert.Equal(t, "2026/2026-02-20_Beta2/IMG_1000.ARW.xmp", xmpB.RelativePath)

	// Device A has ONLY_A.ARW; Device B uploads ONLY_A.xmp with no master of its own
	// -> must NOT be pulled into Device A's directory.
	onlyA := uploadAs(keyA, "ONLY_A.ARW", "Alpha1", time.Date(2026, 1, 11, 12, 0, 0, 0, time.UTC), "only-a")
	assert.Equal(t, "2026/2026-01-11_Alpha1/ONLY_A.ARW", onlyA.RelativePath)

	frozen := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()
	xmpOnlyB := uploadAs(keyB, "ONLY_A.xmp", "", time.Time{}, "<x:xmpmeta/>-only-b")
	assert.Equal(t, "2026/2026-03-01_unknown_camera/ONLY_A.xmp", xmpOnlyB.RelativePath)
	assertNoPartFiles(t, archiveDir)
}

func TestAgentUpload_ProbeMissingOrFailingOrHostileExif(t *testing.T) {
	frozen := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()

	t.Run("missing exiftool falls back to unknown_camera and clock.Now", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		srv, _, archiveDir := setupUploadTestArchive(t)
		srv.prober = probe.New()
		require.False(t, srv.prober.HasExiftool())

		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("no-exiftool"))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", "clip.mp4")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "2026/2026-04-05_unknown_camera/clip.mp4", resp.RelativePath)
		assertNoPartFiles(t, archiveDir)
	})

	t.Run("failing exiftool probe does not fail upload", func(t *testing.T) {
		installUploadExiftoolDouble(t)
		srv, _, archiveDir := setupUploadTestArchive(t)
		srv.prober = probe.New()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("FAIL_PROBE=1\n"))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", "broken.mp4")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "2026/2026-04-05_unknown_camera/broken.mp4", resp.RelativePath)
		assertNoPartFiles(t, archiveDir)
	})

	t.Run("hostile EXIF model with slashes and dots is sanitized", func(t *testing.T) {
		installUploadExiftoolDouble(t)
		srv, _, archiveDir := setupUploadTestArchive(t)
		srv.prober = probe.New()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("EXIF:Model=../../evil/cam\n"))
		req.Header.Set("X-API-Key", routeTestAgentKey)
		req.Header.Set("X-Filename", "hostile.jpg")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		var resp AgentUploadResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "2026/2026-04-05_.._.._evil_cam/hostile.jpg", resp.RelativePath)
		assertNoPartFiles(t, archiveDir)
	})
}

func TestUpload_EXDEVFallbackCopiesThroughPartAndNeverOverwrites(t *testing.T) {
	srv, loc, archiveDir := setupUploadTestArchive(t)

	frozen := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()

	// Pre-populate the initial target path so collision handling must advance
	// to _1 even when the cross-mount EXDEV fallback triggers.
	existingDir := filepath.Join(archiveDir, "2026", "2026-07-01_unknown_camera")
	require.NoError(t, os.MkdirAll(existingDir, 0o755))
	existingFile := filepath.Join(existingDir, "crossmount.mp4")
	existingBytes := []byte("do-not-overwrite")
	require.NoError(t, os.WriteFile(existingFile, existingBytes, 0o644))

	exdevTriggered := false
	srv.linkUploadFile = func(src, dst string) error {
		if filepath.Dir(src) != filepath.Dir(dst) {
			exdevTriggered = true
			return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.EXDEV}
		}
		return srv.guard.Link(src, dst)
	}

	uploadBytes := []byte("cross-mount-payload")
	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "crossmount.mp4",
		Body:                bytes.NewReader(uploadBytes),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
	})
	require.NoError(t, err)
	assert.True(t, exdevTriggered, "expected cross-directory Link to trigger EXDEV fallback")
	assert.Equal(t, "crossmount_1.mp4", res.FileName)

	gotExisting, err := os.ReadFile(existingFile)
	require.NoError(t, err)
	assert.Equal(t, existingBytes, gotExisting)

	gotUploaded, err := os.ReadFile(res.FilePath)
	require.NoError(t, err)
	assert.Equal(t, uploadBytes, gotUploaded)
	assertNoPartFiles(t, archiveDir)
}

func TestUpload_CompanionMatchesUploaderUserAndNewestNode(t *testing.T) {
	srv, loc, archiveDir := setupUploadTestArchive(t)

	var user42, user99 int64
	require.NoError(t, srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		user42, err = q.CreateAttributionUser(context.Background(), sqlcgen.CreateAttributionUserParams{
			AuthProvider: "authentik",
			ExternalUid:  "user-42",
			Username:     "user42",
			Email:        sql.NullString{String: "user42@example.com", Valid: true},
		})
		if err != nil {
			return err
		}
		user99, err = q.CreateAttributionUser(context.Background(), sqlcgen.CreateAttributionUserParams{
			AuthProvider: "authentik",
			ExternalUid:  "user-99",
			Username:     "user99",
			Email:        sql.NullString{String: "user99@example.com", Valid: true},
		})
		return err
	}))

	// Upload two masters with the same stem under the same user identity at
	// different timestamps; the companion must follow the newest node id.
	m1, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "IMG_2000.ARW",
		Body:                strings.NewReader("first-master"),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
		CameraModel:         "CamOne",
		CapturedAtUnix:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(),
		UserID:              user42,
	})
	require.NoError(t, err)
	assert.Equal(t, "2026/2026-01-01_CamOne/IMG_2000.ARW", m1.RelativePath)

	m2, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "IMG_2000.ARW",
		Body:                strings.NewReader("second-master"),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
		CameraModel:         "CamTwo",
		CapturedAtUnix:      time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC).Unix(),
		UserID:              user42,
	})
	require.NoError(t, err)
	assert.Equal(t, "2026/2026-02-02_CamTwo/IMG_2000.ARW", m2.RelativePath)

	// Another user (user99) uploading IMG_2000.xmp must NOT match user42's masters.
	clock.Freeze(time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC))
	defer clock.Unfreeze()
	otherXMP, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "IMG_2000.xmp",
		Body:                strings.NewReader("other-user-xmp"),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
		UserID:              user99,
	})
	require.NoError(t, err)
	assert.Equal(t, "2026/2026-05-05_unknown_camera/IMG_2000.xmp", otherXMP.RelativePath)

	// Same user (user42) uploading IMG_2000.xmp must follow m2 (newest node id).
	sameUserXMP, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "IMG_2000.xmp",
		Body:                strings.NewReader("same-user-xmp"),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
		UserID:              user42,
	})
	require.NoError(t, err)
	assert.Equal(t, "2026/2026-02-02_CamTwo/IMG_2000.xmp", sameUserXMP.RelativePath)
	assertNoPartFiles(t, archiveDir)
}

func TestUpload_RenameNoReplaceFallbackNeverOverwrites(t *testing.T) {
	srv, loc, archiveDir := setupUploadTestArchive(t)

	frozen := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()

	targetFile := filepath.Join(archiveDir, "2026", "2026-07-02_unknown_camera", "race.mp4")
	concurrentBytes := []byte("concurrent-writer-won")

	// Simulate a filesystem without hard links (EPERM) where a concurrent writer
	// creates targetFile between Exists and the rename fallback.
	raced := false
	srv.linkUploadFile = func(src, dst string) error {
		if !raced && dst == targetFile {
			raced = true
			require.NoError(t, os.WriteFile(dst, concurrentBytes, 0o644))
		}
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.EPERM}
	}

	uploadBytes := []byte("second-writer-payload")
	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "race.mp4",
		Body:                bytes.NewReader(uploadBytes),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
	})
	require.NoError(t, err)
	assert.True(t, raced)
	assert.Equal(t, "race_1.mp4", res.FileName)

	gotConcurrent, err := os.ReadFile(targetFile)
	require.NoError(t, err)
	assert.Equal(t, concurrentBytes, gotConcurrent)

	gotUploaded, err := os.ReadFile(res.FilePath)
	require.NoError(t, err)
	assert.Equal(t, uploadBytes, gotUploaded)
	assertNoPartFiles(t, archiveDir)
}

func TestUpload_ExclCopyFallbackNeverOverwrites(t *testing.T) {
	srv, loc, archiveDir := setupUploadTestArchive(t)

	frozen := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
	clock.Freeze(frozen)
	defer clock.Unfreeze()

	targetFile := filepath.Join(archiveDir, "2026", "2026-07-02_unknown_camera", "race.mp4")
	concurrentBytes := []byte("concurrent-writer-won")

	// Simulate a filesystem with neither hard links (EPERM) nor RENAME_NOREPLACE
	// (ENOSYS), where a concurrent writer creates targetFile before the exclusive
	// copy fallback runs.
	srv.linkUploadFile = func(src, dst string) error {
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.EPERM}
	}
	raced := false
	srv.renameNoReplace = func(_, dst string) error {
		if !raced && dst == targetFile {
			raced = true
			require.NoError(t, os.WriteFile(dst, concurrentBytes, 0o644))
		}
		return syscall.ENOSYS
	}

	uploadBytes := []byte("second-writer-payload")
	res, err := srv.processUploadedStream(context.Background(), UploadParams{
		Filename:            "race.mp4",
		Body:                bytes.NewReader(uploadBytes),
		StorageLocationID:   loc.ID,
		ApplyNamingTemplate: true,
	})
	require.NoError(t, err)
	assert.True(t, raced)
	assert.Equal(t, "race_1.mp4", res.FileName)

	gotConcurrent, err := os.ReadFile(targetFile)
	require.NoError(t, err)
	assert.Equal(t, concurrentBytes, gotConcurrent)

	gotUploaded, err := os.ReadFile(res.FilePath)
	require.NoError(t, err)
	assert.Equal(t, uploadBytes, gotUploaded)
	assertNoPartFiles(t, archiveDir)
}
