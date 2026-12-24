package db

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00097 recovers the ingest hash of nodes the server rewrote before
// 00083 existed, from the collision-renamed copy the re-offer produced.
func TestMigration00097BackfillsIngestHashFromCollisionCopies(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "backfill-ingest.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 96); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	h := func(c string) string { return strings.Repeat(c, 64) }
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)

	// node inserts a live node; rewritten nodes have mtime_unix after created_at.
	node := func(id int, dir, name, hash, agent string, created, mtime int64, state string) {
		t.Helper()
		var full any
		if hash != "" {
			full = hash
		}
		exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,full_hash,lifecycle_state,created_at,mtime_unix)
		      VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, "uuid-"+name+"-"+dir, 1, "/a/"+dir+"/"+name, name, strings.ToLower(filepath.Ext(name)[1:]), full, state, created, mtime)
		exec(`INSERT INTO node_creators(node_uuid,agent_id) VALUES(?,?)`, "uuid-"+name+"-"+dir, agent)
	}
	// Rewritten LRF with its collision copy: the pair the issue describes.
	node(1, "d", "DJI_0620_D.LRF", "", "pc", 100, 200, "ACTIVE")
	node(2, "d", "DJI_0620_D_1.LRF", h("a"), "pc", 300, 300, "ACTIVE")
	// Two-digit suffix, and an unrewritten sibling (mtime == created_at).
	node(3, "d", "DJI_0072_D.LRF", h("b"), "pc", 100, 200, "ACTIVE")
	node(4, "d", "DJI_0072_D_12.LRF", h("c"), "pc", 300, 300, "ACTIVE")
	node(5, "d", "keep.jpg", "", "pc", 100, 100, "ACTIVE")
	node(6, "d", "keep_1.jpg", h("d"), "pc", 300, 300, "ACTIVE")
	// No sibling at all.
	node(7, "d", "DSC_1.JPG", h("e"), "pc", 300, 300, "ACTIVE")
	// Another device, another directory, a trashed copy and a 3-digit suffix.
	node(8, "d", "other.jpg", "", "pc", 100, 200, "ACTIVE")
	node(9, "d", "other_1.jpg", h("f"), "phone", 300, 300, "ACTIVE")
	node(10, "e", "dir.jpg", "", "pc", 100, 200, "ACTIVE")
	node(11, "d", "dir_1.jpg", h("1"), "pc", 300, 300, "ACTIVE")
	node(12, "d", "gone.jpg", "", "pc", 100, 200, "ACTIVE")
	node(13, "d", "gone_1.jpg", h("2"), "pc", 300, 300, "TRASHED")
	node(14, "d", "big.jpg", "", "pc", 100, 200, "ACTIVE")
	node(15, "d", "big_123.jpg", h("3"), "pc", 300, 300, "ACTIVE")
	// A copy whose hash the rehash worker disproved is not recovered.
	node(16, "d", "bad.jpg", "", "pc", 100, 200, "ACTIVE")
	node(17, "d", "bad_1.jpg", h("4"), "pc", 300, 300, "ACTIVE")
	exec(`INSERT INTO full_hash_provenance(node_id,full_hash,source,rehash_state) VALUES(17,?,'AGENT','MISMATCH')`, h("4"))

	if err := goose.UpTo(database, migrationsDir, 97); err != nil {
		t.Fatal(err)
	}

	ingest := func(id int) string {
		t.Helper()
		var got sql.NullString
		if err := database.QueryRow(`SELECT ingest_full_hash FROM media_nodes WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got.String
	}
	if got := ingest(1); got != h("a") {
		t.Errorf("rewritten DJI_0620_D.LRF ingest hash = %q, want its _1 copy's hash", got)
	}
	if got := ingest(3); got != h("c") {
		t.Errorf("two-digit suffix: ingest hash = %q, want the _12 copy's hash", got)
	}
	for _, id := range []int{2, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17} {
		if got := ingest(id); got != "" {
			t.Errorf("node %d got ingest hash %q, want none", id, got)
		}
	}
	// Nothing is trashed or re-hashed.
	var live int
	if err := database.QueryRow(`SELECT count(*) FROM media_nodes WHERE lifecycle_state = 'ACTIVE'`).Scan(&live); err != nil || live != 16 {
		t.Errorf("active nodes = %d (%v), want 16", live, err)
	}
	var fh sql.NullString
	if err := database.QueryRow(`SELECT full_hash FROM media_nodes WHERE id = 1`).Scan(&fh); err != nil || fh.Valid {
		t.Errorf("rewritten node full_hash = %v (%v), want it left NULL", fh, err)
	}
}

// migrate reports how many nodes 00097 recovered, once, on the run that applied
// it, and trashes nothing.
func TestMigrateReportsIngestHashBackfillCount(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "backfill-count.db"))
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 96); err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(nil)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	node := func(id int, name, hash string, created, mtime int64) {
		t.Helper()
		var full any
		if hash != "" {
			full = hash
		}
		uuid := "uuid-" + name
		exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,full_hash,lifecycle_state,created_at,mtime_unix)
		      VALUES(?,?,1,?,?,?,?,'ACTIVE',?,?)`,
			id, uuid, "/a/d/"+name, name, "jpg", full, created, mtime)
		exec(`INSERT INTO node_creators(node_uuid,agent_id) VALUES(?,'pc')`, uuid)
	}
	node(1, "a.jpg", "", 100, 200)
	node(2, "a_1.jpg", strings.Repeat("a", 64), 300, 300)
	node(3, "b.jpg", "", 100, 200)
	node(4, "b_2.jpg", strings.Repeat("b", 64), 300, 300)
	node(5, "c.jpg", "", 100, 100) // not rewritten: stays unrecovered

	got, _, err := migrate(context.Background(), database, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Errorf("recovered = %d, want 2", got)
	}
	var active int
	if err := database.QueryRow(`SELECT count(*) FROM media_nodes WHERE lifecycle_state = 'ACTIVE'`).Scan(&active); err != nil || active != 5 {
		t.Errorf("active nodes = %d (%v), want 5", active, err)
	}
	// A second start applies nothing and reports nothing.
	if got, _, err := migrate(context.Background(), database, "", 0); err != nil || got != -1 {
		t.Errorf("second migrate = %d, %v; want -1, nil", got, err)
	}
}

