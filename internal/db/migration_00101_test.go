package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00101 adds the transcripts.words_requested/words_returned columns
// (existing rows keep every other value and read 0, so none looks like it
// asked for words) and the transcript_words table with a RESTRICT foreign
// key and no trigger. Down removes all of it again.
func TestMigration00101TranscriptWords(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "transcript-words.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 100); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`PRAGMA foreign_keys = ON`)
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state)
 VALUES(1,'u1',1,'/a/f.mp4','f.mp4','mp4','ACTIVE')`)
	exec(`INSERT INTO transcripts(node_id,language,model,stamp,state,attempts) VALUES(1,'german','m','1:2','DONE',0)`)
	exec(`INSERT INTO transcript_segments(node_id,start_ms,end_ms,text) VALUES(1,0,1000,'Hallo Welt')`)

	if err := goose.UpTo(database, migrationsDir, 101); err != nil {
		t.Fatal(err)
	}
	var language, model, state string
	var requested, returned int
	if err := database.QueryRow(`SELECT language, model, state, words_requested, words_returned FROM transcripts WHERE node_id = 1`).
		Scan(&language, &model, &state, &requested, &returned); err != nil {
		t.Fatal(err)
	}
	if language != "german" || model != "m" || state != "DONE" || requested != 0 || returned != 0 {
		t.Errorf("existing row = %q %q %q %d %d, want it unchanged with both flags 0", language, model, state, requested, returned)
	}
	var segments int
	if err := database.QueryRow(`SELECT count(*) FROM transcript_segments`).Scan(&segments); err != nil || segments != 1 {
		t.Errorf("segments = %d (%v), want 1", segments, err)
	}
	var ftsRows int
	if err := database.QueryRow(`SELECT count(*) FROM transcript_fts`).Scan(&ftsRows); err != nil {
		t.Fatal(err)
	}

	exec(`INSERT INTO transcript_words(node_id,start_ms,end_ms,word) VALUES(1,0,500,'Hallo')`)
	// Words are not in the FTS index, and the FK is RESTRICT.
	var after int
	if err := database.QueryRow(`SELECT count(*) FROM transcript_fts`).Scan(&after); err != nil || after != ftsRows {
		t.Errorf("FTS rows = %d (%v), want %d: words must not be indexed", after, err, ftsRows)
	}
	if _, err := database.Exec(`INSERT INTO transcript_words(node_id,start_ms,end_ms,word) VALUES(999,0,1,'x')`); err == nil {
		t.Error("a word for a missing node was accepted")
	}
	if _, err := database.Exec(`DELETE FROM media_nodes WHERE id = 1`); err == nil {
		t.Error("a node with words was deleted: the FK must be RESTRICT")
	}
	var triggers int
	if err := database.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='trigger' AND tbl_name='transcript_words'`).Scan(&triggers); err != nil || triggers != 0 {
		t.Errorf("triggers on transcript_words = %d (%v), want none", triggers, err)
	}

	if err := goose.DownTo(database, migrationsDir, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`SELECT words_requested FROM transcripts`); err == nil {
		t.Error("words_requested still exists after Down")
	}
	if _, err := database.Exec(`SELECT 1 FROM transcript_words`); err == nil {
		t.Error("transcript_words still exists after Down")
	}
}
