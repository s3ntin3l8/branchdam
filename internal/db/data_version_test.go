package db

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestDataVersionChangesOnEveryCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "version.db")
	d, err := Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })

	read := func() DataVersion {
		t.Helper()
		v, err := d.DataVersion(ctx)
		require.NoError(t, err)
		return v
	}
	insert := `INSERT INTO storage_locations (name, root_path, tier) VALUES (?, ?, 'TIER1_LOCAL_SCRATCH')`

	before := read()
	assert.Equal(t, before, read(), "reads alone leave the version alone")

	_, err = d.ExecInTx(ctx, insert, "a", "/a")
	require.NoError(t, err)
	afterExec := read()
	assert.NotEqual(t, before, afterExec)

	require.NoError(t, d.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "b", RootPath: "/b", Tier: "TIER1_LOCAL_SCRATCH",
		})
		return err
	}))
	afterTx := read()
	assert.NotEqual(t, afterExec, afterTx)

	// Another process writing the same file.
	other, err := Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	_, err = other.ExecInTx(ctx, insert, "c", "/c")
	require.NoError(t, err)
	assert.NotEqual(t, afterTx, read())
}
