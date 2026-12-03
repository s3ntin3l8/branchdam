package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// transcript_fts keeps one row per transcript node, rebuilt by the triggers
// from that node's segments. Deleting a segment must drop the row, and
// updating one in place must rebuild it: a delete-only update trigger would
// leave the corrected words unsearchable and the old ones indexed.
func TestMigration00073TranscriptFTSTriggers(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "transcriptfts.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 73); err != nil {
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
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.mov', '1.mov')`)
	exec(`INSERT INTO transcripts (node_id, model, stamp, state) VALUES (1, 'm', '1:1', 'DONE')`)
	exec(`INSERT INTO transcript_segments (node_id, start_ms, end_ms, text) VALUES
		(1, 0, 1000, 'hallo welt'),
		(1, 1000, 2000, 'zweiter satz'),
		(1, 2000, 3000, 'dritter satz')`)

	// A transcript write rebuilds the node's row from its segments, so terms
	// from different segments match the same document.
	exec(`UPDATE transcripts SET language = 'de' WHERE node_id = 1`)
	if count(`SELECT COUNT(*) FROM transcript_fts WHERE rowid = 1 AND transcript_fts MATCH 'hallo dritter'`) != 1 {
		t.Fatal("transcript write did not index all segments in one row")
	}

	// An in-place correction replaces the old words and keeps the neighbours.
	exec(`UPDATE transcript_segments SET text = 'korrigierter satz' WHERE node_id = 1 AND start_ms = 1000`)
	if count(`SELECT COUNT(*) FROM transcript_fts WHERE rowid = 1 AND transcript_fts MATCH 'zweiter'`) != 0 {
		t.Fatal("segment update left the old words indexed")
	}
	if count(`SELECT COUNT(*) FROM transcript_fts WHERE rowid = 1 AND transcript_fts MATCH 'korrigierter dritter'`) != 1 {
		t.Fatal("segment update did not rebuild the node's row")
	}

	exec(`DELETE FROM transcript_segments WHERE node_id = 1`)
	if count(`SELECT COUNT(*) FROM transcript_fts WHERE rowid = 1`) != 0 {
		t.Fatal("segment delete left a stale transcript row")
	}

	if err := goose.DownTo(database, migrationsDir, 72); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{"transcripts_fts_insert", "transcripts_fts_update", "transcript_segments_fts_delete", "transcript_segments_fts_update"} {
		if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?`, trigger) != 0 {
			t.Fatalf("Down left trigger %s", trigger)
		}
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('transcripts', 'transcript_segments', 'transcript_fts')`) != 0 {
		t.Fatal("Down left transcription tables")
	}
}
