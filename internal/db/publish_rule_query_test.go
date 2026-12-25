package db

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const publishRuleIDPredicate = "WHERE media_nodes.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))\nAND "

// A publish rule must select what the collection's list selects.
func TestPublishRuleQueryMatchesList(t *testing.T) {
	list := parseSQLQueries(t, filepath.Join("queries", "smart_search.sql"))["ListMediaNodeIDsFilteredUnstacked"]
	rule := parseSQLQueries(t, filepath.Join("queries", "publish_rules.sql"))["ListPublishRuleNodeIDs"]
	require.NotEmpty(t, list)
	require.NotEmpty(t, rule)

	ruleWhere := extractFilterWhere(t, "ListPublishRuleNodeIDs", rule)
	require.True(t, strings.HasPrefix(ruleWhere, publishRuleIDPredicate), ruleWhere)
	assert.Equal(t, extractFilterWhere(t, "ListMediaNodeIDsFilteredUnstacked", list),
		"WHERE "+strings.TrimPrefix(ruleWhere, publishRuleIDPredicate))
}

// A rule limited to node ids looks those rows up; it does not scan the library.
func TestPublishRuleQueryPlan(t *testing.T) {
	database := openTestDB(t)
	q := parseSQLQueries(t, filepath.Join("queries", "publish_rules.sql"))["ListPublishRuleNodeIDs"]
	q = regexp.MustCompile(`sqlc\.narg\('[^']+'\)`).ReplaceAllString(q, "NULL")
	q = regexp.MustCompile(`sqlc\.arg\([^)]+\)`).ReplaceAllString(q, "'[1]'")

	rows, err := database.reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	joined := strings.Join(plan, "\n")
	assert.Contains(t, joined, "SEARCH media_nodes USING INTEGER PRIMARY KEY (rowid=?)", joined)
	assert.NotContains(t, joined, "SCAN media_nodes\n", joined)
}
