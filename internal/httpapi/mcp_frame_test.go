package httpapi

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// getFrameImage checks a successful get_frame result and returns the decoded
// picture's size and the structured time.
func getFrameImage(t *testing.T, res *sdkmcp.CallToolResult) (image.Point, int64) {
	t.Helper()
	require.False(t, res.IsError, "get_frame: %s", mcpText(res))
	images := 0
	for _, c := range res.Content {
		if _, ok := c.(*sdkmcp.ImageContent); ok {
			images++
		}
	}
	require.Equal(t, 1, images)
	img := mcpImage(res)
	assert.Equal(t, "image/jpeg", img.MIMEType)
	decoded, err := jpeg.Decode(bytes.NewReader(img.Data))
	require.NoError(t, err)
	size := decoded.Bounds().Size()
	body := structuredMap(t, res)
	assert.Equal(t, "image/jpeg", body["mimeType"])
	assert.EqualValues(t, size.X, body["width"])
	assert.EqualValues(t, size.Y, body["height"])
	return size, int64(body["ms"].(float64))
}

func newMCPFrameServer(t *testing.T) (*Server, func(scope, size string) (*sdkmcp.ClientSession, int64, int64)) {
	t.Helper()
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true, func(d *Deps) {
		d.Prober = probe.New()
		d.Guard = guard
	})
	_, userID := mintSessionForUser(t, database, userSvc, "bob", true, "local")
	return srv, func(scope, size string) (*sdkmcp.ClientSession, int64, int64) {
		token, _, err := patSvc.Mint(context.Background(), userID, "claude", []string{scope}, 0)
		require.NoError(t, err)
		video, photo := seedMCPFramesMedia(t, database, guard, size)
		return dialMCP(t, srv.Handler(), token), video.ID, photo.ID
	}
}

func TestMCPGetFrameSizes(t *testing.T) {
	t.Parallel()
	_, open := newMCPFrameServer(t)
	session, video, _ := open("mcp:read", "1600x900")

	size, ms := getFrameImage(t, callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 1000}))
	assert.Equal(t, image.Pt(640, 360), size, "default maxEdge is 640")
	assert.EqualValues(t, 1000, ms)

	for edge, want := range map[int]image.Point{384: {X: 384, Y: 216}, 640: {X: 640, Y: 360}, 1280: {X: 1280, Y: 720}} {
		size, _ := getFrameImage(t, callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 0, "maxEdge": edge}))
		assert.Equal(t, want, size, "maxEdge %d", edge)
	}

	for _, edge := range []int{0, 500, 1920} {
		res := callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 0, "maxEdge": edge})
		require.True(t, res.IsError, "maxEdge %d", edge)
		assert.Contains(t, mcpText(res), "384, 640 or 1280")
	}
}

func TestMCPGetFrameRules(t *testing.T) {
	t.Parallel()
	_, open := newMCPFrameServer(t)
	session, video, photo := open("mcp:read", "320x240")

	size, _ := getFrameImage(t, callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 500, "maxEdge": 1280}))
	assert.Equal(t, image.Pt(320, 240), size, "a small source is not upscaled")

	_, ms := getFrameImage(t, callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 999999}))
	assert.InDelta(t, 3000, ms, 200, "a time past the end is clamped to the clip duration")
	assert.LessOrEqual(t, ms, int64(3000))

	res := callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": -1})
	require.True(t, res.IsError)

	res = callMCP(t, session, "get_frame", map[string]any{"id": photo, "ms": 0})
	require.True(t, res.IsError)
	assert.Contains(t, mcpText(res), "photo")
	assert.Contains(t, mcpText(res), "video")

	res = callMCP(t, session, "get_frame", map[string]any{"id": 987654, "ms": 0})
	require.True(t, res.IsError)
}

