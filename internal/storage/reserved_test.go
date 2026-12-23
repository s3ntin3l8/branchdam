package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveUntrusted(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	// The root itself sits below a .trash directory: only segments inside the
	// location count.
	root := filepath.Join(base, ".trash", "lib")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "real"), 0o755))
	linkRoot := filepath.Join(base, "mnt")
	require.NoError(t, os.Symlink(root, linkRoot))
	// A trash directory that is a link to an ordinary folder of the location.
	require.NoError(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, ".trash")))
	other := filepath.Join(base, "other")
	require.NoError(t, os.Mkdir(other, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(other, ".trash")))
	g := NewGuard([]Location{
		{ID: 3, Name: "other", RootPath: other, Tier: "TIER2_EXPORTS"},
		{ID: 1, Name: "lib", RootPath: root, Tier: "TIER2_EXPORTS"},
		{ID: 2, Name: "virtual", RootPath: "/virtual/x", IsVirtual: true},
	})

	for in, want := range map[string]string{
		root + "/a.jpg":             root + "/a.jpg",
		root + "/./a.jpg":           root + "/a.jpg",
		root + "//d/x/../a.jpg":     root + "/d/a.jpg",
		root + "/a.part.jpg":        root + "/a.part.jpg",
		root + "/my.trash/a.jpg":    root + "/my.trash/a.jpg",
		linkRoot + "/./a.jpg":       linkRoot + "/a.jpg",
		"/virtual/x//.trash/a.part": "/virtual/x/.trash/a.part",
	} {
		_, got, err := g.ResolveUntrusted(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got)
		require.False(t, g.IsReserved(in), in)
	}

	for _, in := range []string{
		root + "/.trash", root + "/.trash/a.jpg", root + "/.Trash/a.jpg", root + "/d/.trash/a.jpg",
		root + "/d/../.trash/a.jpg", linkRoot + "/.trash/a.jpg", root + "/.upload-1.part", root + "/a.PART",
		other + "/.trash/a.jpg", // leads into another location
	} {
		_, _, err := g.ResolveUntrusted(in)
		var reserved *ErrReservedPath
		require.ErrorAs(t, err, &reserved, in)
		require.True(t, g.IsReserved(in), in)
		_, err = g.OpenMedia(in)
		require.ErrorAs(t, err, &reserved, in)
	}

	for _, in := range []string{"", "rel/a.jpg", root + "/../../../a.jpg", "/virtual/x/../a", root + "/a\x00.jpg", "/virtual/x/a\x00"} {
		_, _, err := g.ResolveUntrusted(in)
		require.Error(t, err, "%q", in)
		require.False(t, g.IsReserved(in), "%q", in)
	}
}
