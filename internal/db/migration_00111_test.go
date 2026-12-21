package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00111TranscriptFilterVersion(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "transcript_filter.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 110); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.mp4', '1.mp4')`,
		`INSERT INTO transcripts (node_id, model, stamp, state) VALUES (1, 'whisper', '100:10', 'DONE')`,
	} {
		if _, err := database.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	if err := goose.UpTo(database, migrationsDir, 111); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := database.QueryRow(`SELECT filter_version FROM transcripts WHERE node_id = 1`).Scan(&version); err != nil || version != 0 {
		t.Fatalf("legacy filter_version = %d, %v; want 0", version, err)
	}
	if err := goose.DownTo(database, migrationsDir, 110); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('transcripts') WHERE name = 'filter_version'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("filter_version columns after Down = %d, %v; want 0", count, err)
	}
	var state string
	if err := database.QueryRow(`SELECT state FROM transcripts WHERE node_id = 1`).Scan(&state); err != nil || state != "DONE" {
		t.Fatalf("legacy transcript after Down = %q, %v; want DONE", state, err)
	}
}