func TestMCPGetFrameAppliesRotation(t *testing.T) {
	t.Parallel()
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true, func(d *Deps) {
		d.Prober = probe.New()
		d.Guard = guard
	})
	_, userID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), userID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	video, _ := seedMCPFramesMedia(t, database, guard, "320x240")

	// Re-mux with a display matrix: the stored picture stays 320x240.
	rotated := filepath.Join(t.TempDir(), "rotated.mp4")
	out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-display_rotation", "90",
		"-i", video.FilePath, "-c", "copy", rotated).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg cannot write a rotation tag (needs 6.0+): %s", out)
	}
	data, err := os.ReadFile(rotated)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(video.FilePath, data, 0o644))

	res := callMCP(t, dialMCP(t, srv.Handler(), token), "get_frame", map[string]any{"id": video.ID, "ms": 0})
	size, _ := getFrameImage(t, res)
	assert.Equal(t, image.Pt(240, 320), size, "rotation swaps width and height")
}

// TestMCPGetFrameAppliesDisplayTransform is not parallel: it puts a fake
// ffmpeg on PATH to record the arguments of the real one.
func TestMCPGetFrameAppliesDisplayTransform(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, cache := newMCPReadServer(t, true, func(d *Deps) { d.Guard = guard })
	video, _ := seedMCPFramesMedia(t, database, guard, "320x240")
	_, userID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	ctx := context.Background()
	token, _, err := patSvc.Mint(ctx, userID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"),
		[]byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$MCP_TEST_ARGS\"\nexec \"$MCP_TEST_FFMPEG\" \"$@\"\n"), 0o755))
	t.Setenv("MCP_TEST_FFMPEG", ffmpeg)
	t.Setenv("MCP_TEST_ARGS", argsPath)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	srv.prober = probe.New()

	cache.SetLUTDir(filepath.Join(dir, "luts"))
	_, _, err = cache.SaveLUT(probe.ColorProfileDLogM, validTestCube())
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: video.ID, Source: "internal", Key: probe.ColorProfileMetadataKey, Value: probe.ColorProfileDLogM,
		})
	}))

	getFrameImage(t, callMCP(t, dialMCP(t, srv.Handler(), token), "get_frame", map[string]any{"id": video.ID, "ms": 0}))
	args, err := os.ReadFile(argsPath)
	require.NoError(t, err)
	assert.Regexp(t, `(?m)^lut3d=file=[^\n]+,scale=`, string(args))
}

func TestMCPGetFrameNeedsReadScope(t *testing.T) {
	t.Parallel()
	_, open := newMCPFrameServer(t)
	session, video, _ := open("mcp:review", "320x240")
	res := callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 0})
	require.True(t, res.IsError)
	assert.Contains(t, mcpText(res), "forbidden")
}

// TestMCPGetFrameSharesViewFramesSlots is not parallel: it fills the
// server-wide slots, which parallel tests would otherwise compete for.
func TestMCPGetFrameSharesViewFramesSlots(t *testing.T) {
	srv, open := newMCPFrameServer(t)
	session, video, _ := open("mcp:read", "320x240")
	srv.viewFramesBudget = testutil.Timeout(t, time.Second)
	for range viewFramesConcurrency {
		viewFramesSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range viewFramesConcurrency {
			<-viewFramesSlots
		}
	})
	res := callMCP(t, session, "get_frame", map[string]any{"id": video, "ms": 0})
	require.True(t, res.IsError)
	assert.Contains(t, mcpText(res), "get_frame timed out")
}

func TestMCPGetFrameWithoutFFmpeg(t *testing.T) {
	t.Parallel()
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true, func(d *Deps) { d.Guard = guard })
	_, userID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), userID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	video, _ := seedMCPFramesMedia(t, database, guard, "64x64")
	res := callMCP(t, dialMCP(t, srv.Handler(), token), "get_frame", map[string]any{"id": video.ID, "ms": 0})
	require.True(t, res.IsError)
	assert.Contains(t, mcpText(res), "unavailable")
}
