package httpapi

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestLocationRelativePath pins the guard the upload dedup and check-content
// rely on: only a path strictly inside the location root is reported, and
// never as an absolute or ".."-climbing path.
func TestLocationRelativePath(t *testing.T) {
	t.Parallel()
	root := sql.NullString{String: "/data/archive", Valid: true}
	cases := []struct {
		name string
		root sql.NullString
		path string
		want string
	}{
		{"inside", root, "/data/archive/2025/2025-10-16/A001_C002.MOV", "2025/2025-10-16/A001_C002.MOV"},
		{"trailing slash root", sql.NullString{String: "/data/archive/", Valid: true}, "/data/archive/a b/c.jpg", "a b/c.jpg"},
		{"root itself", root, "/data/archive", ""},
		{"outside root", root, "/data/other/x.jpg", ""},
		{"sibling prefix", root, "/data/archive2/x.jpg", ""},
		{"no location", sql.NullString{}, "/data/archive/x.jpg", ""},
		{"empty root", sql.NullString{Valid: true}, "/data/archive/x.jpg", ""},
		{"relative file path", root, "x.jpg", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, locationRelativePath(tc.root, tc.path))
		})
	}
}

// TestNodeRelativePath_SymlinkedRoot covers a location whose stored root_path
// is a symlink: a scanned node's file_path sits under the Guard's resolved
// root, so the stored root alone cannot relativize it.
func TestNodeRelativePath_SymlinkedRoot(t *testing.T) {
	t.Parallel()
	srv := &Server{guard: storage.NewGuard([]storage.Location{
		{ID: 7, Name: "Archive", RootPath: "/mnt/nas/archive", Tier: "TIER3_MASTER_ARCHIVE"},
	})}
	node := sqlcgen.GetMediaNodeByContentHashRow{
		FilePath:          "/mnt/nas/archive/2025/clip.MOV",
		StorageLocationID: 7,
		LocationRootPath:  sql.NullString{String: "/data/archive", Valid: true},
	}
	assert.Equal(t, "2025/clip.MOV", srv.nodeRelativePath(node))

	// The stored root wins when it already contains the path (uploads).
	node.FilePath = "/data/archive/2025/clip.MOV"
	assert.Equal(t, "2025/clip.MOV", srv.nodeRelativePath(node))

	// Outside both roots: nothing, never a ".." path.
	node.FilePath = "/elsewhere/clip.MOV"
	assert.Equal(t, "", srv.nodeRelativePath(node))

	// Another location's resolved root is not consulted.
	node.FilePath = "/mnt/nas/archive/2025/clip.MOV"
	node.StorageLocationID = 8
	assert.Equal(t, "", srv.nodeRelativePath(node))
}
