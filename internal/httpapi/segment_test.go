package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// segmentEnv is a server with one video and one photo, reached through the
// real router.
type segmentEnv struct {
	srv          *Server
	db           *db.DB
	cache        *thumbs.Cache
	video, photo sqlcgen.MediaNode
	// token holds only mcp:read.
	token string
	mint  func(scopes ...string) string
}

func newSegmentEnv(t *testing.T, opts ...func(*Deps)) segmentEnv {
	t.Helper()
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, cache := newMCPReadServer(t, true, append([]func(*Deps){func(d *Deps) {
		d.Prober = probe.New()
		d.Guard = guard
	}}, opts...)...)
	_, userID := mintSessionForUser(t, database, userSvc, "bob", true, "local")
	mint := func(scopes ...string) string {
		token, _, err := patSvc.Mint(context.Background(), userID, strings.Join(scopes, " "), scopes, 0)
		require.NoError(t, err)
		return token
	}
	video, photo := seedMCPFramesMedia(t, database, guard, "320x240")
	return segmentEnv{srv: srv, db: database, cache: cache, video: video, photo: photo, token: mint("mcp:read"), mint: mint}
}

func segmentPath(id int64, query string) string {
	return fmt.Sprintf("/api/v1/assets/%d/segment?%s", id, query)
}

func (e segmentEnv) get(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rr, req)
	return rr
}

// segment requests a range that must succeed and returns the saved file and
// what ffprobe reads in it.
func (e segmentEnv) segment(t *testing.T, query string) (string, *probe.FFProbeResult) {
	t.Helper()
	rr := e.get(t, segmentPath(e.video.ID, query), e.token)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "video/mp4", rr.Header().Get("Content-Type"))
	e.requireNoTemp(t)
	return probeSegment(t, rr.Body.Bytes())
}

func probeSegment(t *testing.T, data []byte) (string, *probe.FFProbeResult) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "segment.mp4")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	info, err := probe.New().FFProbe(context.Background(), path)
	require.NoError(t, err)
	return path, info
}

func (e segmentEnv) temps(t *testing.T) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(e.cache.SegmentDir())
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(t, err)
	}
	return entries
}

func (e segmentEnv) requireNoTemp(t *testing.T) {
	t.Helper()
	require.Empty(t, e.temps(t), "a segment temp file was left behind")
}

// source replaces the video with ffmpeg's output for args.
func (e segmentEnv) source(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("ffmpeg", append(append([]string{"-y", "-v", "error"}, args...), e.video.FilePath)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestSegmentPreview(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	// The sound ends before the requested range does.
	e.source(t, "-f", "lavfi", "-i", "testsrc=s=1920x1080:r=25:d=4", "-f", "lavfi", "-i", "sine=d=2",
		"-pix_fmt", "yuv420p", "-preset", "ultrafast", "-metadata", "location=+10.0000+020.0000/", "-metadata", "title=secret")

	_, info := e.segment(t, "fromMs=1000&toMs=3000")
	assert.Equal(t, "h264", info.VideoCodec)
	assert.Equal(t, "yuv420p", info.PixFmt)
	assert.Equal(t, "aac", info.AudioCodec)
	assert.Equal(t, 2, info.AudioChannels)
	assert.InDelta(t, 2.0, *info.DurationSeconds, 0.04)
	assert.InDelta(t, 25, *info.FPS, 0.01)
	assert.Equal(t, 1280, info.Width)
	assert.Equal(t, 720, info.Height)
	assert.NotContains(t, info.RawJSON, "+10.0000")
	assert.NotContains(t, info.RawJSON, "secret")

	// Clamped to the end of the video.
	_, info = e.segment(t, "fromMs=3000&toMs=60000&quality=preview")
	assert.InDelta(t, 1.0, *info.DurationSeconds, 0.04)
}

func TestSegmentHighKeepsSizeAndSilence(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	e.source(t, "-f", "lavfi", "-i", "testsrc=s=1920x1080:r=25:d=1", "-pix_fmt", "yuv420p", "-preset", "ultrafast")
	_, info := e.segment(t, "fromMs=0&toMs=400&quality=high")
	assert.Equal(t, 1920, info.Width)
	assert.Equal(t, 1080, info.Height)
	assert.Empty(t, info.AudioCodec)
}

func TestSegmentStartsAtTheRequestedFrame(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	// One keyframe only, so a stream copy could not start at 1000 ms.
	e.source(t, "-f", "lavfi", "-i", "color=red:s=64x64:r=10:d=1", "-f", "lavfi", "-i", "color=blue:s=64x64:r=10:d=1",
		"-filter_complex", "concat=n=2", "-pix_fmt", "yuv420p", "-g", "1000", "-sc_threshold", "0")
	for from, blue := range map[int]bool{900: false, 1000: true} {
		path, _ := e.segment(t, fmt.Sprintf("fromMs=%d&toMs=1500&quality=high", from))
		px, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-frames:v", "1", "-vf", "scale=1:1",
			"-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
		require.NoError(t, err)
		require.Len(t, px, 3)
		assert.Equal(t, blue, px[2] > px[0], "first frame from %d ms is %v", from, px)
	}
}

func TestSegmentAppliesRotation(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	rotated := filepath.Join(t.TempDir(), "rotated.mp4")
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-display_rotation", "90",
		"-i", e.video.FilePath, "-c", "copy", rotated).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot write a rotation tag (needs 6.0+): %s", out)
	}
	require.NoError(t, os.Rename(rotated, e.video.FilePath))
	_, info := e.segment(t, "fromMs=0&toMs=1000")
	assert.Equal(t, 240, info.Width)
	assert.Equal(t, 320, info.Height)
	assert.Nil(t, info.Rotation)
}

