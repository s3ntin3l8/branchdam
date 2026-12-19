package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00098 adds the nullable capture_utc_offset_min column, queues every
// dated node for the offset pass, exposes the node's own position through
// v_node_first_hand_position and the offset through v_node_date_groups. Down
// removes all of it again.
func TestMigration00098CaptureUTCOffset(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "capture-offset.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 97); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	for i := 1; i <= 4; i++ {
		var captured any
		if i != 4 {
			captured = 1_700_000_000 + i
		}
		exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state,captured_at_unix)
 VALUES(?,?,1,?,?,'jpg','ACTIVE',?)`, i, "uuid-"+string(rune('0'+i)), "/a/f"+string(rune('0'+i))+".jpg", "f"+string(rune('0'+i))+".jpg", captured)
	}
	// Node 1 has an EXIF fix, node 2 a (0, 0) "no fix".
	exec(`INSERT INTO node_metadata(node_id,source,key,value) VALUES
 (1,'exiftool','Composite:GPSLatitude','-7.9'),(1,'exiftool','Composite:GPSLongitude','112.9'),
 (2,'exiftool','Composite:GPSLatitude','0'),(2,'exiftool','Composite:GPSLongitude','0')`)

	if err := goose.UpTo(database, migrationsDir, 98); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := database.QueryRow(`SELECT count(*) FROM pending_capture_offset`).Scan(&queued); err != nil || queued != 3 {
		t.Errorf("queued = %d (%v), want the 3 dated nodes", queued, err)
	}
	var withOffset int
	if err := database.QueryRow(`SELECT count(*) FROM media_nodes WHERE capture_utc_offset_min IS NOT NULL`).Scan(&withOffset); err != nil || withOffset != 0 {
		t.Errorf("offsets = %d (%v), want every node NULL", withOffset, err)
	}
	var pos int
	if err := database.QueryRow(`SELECT count(*) FROM v_node_first_hand_position`).Scan(&pos); err != nil || pos != 1 {
		t.Errorf("first-hand positions = %d (%v), want only node 1", pos, err)
	}
	exec(`UPDATE media_nodes SET capture_utc_offset_min = 420 WHERE id = 1`)
	var off any
	if err := database.QueryRow(`SELECT offset_seconds FROM v_node_date_groups WHERE node_id = 1`).Scan(&off); err != nil || off != int64(25200) {
		t.Errorf("group offset_seconds = %v (%v), want 25200", off, err)
	}
	if err := database.QueryRow(`SELECT offset_seconds FROM v_node_date_groups WHERE node_id = 2`).Scan(&off); err != nil || off != nil {
		t.Errorf("group offset_seconds of an unresolved node = %v (%v), want NULL", off, err)
	}
	if err := goose.DownTo(database, migrationsDir, 97); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`SELECT capture_utc_offset_min FROM media_nodes`); err == nil {
		t.Error("capture_utc_offset_min still exists after Down")
	}
}
