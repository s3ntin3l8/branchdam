package db

import (
	"context"
	"testing"
)

func TestSyncStillDecoderRequeuesSkippedHEIC(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	const undecodable = "image format not decodable (RAW and HEIC need exiftool for their embedded preview)"
	rows := []struct {
		id           int64
		ext, reason  string
		wantRequeued bool
	}{
		{1, "HEIC", undecodable, true},
		{2, "heif", undecodable, true},
		{3, "arw", undecodable, false},
		{4, "heic", "no text detected", false},
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.writer.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'l', '/l', 'PROJECTS')`)
	for _, r := range rows {
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext,
			indexing_status, graph_status, lifecycle_state)
			VALUES (?1, 'u' || ?1, 1, '/l/' || ?1, 'f', ?2, 'INDEXED_SHALLOW', 'UNLINKED', 'ACTIVE')`, r.id, r.ext)
		exec(`INSERT INTO face_scan_state (node_id, state, reason, model, stamp) VALUES (?1, 'SKIPPED', ?2, 'm', 's')`, r.id, r.reason)
		exec(`INSERT INTO clip_scan_state (node_id, state, reason, model, stamp) VALUES (?1, 'SKIPPED', ?2, 'm', 's')`, r.id, r.reason)
		exec(`INSERT INTO ocr_scans (node_id, state, error, stamp) VALUES (?1, 'SKIPPED', ?2, 's')`, r.id, r.reason)
	}

	for worker, table := range map[string]string{
		WorkerFaces: "face_scan_state", WorkerSmartSearch: "clip_scan_state", WorkerOCR: "ocr_scans",
	} {
		n, err := SyncStillDecoder(ctx, database, worker, "v2")
		if err != nil || n != 2 {
			t.Fatalf("%s: SyncStillDecoder = %d, %v; want 2", worker, n, err)
		}
		for _, r := range rows {
			var stamp string
			if err := database.writer.QueryRowContext(ctx, `SELECT stamp FROM `+table+` WHERE node_id = ?1`, r.id).Scan(&stamp); err != nil {
				t.Fatal(err)
			}
			if requeued := stamp == ""; requeued != r.wantRequeued {
				t.Errorf("%s node %d: requeued = %v, want %v", worker, r.id, requeued, r.wantRequeued)
			}
		}
		// The same decoder again leaves later skips alone.
		exec(`UPDATE ` + table + ` SET stamp = 's'`)
		if n, err := SyncStillDecoder(ctx, database, worker, "v2"); err != nil || n != 0 {
			t.Errorf("%s: second SyncStillDecoder = %d, %v; want 0", worker, n, err)
		}
	}
	if _, err := database.Reader.GetWorkerFingerprint(ctx, WorkerOCR+":stillDecoder"); err != nil {
		t.Errorf("stored fingerprint: %v", err)
	}
}
