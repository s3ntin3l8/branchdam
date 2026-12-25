package db

import (
	"io/fs"
	"os"
	"path"
	"strings"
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

// Every new migration changes the one name in migrations/LATEST, so two branches
// that each add one conflict in git instead of merging into a clash or a gap
// that goose refuses to apply. LATEST is read from disk: the embed pattern only
// takes *.sql, so goose never sees it.
func TestLatestNamesNewestMigration(t *testing.T) {
	entries, err := fs.ReadDir(migrationsFS, migrationsDir)
	require.NoError(t, err)

	var newest string
	var highest int64
	for _, entry := range entries {
		version, err := goose.NumericComponent(entry.Name())
		require.NoError(t, err, entry.Name())
		if version > highest {
			highest, newest = version, strings.TrimSuffix(entry.Name(), ".sql")
		}
	}

	latestPath := path.Join(migrationsDir, "LATEST")
	content, err := os.ReadFile(latestPath)
	require.NoError(t, err, "%s must hold one line naming the newest migration: %s", latestPath, newest)

	var names []string
	for line := range strings.Lines(string(content)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	require.Equal(t, []string{newest}, names,
		"%s must hold exactly one name, the newest migration: %s", latestPath, newest)
}
