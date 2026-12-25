package db

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The reverse spatial-temporal lookups run for every ingested parent, so each
// must stay a range search of its (camera, capture time) index.
func TestTier3ReverseCandidateQueryPlans(t *testing.T) {
	database := openTestDB(t)
	queries := parseSQLQueries(t, filepath.Join("queries", "spatial_temporal.sql"))
	argRe := regexp.MustCompile(`sqlc\.arg\([a-z_]+\)`)

	for name, index := range map[string]string{
		"ListTier3ReverseCandidatesBySerial": "ix_media_nodes_camera_corrected_time",
		"ListTier3ReverseCandidatesByModel":  "ix_media_nodes_model_corrected_time",
	} {
		plan := queryPlan(t, database, argRe.ReplaceAllString(queries[name], "1"))
		require.Contains(t, plan, "SEARCH media_nodes USING INDEX "+index, name)
	}
}

func queryPlan(t *testing.T, database *DB, query string) string {
	t.Helper()
	rows, err := database.reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan.WriteString(detail + "; ")
	}
	require.NoError(t, rows.Err())
	return plan.String()
}
