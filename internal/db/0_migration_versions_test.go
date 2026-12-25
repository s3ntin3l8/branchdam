package db

import (
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// goose panics on a duplicate version in the first test that migrates, which
// aborts the whole test binary. The 0_ file name makes this test run before
// that, so the failure names the clashing files.
func TestMigrationVersionsAreUnique(t *testing.T) {
	entries, err := fs.ReadDir(migrationsFS, migrationsDir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	seen := make(map[int64]string, len(entries))
	for _, entry := range entries {
		version, err := goose.NumericComponent(entry.Name())
		require.NoError(t, err, entry.Name())
		if other, ok := seen[version]; ok {
			t.Errorf("migrations %s and %s both use version %d: renumber the newer one", other, entry.Name(), version)
		}
		seen[version] = entry.Name()
	}
}