func TestSegmentRefusals(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	for query, want := range map[string]string{
		"fromMs=1000&toMs=1000":          "toMs must be greater",
		"fromMs=2000&toMs=1000":          "toMs must be greater",
		"fromMs=0&toMs=120001":           "120 seconds",
		"fromMs=0&toMs=1000&quality=max": "quality must be",
		"toMs=1000":                      "fromMs must be",
		"fromMs=0":                       "toMs must be",
		"fromMs=-1&toMs=1000":            "fromMs must be",
		"fromMs=0.5&toMs=1000":           "fromMs must be",
		"fromMs=5000&toMs=6000":          "no picture",
	} {
		rr := e.get(t, segmentPath(e.video.ID, query), e.token)
		assert.Equal(t, http.StatusBadRequest, rr.Code, query)
		assert.Contains(t, rr.Body.String(), want, query)
	}
	const ok = "fromMs=0&toMs=1000"
	assert.Equal(t, http.StatusNotFound, e.get(t, segmentPath(987654, ok), e.token).Code)
	rr := e.get(t, segmentPath(e.photo.ID, ok), e.token)
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
	assert.Contains(t, rr.Body.String(), "video assets only")

	// A file ffmpeg cannot read is an error that leaves nothing behind.
	require.NoError(t, os.WriteFile(e.video.FilePath, []byte("not a video"), 0o600))
	assert.Equal(t, http.StatusInternalServerError, e.get(t, segmentPath(e.video.ID, ok), e.token).Code)
	e.requireNoTemp(t)

	e.srv.prober = &probe.Prober{}
	assert.Equal(t, http.StatusNotImplemented, e.get(t, segmentPath(e.video.ID, ok), e.token).Code)
}

func setSegmentNode(t *testing.T, e segmentEnv, column, value string) {
	t.Helper()
	_, err := e.db.ExecInTx(context.Background(), "UPDATE media_nodes SET "+column+" = ? WHERE id = ?", value, e.video.ID)
	require.NoError(t, err)
}

// The segment route serves exactly the assets /stream serves.
func TestSegmentVisibilityMatchesStream(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	admin := e.mint("admin")
	check := func(name string, want int) {
		t.Helper()
		assert.Equal(t, want, e.get(t, fmt.Sprintf("/api/v1/assets/%d/stream", e.video.ID), admin).Code, "%s stream", name)
		assert.Equal(t, want, e.get(t, segmentPath(e.video.ID, "fromMs=0&toMs=200"), e.token).Code, "%s segment", name)
	}
	for _, tc := range []struct {
		state string
		want  int
	}{
		{"HIDDEN", http.StatusOK},
		{"TRASHED", http.StatusOK},
		{"MISSING", http.StatusNotFound},
		{"ARCHIVED", http.StatusNotFound},
		{"ACTIVE", http.StatusOK},
	} {
		setSegmentNode(t, e, "lifecycle_state", tc.state)
		check(tc.state, tc.want)
	}
	trash := filepath.Join(filepath.Dir(e.video.FilePath), ".trash", "clip.mp4")
	require.NoError(t, os.Mkdir(filepath.Dir(trash), 0o755))
	require.NoError(t, os.Rename(e.video.FilePath, trash))
	check("missing file", http.StatusNotFound)
	setSegmentNode(t, e, "file_path", trash)
	check("reserved path", http.StatusNotFound)
}

