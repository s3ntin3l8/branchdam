package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00094 adds nullable REAL attitude-angle columns to node_tracks
// while preserving existing rows with NULL angles, and rolls back cleanly.
func TestMigration00094NodeTracksAngles(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "node-tracks-angles.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 93); err != nil {
		t.Fatal(err)
	}

	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state)
 VALUES(1,'uuid-1',1,'/a/DJI_0001.mp4','DJI_0001.mp4','mp4','ACTIVE')`)
	exec(`INSERT INTO node_tracks(node_id,t_ms,lat,lon,alt_rel,alt_abs) VALUES(1,500,30.3351,-81.6555,12.5,-25.0)`)

	if err := goose.UpTo(database, migrationsDir, 94); err != nil {
		t.Fatal(err)
	}

	var lat, lon float64
	var altRel, altAbs, roll, pitch, yaw, gPitch, gYaw, gRoll sql.NullFloat64
	if err := database.QueryRow(`
		SELECT lat, lon, alt_rel, alt_abs, roll, pitch, yaw, gimbal_pitch, gimbal_yaw, gimbal_roll
		FROM node_tracks WHERE node_id = 1 AND t_ms = 500`,
	).Scan(&lat, &lon, &altRel, &altAbs, &roll, &pitch, &yaw, &gPitch, &gYaw, &gRoll); err != nil {
		t.Fatalf("query existing row: %v", err)
	}
	if lat != 30.3351 || lon != -81.6555 || !altRel.Valid || altRel.Float64 != 12.5 || !altAbs.Valid || altAbs.Float64 != -25.0 {
		t.Fatalf("existing row mutated: lat=%v lon=%v altRel=%+v altAbs=%+v", lat, lon, altRel, altAbs)
	}
	for name, col := range map[string]sql.NullFloat64{
		"roll": roll, "pitch": pitch, "yaw": yaw,
		"gimbal_pitch": gPitch, "gimbal_yaw": gYaw, "gimbal_roll": gRoll,
	} {
		if col.Valid {
			t.Errorf("existing row %s = %v, want NULL", name, col.Float64)
		}
	}

	if err := goose.DownTo(database, migrationsDir, 93); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT lat, lon FROM node_tracks WHERE node_id = 1 AND t_ms = 500`).Scan(&lat, &lon); err != nil {
		t.Fatalf("query row after down: %v", err)
	}
}
