package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestListCaptureOffsetNeighboursUsesTimeIndex(t *testing.T) {
	database, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = database.Close() }()

	query := extractNamedQuery(t, "queries/capture_offset.sql", "ListCaptureOffsetNeighbours")
	for _, name := range []string{"instant", "window", "self_id", "max_rows"} {
		query = strings.ReplaceAll(query, "sqlc.arg('"+name+"')", ":"+name)
	}
	query = strings.ReplaceAll(query, "sqlc.narg('uploader')", ":uploader")
	rows, err := database.reader.Query("EXPLAIN QUERY PLAN "+query,
		sql.Named("instant", 1786142940),
		sql.Named("window", 21600),
		sql.Named("self_id", 1),
		sql.Named("uploader", 1),
		sql.Named("max_rows", 201),
	)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan query plan row: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}

	got := plan.String()
	t.Logf("query plan:\n%s", got)
	if !strings.Contains(got, "ix_media_nodes_corrected_time") {
		t.Errorf("query plan does not use ix_media_nodes_corrected_time:\n%s", got)
	}
	if !strings.Contains(got, "captured_at_corrected_unix>") || !strings.Contains(got, "captured_at_corrected_unix<") {
		t.Errorf("query plan does not range-scan captured_at_corrected_unix:\n%s", got)
	}
	if strings.Contains(got, "SCAN media_nodes") || strings.Contains(got, "SCAN n ") {
		t.Errorf("query plan falls back to full table scan of media_nodes:\n%s", got)
	}
}
