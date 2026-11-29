package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestMigration00050PeopleFTSRoundTrip(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "people.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	require.NoError(t, goose.SetDialect("sqlite3"))
	require.NoError(t, goose.UpTo(database, migrationsDir, 49))
	exec := func(statement string) { t.Helper(); _, err := database.Exec(statement); require.NoError(t, err) }
	count := func(match string) int {
		t.Helper()
		var n int
		require.NoError(t, database.QueryRow(`SELECT count(*) FROM media_nodes_fts WHERE media_nodes_fts MATCH ?`, match).Scan(&n))
		return n
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'archive', '/archive', 'TIER2_EXPORTS')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'node-1', 1, '/archive/plain.jpg', 'plain.jpg')`)
	exec(`INSERT INTO node_locations (node_id, lat, lon, source, city, geocoder_version) VALUES (1, 1, 1, 'exif', 'Lisbon', 1)`)
	require.NoError(t, goose.UpTo(database, migrationsDir, 50))
	require.Equal(t, 1, count("lisbon"))
	exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Alice', 'immich')`)
	require.Equal(t, 1, count("alice"))
	exec(`UPDATE node_people SET person_name = 'Alicia' WHERE node_id = 1`)
	require.Equal(t, 0, count("alice"))
	require.Equal(t, 1, count("alicia"))
	exec(`DELETE FROM node_people WHERE node_id = 1`)
	require.Equal(t, 0, count("alicia"))
	// Every pre-existing trigger must still refresh the new view.
	exec(`UPDATE node_locations SET city = 'Sintra' WHERE node_id = 1`)
	require.Equal(t, 1, count("sintra"))
	for _, statement := range []string{
		`INSERT INTO node_people (node_id, person_name, source) VALUES (1, '', 'immich')`,
		`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Alice', 'machine')`,
		`INSERT INTO node_people (node_id, person_name, source) VALUES (99, 'Alice', 'immich')`,
	} {
		_, err := database.Exec(statement)
		require.Error(t, err)
	}
	exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Alice', 'immich')`)
	_, err := database.Exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Alice', 'user')`)
	require.Error(t, err)
	require.NoError(t, goose.DownTo(database, migrationsDir, 49))
	require.Equal(t, 0, count("alice"))
	require.Equal(t, 1, count("sintra"))
	exec(`UPDATE node_locations SET city = 'Berlin' WHERE node_id = 1`)
	require.Equal(t, 1, count("berlin"))
	exec(`UPDATE media_nodes SET file_name = 'afterdown.jpg' WHERE id = 1`)
	require.Equal(t, 1, count("afterdown"))
	var tables int
	require.NoError(t, database.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('node_people','node_people_hidden')`).Scan(&tables))
	require.Zero(t, tables)
	require.NoError(t, goose.UpTo(database, migrationsDir, 50))
	require.Equal(t, 1, count("berlin"))
}
