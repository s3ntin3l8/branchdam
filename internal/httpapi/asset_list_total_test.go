package httpapi

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Rows, total and stackCount of the list, over one library with stacks.
func TestListAssets_RowsTotalsAndStackCounts(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	alpha := e.seedNode(t, "alpha.mp4")
	alphaEdit := e.seedNode(t, "alpha_edit.mp4")
	alphaExport := e.seedNode(t, "alpha_export.jpg")
	bravo := e.seedNode(t, "bravo.mp4")
	e.seedNode(t, "charlie.mp4")
	e.link(t, alpha.ID, alphaEdit.ID, "DERIVED_FROM")
	e.link(t, alphaEdit.ID, alphaExport.ID, "FINAL_EXPORT")
	for _, id := range []int64{alpha.ID, alphaEdit.ID, bravo.ID} {
		rr := e.post(t, fmt.Sprintf("/api/v1/assets/%d/tags", id), map[string]string{"tag": "keep"})
		require.Less(t, rr.Code, 300, rr.Body.String())
		_, err := e.db.ExecInTx(context.Background(),
			`INSERT INTO node_people (node_id, person_name, source) VALUES (?, 'Anna', 'immich')`, id)
		require.NoError(t, err)
	}

	for _, tc := range []struct {
		query  string
		counts map[string]int64
		total  int64
	}{
		{"", map[string]int64{"alpha.mp4": 2, "bravo.mp4": 0, "charlie.mp4": 0}, 3},
		// Tags are copied down the graph, so the export has it too.
		{"?tag=keep", map[string]int64{"alpha.mp4": 2, "bravo.mp4": 0}, 2},
		{"?person=Anna", map[string]int64{"alpha.mp4": 1, "bravo.mp4": 0}, 2},
		{"?q=alpha", map[string]int64{"alpha.mp4": 2}, 1},
		{"?stack=false", map[string]int64{"alpha.mp4": 0, "alpha_edit.mp4": 0, "alpha_export.jpg": 0, "bravo.mp4": 0, "charlie.mp4": 0}, 5},
		// Newest first: the second page of one holds bravo.
		{"?limit=1&offset=1", map[string]int64{"bravo.mp4": 0}, 3},
		{"?limit=1&offset=2", map[string]int64{"alpha.mp4": 2}, 3},
	} {
		// Twice: the second answer takes its total from the cache.
		for range 2 {
			got := e.rows(t, "/api/v1/assets"+tc.query)
			assert.Equal(t, tc.counts, got.counts, tc.query)
			assert.Equal(t, tc.total, got.total, tc.query)
		}
	}
}

func TestListAssets_CachedTotalFollowsChanges(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	first := e.seedNode(t, "one.mp4")
	second := e.seedNode(t, "two.mp4")

	total := func(query string) int64 { return e.rows(t, "/api/v1/assets"+query).total }
	// Every query is read before each change, so its total is cached.
	require.Equal(t, int64(2), total(""))
	require.Equal(t, int64(0), total("?tag=keep"))
	require.Equal(t, int64(2), total("?lifecycleState=ACTIVE"))

	e.seedNode(t, "three.mp4")
	assert.Equal(t, int64(3), total(""), "added")

	rr := e.post(t, fmt.Sprintf("/api/v1/assets/%d/tags", first.ID), map[string]string{"tag": "keep"})
	require.Less(t, rr.Code, 300, rr.Body.String())
	assert.Equal(t, int64(1), total("?tag=keep"), "tagged")

	require.Equal(t, int64(3), total("?lifecycleState=ACTIVE"))
	_, err := e.db.ExecInTx(context.Background(),
		`UPDATE media_nodes SET lifecycle_state = 'HIDDEN' WHERE id = ?`, second.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total("?lifecycleState=ACTIVE"), "hidden")

	rr = e.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", first.ID), map[string]any{"keepExports": false})
	require.Less(t, rr.Code, 300, rr.Body.String())
	assert.Equal(t, int64(2), total(""), "trashed")
}

func TestListAssets_FailedCountStillReturnsThePage(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	e.seedNode(t, "one.mp4")
	e.seedNode(t, "two.mp4")
	e.seedNode(t, "three.mp4")
	fail := true
	e.srv.countFault = func() error {
		if fail {
			return errors.New("count failed")
		}
		return nil
	}

	check := func(total int64) {
		t.Helper()
		got := e.rows(t, "/api/v1/assets?limit=2")
		assert.Len(t, got.names, 2)
		assert.Equal(t, total, got.total)
	}
	check(2) // counted beside the page
	// With every slot taken the count runs after the page.
	for range parallelCounts {
		require.True(t, e.srv.totals.acquire())
	}
	require.False(t, e.srv.totals.acquire())
	check(2)
	// The fallback was not cached.
	fail = false
	check(3)
}

