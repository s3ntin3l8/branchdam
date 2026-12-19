package db

import (
	"strings"
	"testing"
)

// TestHasLiveNodeByFastHashUsesIndex pins that the check-content fast-hash
// pre-screen (queries/media_nodes.sql HasLiveNodeByFastHash) is served by
// the partial indexes ix_media_nodes_fast_hash and
// ix_media_nodes_ingest_fast_hash rather than a media_nodes table scan:
// agents call it once per file on every card ingest.
//
// The query is hand-duplicated from internal/db/queries/media_nodes.sql
// (sqlcgen's constant is unexported). If its WHERE shape changes there,
// update it here too.
func TestHasLiveNodeByFastHashUsesIndex(t *testing.T) {
	database := openTestDB(t)
	const query = `SELECT CAST((
    EXISTS(
        SELECT 1
        FROM media_nodes m1
        WHERE m1.fast_hash = CAST(?1 AS TEXT)
          AND m1.lifecycle_state IN ('ACTIVE', 'HIDDEN')
          AND (CAST(?2 AS INTEGER) = 0
               OR m1.size_bytes = 0
               OR m1.size_bytes = CAST(?2 AS INTEGER))
    )
    OR EXISTS(
        SELECT 1
        FROM media_nodes m2
        WHERE m2.ingest_fast_hash = CAST(?1 AS TEXT)
          AND m2.lifecycle_state IN ('ACTIVE', 'HIDDEN')
          AND (CAST(?2 AS INTEGER) = 0
               OR m2.ingest_size_bytes IS NULL
               OR m2.ingest_size_bytes = 0
               OR m2.ingest_size_bytes = CAST(?2 AS INTEGER))
    )
) AS BOOLEAN) AS possible_match`

	rows, err := database.reader.Query("EXPLAIN QUERY PLAN "+query, "0123456789abcdef", int64(1024))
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
		plan.WriteString("; ")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}
	got := plan.String()
	if !strings.Contains(got, "ix_media_nodes_fast_hash") {
		t.Errorf("query plan does not use ix_media_nodes_fast_hash: %s", got)
	}
	if !strings.Contains(got, "ix_media_nodes_ingest_fast_hash") {
		t.Errorf("query plan does not use ix_media_nodes_ingest_fast_hash: %s", got)
	}
	if strings.Contains(got, "SCAN media_nodes") || strings.Contains(got, "SCAN m1") || strings.Contains(got, "SCAN m2") {
		t.Errorf("query plan falls back to a full table scan: %s", got)
	}
}

// TestHasTrashedNodeByFastHashUsesIndex pins the same for the trashed sibling
// (queries/media_nodes.sql HasTrashedNodeByFastHash): the existing partial
// indexes serve it, so no new index is needed. Hand-duplicated like the test
// above; keep both in step with the .sql.
func TestHasTrashedNodeByFastHashUsesIndex(t *testing.T) {
	database := openTestDB(t)
	const query = `SELECT CAST((
    EXISTS(
        SELECT 1
        FROM media_nodes m1
        WHERE m1.fast_hash = CAST(?1 AS TEXT)
          AND m1.lifecycle_state = 'TRASHED'
          AND NOT EXISTS (SELECT 1 FROM node_purges p1 WHERE p1.node_id = m1.id)
          AND (CAST(?2 AS INTEGER) = 0
               OR m1.size_bytes = 0
               OR m1.size_bytes = CAST(?2 AS INTEGER))
    )
    OR EXISTS(
        SELECT 1
        FROM media_nodes m2
        WHERE m2.ingest_fast_hash = CAST(?1 AS TEXT)
          AND m2.lifecycle_state = 'TRASHED'
          AND NOT EXISTS (SELECT 1 FROM node_purges p2 WHERE p2.node_id = m2.id)
          AND (CAST(?2 AS INTEGER) = 0
               OR m2.ingest_size_bytes IS NULL
               OR m2.ingest_size_bytes = 0
               OR m2.ingest_size_bytes = CAST(?2 AS INTEGER))
    )
) AS BOOLEAN) AS possible_match`

	rows, err := database.reader.Query("EXPLAIN QUERY PLAN "+query, "0123456789abcdef", int64(1024))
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
		plan.WriteString("; ")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate query plan: %v", err)
	}
	got := plan.String()
	if !strings.Contains(got, "ix_media_nodes_fast_hash") || !strings.Contains(got, "ix_media_nodes_ingest_fast_hash") {
		t.Errorf("query plan does not use both fast hash indexes: %s", got)
	}
	if strings.Contains(got, "SCAN media_nodes") || strings.Contains(got, "SCAN m1") || strings.Contains(got, "SCAN m2") {
		t.Errorf("query plan falls back to a full table scan: %s", got)
	}
}
