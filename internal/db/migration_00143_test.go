package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestMigration00143ResolveRendersUpAndDownWithFilms(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "renders.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	require.NoError(t, goose.SetDialect("sqlite3"))
	require.NoError(t, goose.UpTo(database, migrationsDir, 142))
	_, err := database.Exec(`
		INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE');
		INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext,
			indexing_status, graph_status, lifecycle_state)
		VALUES (1, 'u', 1, '/a/film.mov', 'film.mov', 'mov', 'INDEXED_SHALLOW', 'UNLINKED', 'ACTIVE');
		INSERT INTO finals (node_id, rendered_at) VALUES (1, 5);`)
	require.NoError(t, err)

	for range 2 {
		require.NoError(t, goose.UpTo(database, migrationsDir, 143))
		_, err = database.Exec(`INSERT INTO resolve_renders (agent_id, scope_id, job_id, timeline_id, timeline_node_id,
			fast_hash, size_bytes, rendered_at, duration_seconds, media_file_paths)
			VALUES ('a', 's', 'j', 't', 1, 'h', 1, 1, 1, '[]')`)
		require.NoError(t, err)
		require.NoError(t, goose.DownTo(database, migrationsDir, 142))
	}
	var films int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM finals`).Scan(&films))
	require.Equal(t, 1, films)
}
