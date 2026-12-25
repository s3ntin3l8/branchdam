package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPeopleSyncStatusRoute(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "statusadmin", true, "local")
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "statususer", false, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	handler := srv.Handler()
	const path = "/api/v1/immich/people/status"

	// Unwired: not configured, not an error.
	got := getJSON[immichPeopleStatusDTO](t, handler, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	require.Equal(t, immichPeopleStatusDTO{}, got)

	srv.immichPeople = &fakePeopleSync{}
	got = getJSON[immichPeopleStatusDTO](t, handler, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	require.Equal(t, immichPeopleStatusDTO{Configured: true, LastStartedAt: 10, LastFinishedAt: 11, LastError: "boom", Imported: 2, Unmatched: 3}, got)

	for _, req := range []*http.Request{
		withSessionCookie(http.MethodGet, path, userCookie, nil),
		bearerJSON(http.MethodGet, path, readToken, ""),
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	}
}