func TestSegmentAuthorization(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	path := segmentPath(e.video.ID, "fromMs=0&toMs=200")
	for scope, want := range map[string]int{
		"mcp:read": http.StatusOK, "admin": http.StatusOK,
		"mcp:enrich": http.StatusForbidden, "mcp:review": http.StatusForbidden, "metrics:read": http.StatusForbidden,
	} {
		assert.Equal(t, want, e.get(t, path, e.mint(scope)).Code, scope)
	}
	for _, route := range []string{"stream", "preview-clip", "thumbnail", "segment/x"} {
		assert.Equal(t, http.StatusForbidden, e.get(t, fmt.Sprintf("/api/v1/assets/%d/%s", e.video.ID, route), e.token).Code, route)
	}

	rr := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	assert.Equal(t, http.StatusForbidden, rr.Code)
	cookie, _ := mintSessionForUser(t, e.db, e.srv.localAuth.users, "eve", false, "local")
	rr = httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
	assert.Equal(t, http.StatusOK, rr.Code)
}

// fakeFFmpeg puts script on PATH as ffmpeg, with $REAL as the real one, and
// makes the server use it. Such a test cannot be parallel.
func (e segmentEnv) fakeFFmpeg(t *testing.T, script string) {
	t.Helper()
	real, err := exec.LookPath("ffmpeg")
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
	t.Setenv("REAL", real)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.srv.prober = probe.New()
}

func TestSegmentAppliesDisplayTransform(t *testing.T) {
	e := newSegmentEnv(t)
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("ARGS", args)
	e.fakeFFmpeg(t, `printf '%s\n' "$@" > "$ARGS"; exec "$REAL" "$@"`)
	e.cache.SetLUTDir(filepath.Join(t.TempDir(), "luts"))
	_, _, err := e.cache.SaveLUT(probe.ColorProfileDLogM, validTestCube())
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: e.video.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: probe.ColorProfileDLogM,
		})
	}))
	e.segment(t, "fromMs=0&toMs=500")
	got, err := os.ReadFile(args)
	require.NoError(t, err)
	assert.Regexp(t, `(?m)^lut3d=file=[^\n]+,scale=`, string(got))
}

// startedEncodes returns the process ids the blocking fake ffmpeg recorded.
func startedEncodes(t *testing.T, dir string) []int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		require.NoError(t, err)
		pids = append(pids, pid)
	}
	return pids
}

func TestSegmentConcurrencyAndCancel(t *testing.T) {
	shutdown := make(chan struct{})
	e := newSegmentEnv(t, func(d *Deps) { d.Shutdown = shutdown })
	pidDir := t.TempDir()
	t.Setenv("PIDS", pidDir)
	e.fakeFFmpeg(t, `: > "$PIDS/$$"; exec sleep 600`)
	ts := httptest.NewServer(e.srv.Handler())
	t.Cleanup(ts.Close)
	wait := testutil.Timeout(t, 10*time.Second)
	started := func(n int) func() bool {
		return func() bool { return len(startedEncodes(t, pidDir)) == n }
	}
	request := func() (context.CancelFunc, <-chan int) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+segmentPath(e.video.ID, "fromMs=0&toMs=1000"), nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+e.token)
		status := make(chan int, 1)
		go func() {
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				status <- 0
				return
			}
			_ = res.Body.Close()
			status <- res.StatusCode
		}()
		return cancel, status
	}

	cancelFirst, _ := request()
	require.Eventually(t, started(1), wait, 10*time.Millisecond)
	first := startedEncodes(t, pidDir)[0]
	request()
	require.Eventually(t, started(2), wait, 10*time.Millisecond)

	// An abandoned request leaves the queue without ever taking a slot.
	cancelQueued, queued := request()
	time.Sleep(300 * time.Millisecond)
	cancelQueued()
	require.Zero(t, <-queued)

	_, third := request()
	time.Sleep(300 * time.Millisecond)
	require.Len(t, startedEncodes(t, pidDir), 2, "a third encode started while two are running")
	require.Len(t, e.temps(t), 2)

	cancelFirst()
	require.Eventually(t, started(3), wait, 10*time.Millisecond, "the freed slot was not reused")
	require.ErrorIs(t, syscall.Kill(first, 0), syscall.ESRCH, "the cancelled request's ffmpeg still runs")
	require.Eventually(t, func() bool { return len(e.temps(t)) == 2 }, wait, 10*time.Millisecond)

	// Shutdown ends the encodes that are left.
	close(shutdown)
	assert.Equal(t, http.StatusServiceUnavailable, <-third)
	require.Eventually(t, func() bool { return len(e.temps(t)) == 0 && len(e.srv.segmentSlots) == 0 }, wait, 10*time.Millisecond)
}

