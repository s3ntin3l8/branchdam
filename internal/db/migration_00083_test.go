package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00083AddsIngestFullHash(t *testing.T) {
	writerDB := openRawWriter(t, filepath.Join(t.TempDir(), "ingest-full-hash.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(writerDB, migrationsDir, 82); err != nil {
		t.Fatalf("migrate to 82: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes (node_uuid, storage_location_id, file_path, file_name, file_ext, size_bytes, mtime_unix)
		 VALUES ('018f0000-0000-7000-8000-000000000001', 1, '/a/x.jpg', 'x.jpg', 'jpg', 1, 1)`,
	} {
		if _, err := writerDB.Exec(stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := goose.Up(writerDB, migrationsDir); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	var got sql.NullString
	if err := writerDB.QueryRow(`SELECT ingest_full_hash FROM media_nodes`).Scan(&got); err != nil {
		t.Fatalf("read ingest_full_hash: %v", err)
	}
	if got.Valid {
		t.Errorf("existing row ingest_full_hash = %q, want NULL", got.String)
	}
	if _, err := writerDB.Exec(`UPDATE media_nodes SET ingest_full_hash = 'short'`); err == nil {
		t.Error("a hash that is not 64 characters was accepted")
	}
}
