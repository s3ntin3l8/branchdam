package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// ocr_fts keeps one row per scanned node, rebuilt by the triggers from that
// node's lines. Deleting a line must drop the row, and updating one in
// place must rebuild it: a delete-only update trigger would leave the
// corrected words unsearchable and the old ones indexed.
func TestMigration00075OcrFTSTriggers(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "ocrfts.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 75); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := database.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}

	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.mp4', '1.mp4')`)
	exec(`INSERT INTO ocr_scans (node_id, stamp, state) VALUES (1, '1:1', 'DONE')`)
	exec(`INSERT INTO ocr_lines (node_id, frame_ms, text, confidence) VALUES
		(1, 0, 'harbor street', 0.9),
		(1, 1000, 'second sign', 0.8),
		(1, 2000, 'third line', 0.7)`)

	// A scan write rebuilds the node's row from its lines, so terms from
	// different frames match the same document.
	exec(`UPDATE ocr_scans SET error = '' WHERE node_id = 1`)
	if count(`SELECT COUNT(*) FROM ocr_fts WHERE rowid = 1 AND ocr_fts MATCH 'harbor third'`) != 1 {
		t.Fatal("ocr scan write did not index all lines in one row")
	}

	// An in-place correction replaces the old words and keeps the neighbours.
	exec(`UPDATE ocr_lines SET text = 'corrected sign' WHERE node_id = 1 AND frame_ms = 1000`)
	if count(`SELECT COUNT(*) FROM ocr_fts WHERE rowid = 1 AND ocr_fts MATCH 'second'`) != 0 {
		t.Fatal("line update left the old words indexed")
	}
	if count(`SELECT COUNT(*) FROM ocr_fts WHERE rowid = 1 AND ocr_fts MATCH 'corrected third'`) != 1 {
		t.Fatal("line update did not rebuild the node's row")
	}

	exec(`DELETE FROM ocr_lines WHERE node_id = 1`)
	if count(`SELECT COUNT(*) FROM ocr_fts WHERE rowid = 1`) != 0 {
		t.Fatal("line delete left a stale OCR row")
	}

	if err := goose.DownTo(database, migrationsDir, 73); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{"ocr_scans_fts_insert", "ocr_scans_fts_update", "ocr_lines_fts_delete", "ocr_lines_fts_update"} {
		if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?`, trigger) != 0 {
			t.Fatalf("Down left trigger %s", trigger)
		}
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('ocr_scans', 'ocr_lines', 'ocr_fts')`) != 0 {
		t.Fatal("Down left OCR tables")
	}
}