// doneSignal closes reached the first time Done is asked for, which
// encodeSegment first does when it starts to wait for a slot.
type doneSignal struct {
	context.Context
	once    sync.Once
	reached chan struct{}
}

func (c *doneSignal) Done() <-chan struct{} {
	c.once.Do(func() { close(c.reached) })
	return c.Context.Done()
}

func TestSegmentRechecksSourceAfterWaiting(t *testing.T) {
	t.Parallel()
	e := newSegmentEnv(t)
	for range cap(e.srv.segmentSlots) {
		e.srv.segmentSlots <- struct{}{}
	}
	ctx := &doneSignal{Context: context.Background(), reached: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		f, err := e.srv.encodeSegment(ctx, e.video, segmentRequest{toMs: 500, quality: probe.SegmentPreview})
		if f != nil {
			_ = f.Close()
		}
		result <- err
	}()
	<-ctx.reached

	// The file moves to the trash and a link takes its place.
	trash := filepath.Join(filepath.Dir(e.video.FilePath), ".trash")
	require.NoError(t, os.MkdirAll(trash, 0o700))
	moved := filepath.Join(trash, filepath.Base(e.video.FilePath))
	require.NoError(t, os.Rename(e.video.FilePath, moved))
	require.NoError(t, os.Symlink(moved, e.video.FilePath))
	<-e.srv.segmentSlots

	require.ErrorContains(t, <-result, "open source")
	e.requireNoTemp(t)
}

func TestSegmentRemovesLeftoversAtStart(t *testing.T) {
	t.Parallel()
	cache := thumbs.New(t.TempDir(), nil, nil, 0)
	require.NoError(t, os.MkdirAll(cache.SegmentDir(), 0o700))
	for _, name := range []string{"segment-1.mp4", "other"} {
		require.NoError(t, os.WriteFile(filepath.Join(cache.SegmentDir(), name), nil, 0o600))
	}
	New(Deps{ThumbCache: cache})
	assert.NoFileExists(t, filepath.Join(cache.SegmentDir(), "segment-1.mp4"))
	assert.FileExists(t, filepath.Join(cache.SegmentDir(), "other"))
}

// An encode that outlasts the server's read and write timeouts still arrives.
func TestSegmentOutlivesServerTimeouts(t *testing.T) {
	e := newSegmentEnv(t)
	timeout := testutil.Timeout(t, time.Second)
	t.Setenv("DELAY", fmt.Sprintf("%.3f", (timeout*3/2).Seconds()))
	e.fakeFFmpeg(t, `sleep "$DELAY"; exec "$REAL" "$@"`)
	ts := httptest.NewUnstartedServer(e.srv.Handler())
	ts.Config.ReadTimeout = timeout
	ts.Config.WriteTimeout = timeout
	ts.Start()
	t.Cleanup(ts.Close)

	req, err := http.NewRequest(http.MethodGet, ts.URL+segmentPath(e.video.ID, "fromMs=0&toMs=1000"), nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+e.token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, string(data))
	_, info := probeSegment(t, data)
	assert.InDelta(t, 1.0, *info.DurationSeconds, 0.1)
	e.requireNoTemp(t)
}
