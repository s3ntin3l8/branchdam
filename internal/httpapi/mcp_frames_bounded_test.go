package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestMCPViewFramesRefusesOverLimitFrame(t *testing.T) {
	guard := storage.NewGuard(nil)
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true, func(d *Deps) { d.Guard = guard })
	video, _ := seedMCPFramesMedia(t, database, guard, "64x64")
	_, userID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), userID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	dir := t.TempDir()
	frame := filepath.Join(dir, "frame.jpg")
	require.NoError(t, os.WriteFile(frame, probetest.OverLimitJPEG(t), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\nexec cat '"+frame+"'\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	srv.prober = probe.New()

	session := dialMCP(t, srv.Handler(), token)
	probetest.RequireSmallAlloc(t, func() {
		res := callMCP(t, session, "view_frames", map[string]any{"id": video.ID, "timesMs": []int64{0}})
		require.True(t, res.IsError)
		assert.Contains(t, mcpText(res), "no frame could be decoded")
	})
}
