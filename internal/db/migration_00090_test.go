package db

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// Migration 00090 queues existing videos without a proxy, its view repeats
// mediatype.VideoExtensions, and it rolls back.
func TestMigration00090PreviewClips(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "clips.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 89); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE'), (2,'s','/s','TIER0_LOCAL_STAGING')`)
	add := func(id, location int, name, state string) {
		t.Helper()
		exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state)
 VALUES(?,?,?,?,?,?,?)`, id, name, location, "/a/"+name, name, filepath.Ext(name)[1:], state)
	}
	// ids 100+: one plain video per extension that mediatype calls video.
	var want []string
	for i, ext := range mediatype.VideoExtensions() {
		add(100+i, 1, "plain."+ext, "ACTIVE")
		if ext != "lrf" {
			want = append(want, "plain."+ext)
		}
	}
	add(1, 1, "upper.MP4", "HIDDEN")
	add(2, 1, "proxied.mp4", "ACTIVE")
	add(3, 1, "proxied.lrf", "ACTIVE")
	add(4, 1, "missing.mp4", "MISSING")
	add(5, 1, "trashed.mp4", "TRASHED")
	add(6, 2, "staged.mp4", "ACTIVE")
	add(7, 1, "photo.jpg", "ACTIVE")
	add(8, 1, "isproxy_master.mov", "ACTIVE")
	add(9, 1, "isproxy.mp4", "ACTIVE")
	exec(`INSERT INTO media_edges(source_node_id,target_node_id,relationship_type,confidence,tier,resolver,review_state)
 VALUES(2,3,'PROXY_OF',1,1,'test','AUTO_ACCEPTED'), (8,9,'PROXY_OF',1,1,'test','AUTO_ACCEPTED')`)
	want = append(want, "upper.MP4")

	if err := goose.UpTo(database, migrationsDir, 90); err != nil {
		t.Fatal(err)
	}
	rows, err := database.Query(`SELECT file_name FROM media_nodes WHERE preview_clip_state = 'PENDING'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("PENDING = %v, want %v", got, want)
	}

	if err := goose.DownTo(database, migrationsDir, 89); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 90); err != nil {
		t.Fatal(err)
	}
}
