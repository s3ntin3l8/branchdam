package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestPendingLocationSuggestionShowsAsAnInferredPlace: an unlocated asset
// with a pending suggestion carries locationSuggestion on the detail route
// and suggestedPlace in the list; a confirmed location, a rejected or an
// expired suggestion hides both, and place stays confirmed-only.
func TestPendingLocationSuggestionShowsAsAnInferredPlace(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	const lat, lon = 38.7223, -9.1393
	names := []string{"basis.mov", "pending.mp4", "located.mp4", "rejected.mp4", "expired.mp4"}
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "hint", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range names {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fff0-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
		}
		return q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
			NodeID: ids["basis.mov"], Lat: lat, Lon: lon, CountryCode: "PT", Country: "Portugal",
			City: "Lisbon", GeocoderVersion: 1, SetByUserID: sql.NullInt64{Int64: adminID, Valid: true},
		})
	}))

	basis := ids["basis.mov"]
	pendingSug := seedLocationSuggestion(t, database, ids["pending.mp4"], basis, lat, lon)
	seedLocationSuggestion(t, database, ids["located.mp4"], basis, lat, lon)
	rejectedSug := seedLocationSuggestion(t, database, ids["rejected.mp4"], basis, lat, lon)
	seedLocationSuggestion(t, database, ids["expired.mp4"], basis, lat, lon)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		// The asset was located after the proposal was made.
		if err := q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
			NodeID: ids["located.mp4"], Lat: 48.8566, Lon: 2.3522, CountryCode: "FR", Country: "France",
			City: "Paris", GeocoderVersion: 1, SetByUserID: sql.NullInt64{Int64: adminID, Valid: true},
		}); err != nil {
			return err
		}
		if _, err := q.RejectLocationSuggestion(ctx, sqlcgen.RejectLocationSuggestionParams{
			ID: rejectedSug, ReviewedByUserID: sql.NullInt64{Int64: adminID, Valid: true},
		}); err != nil {
			return err
		}
		return q.ExpirePendingSuggestionsForClockOffset(ctx, sqlcgen.ExpirePendingSuggestionsForClockOffsetParams{
			AffectedNodeID: ids["expired.mp4"], AppliedOffset: 3600,
		})
	}))

	type detail struct {
		LocationSuggestion *struct {
			ID    int64   `json:"id"`
			Lat   float64 `json:"lat"`
			Lon   float64 `json:"lon"`
			Place string  `json:"place"`
		} `json:"locationSuggestion"`
	}
	for name, id := range ids {
		got := getJSON[detail](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", id), adminCookie, nil))
		if name != "pending.mp4" {
			assert.Nil(t, got.LocationSuggestion, name)
			continue
		}
		require.NotNil(t, got.LocationSuggestion, name)
		assert.Equal(t, pendingSug, got.LocationSuggestion.ID)
		assert.InDelta(t, lat, got.LocationSuggestion.Lat, 1e-9)
		assert.InDelta(t, lon, got.LocationSuggestion.Lon, 1e-9)
		assert.Equal(t, "Lisbon, Portugal", got.LocationSuggestion.Place)
	}

	type listOut struct {
		Assets []struct {
			FileName       string `json:"fileName"`
			Place          string `json:"place"`
			SuggestedPlace string `json:"suggestedPlace"`
		} `json:"assets"`
	}
	list := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?limit=50", adminCookie, nil))
	seen := 0
	for _, a := range list.Assets {
		switch a.FileName {
		case "pending.mp4":
			seen++
			assert.Equal(t, "Lisbon, Portugal", a.SuggestedPlace)
			assert.Empty(t, a.Place, "place stays confirmed-only")
		case "basis.mov":
			seen++
			assert.Equal(t, "Lisbon, Portugal", a.Place)
			assert.Empty(t, a.SuggestedPlace)
		case "located.mp4":
			seen++
			assert.Equal(t, "Paris, France", a.Place)
			assert.Empty(t, a.SuggestedPlace)
		case "rejected.mp4", "expired.mp4":
			seen++
			assert.Empty(t, a.Place)
			assert.Empty(t, a.SuggestedPlace, a.FileName)
		}
	}
	assert.Equal(t, len(names), seen)

	// Over MCP, in the structured results.
	readToken, _, err := patSvc.Mint(ctx, adminID, "hint", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	session := dialMCP(t, handler, readToken)

	one := callMCP(t, session, "get_asset", map[string]any{"id": ids["pending.mp4"]})
	require.False(t, one.IsError, "get_asset: %s", mcpText(one))
	sug, _ := structuredMap(t, one)["locationSuggestion"].(map[string]any)
	require.NotNil(t, sug)
	assert.Equal(t, "Lisbon, Portugal", sug["place"])
	assert.EqualValues(t, pendingSug, sug["id"])
	none := callMCP(t, session, "get_asset", map[string]any{"id": ids["basis.mov"]})
	require.False(t, none.IsError, "get_asset: %s", mcpText(none))
	assert.NotContains(t, structuredMap(t, none), "locationSuggestion")

	search := callMCP(t, session, "search_assets", map[string]any{"limit": 50})
	require.False(t, search.IsError, "search_assets: %s", mcpText(search))
	var suggested []string
	for _, a := range structuredSlice(t, search, "assets") {
		if v, _ := a["suggestedPlace"].(string); v != "" {
			suggested = append(suggested, a["fileName"].(string)+"="+v)
		}
	}
	assert.Equal(t, []string{"pending.mp4=Lisbon, Portugal"}, suggested)
}

// TestInterpolatedSuggestionExpiresWithTheAfterClipOffset: an interpolated
// proposal was computed with the after clip's clock offset, so a different
// offset for that clip (not the candidate's or the before clip's) expires it.
func TestInterpolatedSuggestionExpiresWithTheAfterClipOffset(t *testing.T) {
	t.Parallel()
	_, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "interp", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"before.jpg", "after.jpg", "between.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fff1-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
		}
		return nil
	}))
	var sugID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		sugID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: ids["between.mp4"], Lat: 10, Lon: 20.025, BasisNodeID: ids["before.jpg"],
			BasisAfterNodeID: sql.NullInt64{Int64: ids["after.jpg"], Valid: true},
			EvidenceJson:     `{"windowMinutes":30,"neighbourCount":2,"spreadKm":11,"mode":"interpolated","basisAfterOffsetSeconds":0}`,
		})
		return err
	}))

	current, err := database.Reader.LocationSuggestionOffsetsCurrent(ctx, sugID)
	require.NoError(t, err)
	assert.True(t, current, "the offsets it was computed with are in force")

	// Projecting the offset it was computed with keeps the proposal; a different one for the after clip expires it.
	expire := func(offset int64) {
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.ExpirePendingSuggestionsForClockOffset(ctx, sqlcgen.ExpirePendingSuggestionsForClockOffsetParams{
				AffectedNodeID: ids["after.jpg"], AppliedOffset: offset,
			})
		}))
	}
	expired := func() bool {
		row, err := database.Reader.GetLocationSuggestion(ctx, sugID)
		require.NoError(t, err)
		return row.ExpiredAt.Valid
	}
	expire(0)
	assert.False(t, expired())
	expire(3600)
	assert.True(t, expired())
}