// Open logs the recovered count once, on the startup that applied 00097 to an
// existing database, and stays quiet on the next start and on a fresh install.
func TestOpenLogsIngestHashBackfillCount(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	// Fresh database: nothing to recover, nothing logged.
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	d, err := Open(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	if strings.Contains(buf.String(), "nodes_recovered") {
		t.Errorf("fresh install logged a recovered count: %s", buf.String())
	}

	// Existing database at version 96 with one recoverable pair.
	path := filepath.Join(t.TempDir(), "upgrade.db")
	raw := openRawWriter(t, path)
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(raw, migrationsDir, 96); err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(nil)
	for _, q := range []string{
		`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,full_hash,lifecycle_state,created_at,mtime_unix)
		 VALUES(1,'u1',1,'/a/d/a.jpg','a.jpg','jpg',NULL,'ACTIVE',100,200)`,
		`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,full_hash,lifecycle_state,created_at,mtime_unix)
		 VALUES(2,'u2',1,'/a/d/a_1.jpg','a_1.jpg','jpg','` + strings.Repeat("a", 64) + `','ACTIVE',300,300)`,
		`INSERT INTO node_creators(node_uuid,agent_id) VALUES('u1','pc')`,
		`INSERT INTO node_creators(node_uuid,agent_id) VALUES('u2','pc')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = raw.Close()

	buf.Reset()
	d, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	if !strings.Contains(buf.String(), "nodes_recovered=1") {
		t.Errorf("upgrade log = %q, want nodes_recovered=1", buf.String())
	}

	buf.Reset()
	d, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	if strings.Contains(buf.String(), "nodes_recovered") {
		t.Errorf("second Open logged a recovered count: %s", buf.String())
	}
}
