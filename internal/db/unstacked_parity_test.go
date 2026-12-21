package db

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func parseSQLQueries(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(string(raw), "\n")
	out := make(map[string]string)
	var curName string
	var curBuf strings.Builder
	for _, line := range lines {
		if strings.HasPrefix(line, "-- name: ") {
			if curName != "" {
				out[curName] = curBuf.String()
			}
			fields := strings.Fields(strings.TrimPrefix(line, "-- name: "))
			require.NotEmpty(t, fields, "bad -- name line: %q", line)
			curName = fields[0]
			curBuf.Reset()
		}
		if curName != "" {
			curBuf.WriteString(line)
			curBuf.WriteByte('\n')
		}
	}
	if curName != "" {
		out[curName] = curBuf.String()
	}
	return out
}

func stripSQLCommentsAndWhitespace(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if idx := strings.Index(line, "--"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// extractFilterWhere extracts the main WHERE filter predicate from either a
// stacked query (inside the filtered CTE, ending at LIMIT -1) or an unstacked
// query (ending at ORDER BY or the trailing semicolon).
func extractFilterWhere(t *testing.T, name, body string) string {
	t.Helper()
	clean := stripSQLCommentsAndWhitespace(body)

	// Stacked queries have `filtered AS (` ... `WHERE ... LIMIT -1 )`.
	if idx := strings.Index(clean, "filtered AS ("); idx >= 0 {
		sub := clean[idx:]
		wIdx := strings.Index(sub, "\nWHERE ")
		if wIdx < 0 {
			wIdx = strings.Index(sub, "WHERE ")
		}
		require.GreaterOrEqual(t, wIdx, 0, "WHERE not found in stacked %s", name)
		sub = sub[wIdx:]
		endIdx := strings.Index(sub, "\nLIMIT -1\n)")
		require.Greater(t, endIdx, 0, "LIMIT -1 ) not found in stacked %s", name)
		return strings.TrimSpace(sub[:endIdx])
	}

	// Unstacked queries have the main WHERE after `LEFT JOIN transcript AS th ON th.tid = media_nodes.id`.
	thIdx := strings.Index(clean, "LEFT JOIN transcript AS th ON th.tid = media_nodes.id")
	require.GreaterOrEqual(t, thIdx, 0, "transcript join not found in unstacked %s", name)
	sub := clean[thIdx:]
	wIdx := strings.Index(sub, "\nWHERE ")
	require.GreaterOrEqual(t, wIdx, 0, "WHERE not found in unstacked %s", name)
	sub = sub[wIdx:]
	if oIdx := strings.Index(sub, "\nORDER BY"); oIdx >= 0 {
		sub = sub[:oIdx]
	} else {
		sub = strings.TrimSuffix(strings.TrimSpace(sub), ";")
	}
	return strings.TrimSpace(sub)
}

func extractOrderBy(t *testing.T, name, body string) string {
	t.Helper()
	clean := stripSQLCommentsAndWhitespace(body)
	idx := strings.LastIndex(clean, "\nORDER BY\n")
	if idx < 0 {
		idx = strings.LastIndex(clean, "\nORDER BY ")
	}
	require.GreaterOrEqual(t, idx, 0, "ORDER BY not found in %s", name)
	sub := clean[idx:]
	endIdx := strings.Index(sub, "\nLIMIT ?1 OFFSET ?2")
	require.Greater(t, endIdx, 0, "LIMIT ?1 OFFSET ?2 not found in %s", name)
	sub = sub[:endIdx]
	sub = strings.ReplaceAll(sub, "f.sscore", "sm.sscore")
	sub = strings.ReplaceAll(sub, "f.hscore", "h.score")
	sub = strings.ReplaceAll(sub, "f.tscore", "th.tscore")
	return strings.TrimSpace(sub)
}


func parseSQLQueryGlob(t *testing.T, pattern string) map[string]string {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	require.NoError(t, err)
	require.NotEmpty(t, matches, "no sql files match %s", pattern)
	all := make(map[string]string)
	for _, path := range matches {
		for name, body := range parseSQLQueries(t, path) {
			if prev, ok := all[name]; ok && prev != body {
				t.Fatalf("query %s defined in more than one file", name)
			}
			all[name] = body
		}
	}
	return all
}

// TestUnstackedQueriesFilterParity guarantees that the stacked and unstacked
// query variants in media_nodes*.sql and smart_search.sql never drift apart.
func TestUnstackedQueriesFilterParity(t *testing.T) {
	mediaQueries := parseSQLQueryGlob(t, filepath.Join("queries", "media_nodes*.sql"))
	smartQueries := parseSQLQueries(t, filepath.Join("queries", "smart_search.sql"))

	all := make(map[string]string, len(mediaQueries)+len(smartQueries))
	for k, v := range mediaQueries {
		all[k] = v
	}
	for k, v := range smartQueries {
		all[k] = v
	}

	whereGroups := [][]string{
		{
			"ListMediaNodes",
			"ListMediaNodesUnstacked",
			"ListMediaNodesUnstackedDefault",
			"CountMediaNodesSearch",
			"CountMediaNodesSearchUnstacked",
		},
		{
			"ListMediaNodesFiltered",
			"ListMediaNodesFilteredUnstacked",
			"ListMediaNodesFilteredUnstackedDefault",
			"CountMediaNodesFiltered",
			"CountMediaNodesFilteredUnstacked",
		},
		{
			"ListMediaNodeIDsSearch",
			"ListMediaNodeIDsSearchUnstacked",
		},
		{
			"ListMediaNodeIDsFiltered",
			"ListMediaNodeIDsFilteredUnstacked",
		},
	}

	for _, group := range whereGroups {
		baseName := group[0]
		baseWhere := extractFilterWhere(t, baseName, all[baseName])
		for _, otherName := range group[1:] {
			otherWhere := extractFilterWhere(t, otherName, all[otherName])
			require.Equal(t, baseWhere, otherWhere, "WHERE clause drifted between %s and %s", baseName, otherName)
		}
	}

	orderPairs := [][2]string{
		{"ListMediaNodes", "ListMediaNodesUnstacked"},
		{"ListMediaNodesFiltered", "ListMediaNodesFilteredUnstacked"},
	}
	for _, pair := range orderPairs {
		baseOrder := extractOrderBy(t, pair[0], all[pair[0]])
		otherOrder := extractOrderBy(t, pair[1], all[pair[1]])
		require.Equal(t, baseOrder, otherOrder, "ORDER BY clause drifted between %s and %s", pair[0], pair[1])
	}
}

// TestUnstackedQueryPlans verifies that the unstacked queries do not
// materialize a filtered CTE, and that the default-sort variants do not use
// a temp B-tree for ORDER BY.
func TestUnstackedQueryPlans(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	mediaQueries := parseSQLQueryGlob(t, filepath.Join("queries", "media_nodes*.sql"))
	smartQueries := parseSQLQueries(t, filepath.Join("queries", "smart_search.sql"))
	all := make(map[string]string, len(mediaQueries)+len(smartQueries))
	for k, v := range mediaQueries {
		all[k] = v
	}
	for k, v := range smartQueries {
		all[k] = v
	}

	// Replace sqlc placeholders with NULL/0/?1 so SQLite can EXPLAIN QUERY PLAN.
	nargRe := regexp.MustCompile(`sqlc\.narg\('[^']+'\)`)
	argRe := regexp.MustCompile(`sqlc\.arg\('[^']+'\)`)
	posRe := regexp.MustCompile(`\?\d+`)

	explain := func(name string) []string {
		q := all[name]
		q = strings.ReplaceAll(q, "sqlc.embed(media_nodes)", "media_nodes.*")
		q = nargRe.ReplaceAllString(q, "NULL")
		q = argRe.ReplaceAllString(q, "''")
		q = posRe.ReplaceAllString(q, "50")
		rows, err := database.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q)
		require.NoError(t, err, "EXPLAIN QUERY PLAN %s", name)
		defer func() { _ = rows.Close() }()
		var details []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
			details = append(details, detail)
		}
		require.NoError(t, rows.Err())
		return details
	}

	for _, name := range []string{
		"ListMediaNodesUnstacked",
		"ListMediaNodesUnstackedDefault",
		"CountMediaNodesSearchUnstacked",
		"ListMediaNodesFilteredUnstacked",
		"ListMediaNodesFilteredUnstackedDefault",
		"CountMediaNodesFilteredUnstacked",
		"ListMediaNodeIDsSearchUnstacked",
		"ListMediaNodeIDsFilteredUnstacked",
	} {
		plan := strings.Join(explain(name), "\n")
		require.NotContains(t, plan, "MATERIALIZE filtered", "%s must not materialize filtered CTE", name)
	}

	for _, name := range []string{
		"ListMediaNodesUnstackedDefault",
		"ListMediaNodesFilteredUnstackedDefault",
	} {
		plan := strings.Join(explain(name), "\n")
		require.Contains(t, plan, "CO-ROUTINE page", "%s must stream page as a coroutine", name)
		// Only preview_node_id's per-row ORDER BY pc.id LIMIT 1 uses a temp B-tree;
		// the page subquery itself must not sort.
		require.Equal(t, 1, strings.Count(plan, "USE TEMP B-TREE FOR ORDER BY"), "%s must preserve early LIMIT termination", name)
	}
}
