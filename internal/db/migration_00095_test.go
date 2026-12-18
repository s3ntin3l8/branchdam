package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigration00095CanonicalCameraModel rewrites the DJI model pairs, keeps
// the file's own value as internal:camera_model_raw, leaves other rows alone,
// moves a per-camera clock offset to the canonical key, and is harmless to
// run again.
func TestMigration00095CanonicalCameraModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "camera-model.db")
	writerDB := openRawWriter(t, path)
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(writerDB, migrationsDir, 94); err != nil {
		t.Fatalf("up to 94: %v", err)
	}
	type seed struct{ make, model, upload string }
	seeds := []seed{
		{"DJI", "PP-101", "PP-101"},
		{"DJI", "OsmoPocket3", ""},
		{"DJI", "AC003", ""},
		{"DJI", "OsmoAction4", ""},
		{"DJI", "Mini4 Pro", ""},
		{"DJI", "NEO2", ""},
		{"DJI", "Mavic 3", ""},    // unknown DJI model
		{"Sony", "AC003", "NEO2"}, // other make, same string
		{"Canon", "Canon EOS R5", ""},
		{"", "PP-101", ""}, // no make recorded
	}
	if _, err := writerDB.Exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'media', '/media', 'TIER1_LOCAL_SCRATCH')`); err != nil {
		t.Fatal(err)
	}
	for i, s := range seeds {
		id := i + 1
		if _, err := writerDB.Exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, camera_make, camera_model, upload_camera_model)
			VALUES (?, ?, 1, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''))`,
			id, "018f0000-0000-7000-8000-0000000000"+string(rune('a'+i))+"0", "/media/f"+string(rune('a'+i)), "f"+string(rune('a'+i)), s.make, s.model, s.upload); err != nil {
			t.Fatalf("seed %d: %v", id, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO camera_clock_offsets (camera, offset_seconds) VALUES ('PP-101', 3600), ('OsmoAction4', 60), ('AC003', 120), ('SN-1', 5)`,
		`INSERT INTO pending_camera_clock_offsets (camera) VALUES ('PP-101')`,
	} {
		if _, err := writerDB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}

	check := func(label string) {
		t.Helper()
		want := []struct{ model, upload, raw string }{
			{"Osmo Pocket 3", "Osmo Pocket 3", "PP-101"},
			{"Osmo Pocket 3", "", "OsmoPocket3"},
			{"Osmo Action 4", "", "AC003"},
			{"Osmo Action 4", "", "OsmoAction4"},
			{"Mini 4 Pro", "", "Mini4 Pro"},
			{"Neo 2", "", "NEO2"},
			{"Mavic 3", "", ""},
			{"AC003", "NEO2", ""},
			{"Canon EOS R5", "", ""},
			{"PP-101", "", ""},
		}
		for i, w := range want {
			var model string
			var upload sql.NullString
			if err := writerDB.QueryRow(`SELECT camera_model, upload_camera_model FROM media_nodes WHERE id = ?`, i+1).Scan(&model, &upload); err != nil {
				t.Fatal(err)
			}
			var raw sql.NullString
			err := writerDB.QueryRow(`SELECT value FROM node_metadata WHERE node_id = ? AND source = 'internal' AND key = 'internal:camera_model_raw'`, i+1).Scan(&raw)
			if err != nil && err != sql.ErrNoRows {
				t.Fatal(err)
			}
			if model != w.model || upload.String != w.upload || raw.String != w.raw {
				t.Errorf("%s: node %d = (%q, %q, raw %q), want (%q, %q, raw %q)", label, i+1, model, upload.String, raw.String, w.model, w.upload, w.raw)
			}
		}
		offsets := map[string]int{}
		rows, err := writerDB.Query(`SELECT camera, offset_seconds FROM camera_clock_offsets`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c string
			var o int
			if err := rows.Scan(&c, &o); err != nil {
				t.Fatal(err)
			}
			offsets[c] = o
		}
		if len(offsets) != 3 || offsets["Osmo Pocket 3"] != 3600 || offsets["SN-1"] != 5 || offsets["PP-101"] != 0 {
			t.Errorf("%s: clock offsets = %v", label, offsets)
		}
		if offsets["Osmo Action 4"] != 60 && offsets["Osmo Action 4"] != 120 {
			t.Errorf("%s: Osmo Action 4 offset = %d, want one of the two configured", label, offsets["Osmo Action 4"])
		}
		var pending int
		if err := writerDB.QueryRow(`SELECT count(*) FROM pending_camera_clock_offsets WHERE camera IN ('Osmo Pocket 3', 'Osmo Action 4') AND after_id = 0`).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending != 2 {
			t.Errorf("%s: %d renamed cameras queued for re-projection, want 2", label, pending)
		}
		if err := writerDB.QueryRow(`SELECT count(*) FROM pending_camera_clock_offsets WHERE camera = 'PP-101'`).Scan(&pending); err != nil || pending != 0 {
			t.Errorf("%s: raw pending row left (%d, %v)", label, pending, err)
		}
	}

	if err := goose.UpTo(writerDB, migrationsDir, 95); err != nil {
		t.Fatalf("up to 95: %v", err)
	}
	check("first run")

	// Run the Up statements again: nothing changes and nothing duplicates.
	body, err := migrationsFS.ReadFile(migrationsDir + "/00095_canonical_camera_model.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimPrefix(strings.SplitN(string(body), "-- +goose Down", 2)[0], "-- +goose Up")
	if _, err := writerDB.Exec(up); err != nil {
		t.Fatalf("second run: %v", err)
	}
	check("second run")

	// Down puts the file's own model back and drops the raw rows.
	if err := goose.DownTo(writerDB, migrationsDir, 94); err != nil {
		t.Fatalf("down: %v", err)
	}
	var model string
	if err := writerDB.QueryRow(`SELECT camera_model FROM media_nodes WHERE id = 2`).Scan(&model); err != nil || model != "OsmoPocket3" {
		t.Errorf("after down camera_model = %q (%v), want OsmoPocket3", model, err)
	}
}
