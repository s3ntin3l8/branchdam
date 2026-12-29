package thumbs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestGenerateRefusesReservedPaths(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".trash"), 0o755))
	guard := storage.NewGuard([]storage.Location{{ID: 1, Name: "lib", RootPath: root, Tier: "TIER2_EXPORTS"}})
	cache := New(t.TempDir(), guard, probe.New(), 0)
	ctx := context.Background()
	var reserved *storage.ErrReservedPath

	still := filepath.Join(root, ".trash", "a.png")
	writeTestPNG(t, still, 8, 8)
	_, err = cache.Generate(ctx, still)
	require.ErrorAs(t, err, &reserved)
	_, err = cache.Frame(ctx, still, 1600)
	require.ErrorAs(t, err, &reserved)

	// A video must not fall through to the ffmpeg poster path.
	video := filepath.Join(root, ".trash", "a.mp4")
	require.NoError(t, os.Rename(makeFixtureMP4(t, root), video))
	_, err = cache.Generate(ctx, video)
	require.ErrorAs(t, err, &reserved)
	require.ErrorAs(t, cache.GenerateClip(ctx, video, "0198eeee-0000-7000-8000-000000000007"), &reserved)
}
