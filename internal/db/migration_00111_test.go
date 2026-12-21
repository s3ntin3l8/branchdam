package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestMigration00111SummarySpeechRoundTrip(t *testing.T) {
	writer := openRawWriter(t, filepath.Join(t.TempDir(), "summary-speech.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	require.NoError(t, goose.SetDialect("sqlite3"))
	require.NoError(t, goose.UpTo(writer, migrationsDir, 110))
	exec := func(statement string) {
		t.Helper()
		_, err := writer.Exec(statement)
		require.NoError(t, err)
	}
	exec(`INSERT INTO storage_locations(id, name, root_path, tier)
		VALUES (1, 'archive', '/archive', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes(id, node_uuid, storage_location_id, file_path, file_name)
		VALUES (1, 'one', 1, '/archive/one.mov', 'one.mov'),
		       (2, 'two', 1, '/archive/two.mov', 'two.mov'),
		       (3, 'three', 1, '/archive/three.mov', 'three.mov')`)
	exec(`INSERT INTO transcript_summaries(node_id, summary, model, stamp, state, created_at)
		VALUES (1, 'Existing summary', 'model', 'stamp', 'DONE', 10),
		       (2, '', '', 'stamp', 'DELETED', 20)`)

	require.NoError(t, goose.UpTo(writer, migrationsDir, 111))
	var unchecked int
	require.NoError(t, writer.QueryRow("SELECT COUNT(*) FROM transcript_summaries WHERE speech_checked = 0").Scan(&unchecked))
	require.Equal(t, 2, unchecked)
	exec(`INSERT INTO transcript_summaries(node_id, stamp, state, error, speech_checked)
		VALUES (3, 'stamp', 'SKIPPED', 'too little speech', 1)`)
	require.NoError(t, goose.Down(writer, migrationsDir))
	_, err := writer.Exec("INSERT INTO transcript_summaries(node_id, stamp, state) VALUES (3, 'stamp', 'SKIPPED')")
	require.ErrorContains(t, err, "CHECK constraint failed")
	var count int
	require.NoError(t, writer.QueryRow("SELECT COUNT(*) FROM transcript_summaries").Scan(&count))
	require.Equal(t, 2, count)
	var summary string
	var createdAt int64
	require.NoError(t, writer.QueryRow("SELECT summary, created_at FROM transcript_summaries WHERE node_id = 1 AND state = 'DONE'").
		Scan(&summary, &createdAt))
	require.Equal(t, "Existing summary", summary)
	require.EqualValues(t, 10, createdAt)
	var state string
	require.NoError(t, writer.QueryRow("SELECT state FROM transcript_summaries WHERE node_id = 2").Scan(&state))
	require.Equal(t, "DELETED", state)
}
