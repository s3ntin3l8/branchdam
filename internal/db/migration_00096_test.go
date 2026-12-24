package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00096 expires the pending location suggestions of frame-set
// frames (they take the first frame's location) and leaves the first frame's
// own suggestion, other nodes' and decided ones alone.
func TestMigration00096ExpiresFrameSuggestions(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "frame-suggestions.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 95); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	// 1 anchor, 2 and 3 frames (3 has a REJECTED-suggestion), 4 plain node,
	// 5 frame behind an unreviewed edge.
	for i := 1; i <= 5; i++ {
		exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state)
 VALUES(?,?,1,?,?,'jpg','ACTIVE')`, i, "uuid-"+string(rune('0'+i)), "/a/f"+string(rune('0'+i))+".jpg", "f"+string(rune('0'+i))+".jpg")
	}
	exec(`INSERT INTO media_edges(source_node_id,target_node_id,relationship_type,confidence,tier,review_state,resolver,is_active)
 VALUES(1,2,'FRAME_OF',0.9,1,'AUTO_ACCEPTED','frame_set',1),
       (1,3,'FRAME_OF',0.9,1,'AUTO_ACCEPTED','frame_set',1),
       (1,5,'FRAME_OF',0.5,1,'NEEDS_REVIEW','frame_set',1)`)
	exec(`INSERT INTO users(id,external_uid,auth_provider,username,is_admin,created_at,created_by,source) VALUES(1,'u','local','u',1,1,'t','forward-jit')`)
	exec(`INSERT INTO node_location_suggestions(id,node_id,lat,lon,basis_node_id,state) VALUES
 (1,1,1,1,4,'NEEDS_REVIEW'),(2,2,1,1,4,'NEEDS_REVIEW'),(4,4,1,1,1,'NEEDS_REVIEW'),(5,5,1,1,4,'NEEDS_REVIEW')`)
	exec(`INSERT INTO node_location_suggestions(id,node_id,lat,lon,basis_node_id,state,reviewed_by_user_id,reviewed_at)
 VALUES(3,3,1,1,4,'REJECTED',1,100)`)

	if err := goose.UpTo(database, migrationsDir, 96); err != nil {
		t.Fatal(err)
	}
	expired := map[int]bool{}
	rows, err := database.Query(`SELECT id, expired_at IS NOT NULL FROM node_location_suggestions`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int
		var e bool
		if err := rows.Scan(&id, &e); err != nil {
			t.Fatal(err)
		}
		expired[id] = e
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[int]bool{1: false, 2: true, 3: false, 4: false, 5: false}
	for id, w := range want {
		if expired[id] != w {
			t.Errorf("suggestion %d expired = %v, want %v", id, expired[id], w)
		}
	}
	var state string
	if err := database.QueryRow(`SELECT state FROM node_location_suggestions WHERE id = 2`).Scan(&state); err != nil || state != "NEEDS_REVIEW" {
		t.Errorf("expired suggestion state = %q (%v), want NEEDS_REVIEW", state, err)
	}
	if err := goose.DownTo(database, migrationsDir, 95); err != nil {
		t.Fatal(err)
	}
}