func TestListTotals_Bounded(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	version, err := e.db.DataVersion(context.Background())
	require.NoError(t, err)
	var c listTotals
	for i := range listTotalMax * 2 {
		key := listTotalKey(assetFilters{tzOffsetSec: int64(i)})
		c.put(key, version, int64(i))
		got, ok := c.get(key, version)
		require.True(t, ok)
		require.Equal(t, int64(i), got)
		require.LessOrEqual(t, len(c.entries), listTotalMax)
	}
}

func TestListTotalKey_IgnoresAnnotationMaps(t *testing.T) {
	t.Parallel()
	annotated := assetFilters{transcriptSources: map[int64]int64{1: 2}, ocrSources: map[int64]int64{3: 4}}
	assert.Equal(t, listTotalKey(assetFilters{}), listTotalKey(annotated))
}

func TestAssetFiltersUnfiltered(t *testing.T) {
	t.Parallel()
	unfiltered := func(in ListAssetsInput) bool {
		f, err := buildAssetFilters(&in)
		require.NoError(t, err)
		return f.unfiltered()
	}
	assert.True(t, unfiltered(ListAssetsInput{Stack: true}))
	assert.True(t, unfiltered(ListAssetsInput{Sort: "name_asc", GroupBy: "day", TzOffsetMin: 60, IncludeCompanions: true}))
	assert.False(t, unfiltered(ListAssetsInput{Q: "a"}))
	assert.False(t, unfiltered(ListAssetsInput{Tag: "a"}))
	assert.False(t, unfiltered(ListAssetsInput{LifecycleState: []string{"ACTIVE"}}))
	assert.False(t, unfiltered(ListAssetsInput{MinRating: 1}))
}

// The shortcut walk for an unfiltered list finds the same pairs as the one
// that builds the filtered set.
func TestStackPairsUnfilteredMatchesSearch(t *testing.T) {
	t.Parallel()
	e := newCompanionHTTPTestEnv(t)
	ctx := context.Background()
	root := e.seedNode(t, "clip.mp4")
	chain := func(parent int64, rel string) sqlcgen.MediaNode {
		n := e.seedNode(t, rel)
		e.link(t, parent, n.ID, "DERIVED_FROM")
		return n
	}
	trashed := chain(root.ID, "trashed.mp4")
	chain(trashed.ID, "below_trashed.mp4")
	archived := chain(root.ID, "archived.mp4")
	hidden := chain(root.ID, "hidden.mp4")
	chain(hidden.ID, "below_hidden.mp4")
	superseded := chain(root.ID, "old.mp4")
	companion := chain(root.ID, "clip.AAC")
	chain(companion.ID, "below_companion.mp4")
	for _, u := range []struct {
		set string
		id  int64
	}{
		{"lifecycle_state = 'TRASHED'", trashed.ID},
		{"lifecycle_state = 'ARCHIVED'", archived.ID},
		{"lifecycle_state = 'HIDDEN'", hidden.ID},
		{fmt.Sprintf("lifecycle_state = 'ARCHIVED', superseded_by = %d", root.ID), superseded.ID},
	} {
		_, err := e.db.ExecInTx(ctx, "UPDATE media_nodes SET "+u.set+" WHERE id = ?", u.id)
		require.NoError(t, err)
	}

	roots := fmt.Sprintf("[%d,%d]", root.ID, trashed.ID)
	for _, includeCompanions := range []bool{false, true} {
		want, err := e.db.Reader.ListStackPairsSearch(ctx, sqlcgen.ListStackPairsSearchParams{
			Roots: roots, IncludeCompanions: includeCompanions,
		})
		require.NoError(t, err)
		got, err := e.db.Reader.ListStackPairsUnfiltered(ctx, sqlcgen.ListStackPairsUnfilteredParams{
			Roots: roots, IncludeCompanions: includeCompanions,
		})
		require.NoError(t, err)
		require.NotEmpty(t, got)
		require.Len(t, got, len(want))
		for i := range want {
			assert.Equal(t, sqlcgen.ListStackPairsSearchRow(got[i]), want[i])
		}

		// Both queries copy the list's base predicate, so also hold the walk
		// to the nodes the list itself returns.
		listed := e.rows(t, fmt.Sprintf("/api/v1/assets?stack=false&includeCompanions=%t", includeCompanions)).names
		var below []string
		for _, name := range listed {
			// The root, a node only reachable through a trashed one, and
			// the companion with its child: a companion edge is never a
			// version edge, listed or not.
			switch name {
			case "clip.mp4", "below_trashed.mp4", "clip.AAC", "below_companion.mp4":
			default:
				below = append(below, name)
			}
		}
		var walked []string
		for _, pair := range got {
			if pair.RootID != root.ID {
				continue
			}
			n, err := e.db.Reader.GetMediaNodeByID(ctx, pair.NodeID)
			require.NoError(t, err)
			walked = append(walked, n.FileName)
		}
		assert.ElementsMatch(t, below, walked)
	}
}
