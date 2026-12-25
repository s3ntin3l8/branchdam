package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	immichsync "github.com/s3ntin3l8/branchdam/internal/sync"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

type fakePeopleSync struct{ calls int }

func (f *fakePeopleSync) TriggerPeopleSync() bool { f.calls++; return true }

func (f *fakePeopleSync) PeopleSyncStatus() immichsync.PeopleStatus {
	return immichsync.PeopleStatus{Configured: true, LastStartedAt: 10, LastFinishedAt: 11, LastError: "boom", Imported: 2, Unmatched: 3}
}

func TestPeopleHandlersAndFilters(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "peopleadmin", true, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "peopleuser", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	enrichToken, _, err := patSvc.Mint(ctx, adminID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)
	fake := &fakePeopleSync{}
	srv.immichPeople = fake
	var namedID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "people", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{NodeUuid: fmt.Sprintf("people-%d", i), StorageLocationID: loc.ID, FilePath: fmt.Sprintf("/exports/%d.jpg", i), FileName: fmt.Sprintf("%d.jpg", i), FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE"})
			if err != nil {
				return err
			}
			if i == 0 {
				namedID = node.ID
			}
			if i < 2 {
				if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: node.ID, PersonName: "Alice", Source: "immich", ImmichPersonID: sql.NullString{String: "alice", Valid: true}}); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	handler := srv.Handler()
	// Both list branches and their count queries apply person before pagination.
	type list struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	for _, query := range []string{"person=Alice&limit=1", "person=Alice&graphStatus=UNLINKED&limit=1"} {
		out := getJSON[list](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, userCookie, nil))
		require.Len(t, out.Assets, 1)
		require.EqualValues(t, 2, out.Total)
	}
	for _, query := range []string{"person=Nobody", "person=Nobody&graphStatus=UNLINKED"} {
		out := getJSON[list](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, userCookie, nil))
		require.Empty(t, out.Assets)
		require.Zero(t, out.Total)
	}
	for _, path := range []string{"/api/v1/people", fmt.Sprintf("/api/v1/assets/%d/people", namedID)} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, bearerJSON(http.MethodGet, path, readToken, ""))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	}
	people := getJSON[struct {
		People []personCountDTO `json:"people"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/people", userCookie, nil))
	require.Equal(t, []personCountDTO{{Name: "Alice", Count: 2}}, people.People)
	// MCP exposes the same facet and exact-name filter under read scope.
	session := dialMCP(t, handler, readToken)
	result := callMCP(t, session, "list_people", map[string]any{})
	require.False(t, result.IsError, mcpText(result))
	require.Len(t, structuredSlice(t, result, "people"), 1)
	result = callMCP(t, session, "search_assets", map[string]any{"person": "Alice"})
	require.False(t, result.IsError, mcpText(result))
	require.Len(t, structuredSlice(t, result, "assets"), 2)
	result = callMCP(t, session, "search_assets", map[string]any{"person": "Nobody"})
	require.False(t, result.IsError, mcpText(result))
	require.Empty(t, structuredSlice(t, result, "assets"))
	// Only a human may hide a person. Sync additionally requires admin.
	path := fmt.Sprintf("/api/v1/assets/%d/people/Alice", namedID)
	for _, req := range []*http.Request{
		bearerJSON(http.MethodDelete, path, enrichToken, ""),
		bearerJSON(http.MethodDelete, path, readToken, ""),
		withSessionCookie(http.MethodPost, "/api/v1/immich/people/sync", userCookie, nil),
		bearerJSON(http.MethodPost, "/api/v1/immich/people/sync", enrichToken, ""),
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, rr.Body.String())
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/immich/people/sync", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, 1, fake.calls)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, path, userCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: namedID, PersonName: "Alice", Source: "immich"})
	}))
	rows, err := database.Reader.ListNodePeople(ctx, namedID)
	require.NoError(t, err)
	require.Empty(t, rows, "hidden name was re-added")
}

// Exercise the real joined worker: direct refreshPeopleLineage calls miss
// regressions where a committed edge decision never notifies subscribers.
func TestPeopleLineageFollowsEdgeReviews(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	locID := seedAuditLocation(t, database)
	edgeID, exportID := seedReviewEdge(t, database, locID, reviewEdgeSeed{relationship: "FINAL_EXPORT", tier: 2, resolver: "test", confidence: 1, state: "AUTO_ACCEPTED"})
	edge, err := database.Reader.GetMediaEdge(ctx, edgeID)
	require.NoError(t, err)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: exportID, PersonName: "Alice", Source: "immich"})
	}))
	events, unsubscribe := srv.hub.Subscribe()
	defer unsubscribe()
	supervisor := immichsync.NewSupervisor(database, nil)
	// Keep worker output separate so its own refresh cannot mask a missing write-site nudge.
	supervisor.SetPeopleEvents(events, nil)
	supervisor.SetPeopleMinGap(10 * time.Millisecond)
	supervisor.Start(ctx, &config.Config{})
	defer func() { cancel(); supervisor.Wait() }()
	assertInherited := func(want bool) {
		t.Helper()
		require.Eventually(t, func() bool {
			rows, err := database.Reader.ListNodePeople(ctx, edge.SourceNodeID)
			return err == nil && (len(rows) == 1) == want
		}, 2*time.Minute, 10*time.Millisecond)
		rows, err := database.Reader.ListNodePeople(ctx, edge.SourceNodeID)
		require.NoError(t, err)
		if want {
			require.Len(t, rows, 1)
			require.Equal(t, "lineage", rows[0].Source)
			require.Equal(t, exportID, rows[0].SourceNodeID.Int64)
		} else {
			require.Empty(t, rows)
		}
	}
	// Wait for startup's recompute before testing signals from each write site.
	assertInherited(true)
	for _, step := range []struct {
		action    string
		inherited bool
	}{
		{"reject", false}, {"confirm", true}, {"reset-review", false},
	} {
		rr := serve(srv, adminReq(http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/%s", edgeID, step.action), nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assertInherited(step.inherited)
	}
	body := fmt.Sprintf(`{"sourceNodeId":%d,"targetNodeId":%d,"relationshipType":"FINAL_EXPORT"}`, edge.SourceNodeID, exportID)
	rr := serve(srv, adminReq(http.MethodPost, "/api/v1/edges", []byte(body)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assertInherited(true)
}
