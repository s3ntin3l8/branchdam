package httpapi

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPGetAssetInclude(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userSvc, cache := newMCPReadServer(t, true)
	_, bobID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), bobID, "claude", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	parent, child := seedMCPAssets(t, database, cache)
	seedLocationSuggestion(t, database, parent.ID, child.ID, 41.1579, -8.6291)
	session := dialMCP(t, srv.Handler(), token)

	everything := []string{
		"annotations", "asset", "faces", "fields", "location", "locationSuggestion",
		"metadata", "sync", "tags", "transcript",
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want []string
	}{
		{"omitted", map[string]any{}, everything},
		{"empty", map[string]any{"include": []string{}}, everything},
		{"faces", map[string]any{"include": []string{"faces"}}, []string{"asset", "faces"}},
		{"asset", map[string]any{"include": []string{"asset"}}, []string{"asset"}},
		{"location", map[string]any{"include": []string{"location"}}, []string{"asset", "location", "locationSuggestion"}},
		{"duplicates", map[string]any{"include": []string{"tags", "tags", "transcript"}}, []string{"asset", "tags", "transcript"}},
		{"the rest", map[string]any{"include": []string{"metadata", "sync", "annotations", "fields"}}, []string{"annotations", "asset", "fields", "metadata", "sync"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["id"] = parent.ID
			res := callMCP(t, session, "get_asset", tc.args)
			require.False(t, res.IsError, "get_asset: %s", mcpText(res))
			body := structuredMap(t, res)
			assert.Equal(t, tc.want, slices.Sorted(maps.Keys(body)))
			// Asked for but none: present and null or an empty array.
			if v, ok := body["location"]; ok {
				assert.Nil(t, v)
			}
			if v, ok := body["transcript"]; ok {
				assert.Nil(t, v)
			}
			if v, ok := body["faces"]; ok {
				assert.Equal(t, []any{}, v)
			}
		})
	}

	t.Run("unknown name", func(t *testing.T) {
		res := callMCP(t, session, "get_asset", map[string]any{"id": parent.ID, "include": []string{"faces", "people"}})
		require.True(t, res.IsError)
		assert.Contains(t, mcpText(res), `"people"`)
		assert.Contains(t, mcpText(res), "asset, metadata, sync, tags, annotations, location, faces, fields, transcript")
	})

	t.Run("missing asset", func(t *testing.T) {
		res := callMCP(t, session, "get_asset", map[string]any{"id": 999999, "include": []string{"asset"}})
		require.True(t, res.IsError)
		assert.Contains(t, mcpText(res), "not found")
	})
}
