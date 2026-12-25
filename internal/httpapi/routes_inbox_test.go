package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func inboxReq(t *testing.T, srv *Server, method, path, group string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Authentik-Username", "someone")
	req.Header.Set("X-Authentik-Groups", group)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestInboxRoutes(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)
	ctx := context.Background()
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertInboxItem(ctx, sqlcgen.InsertInboxItemParams{FileName: "a.mov", Path: "/box/a.mov", SizeBytes: 1, MtimeNs: 1})
	}))
	rows, err := srv.db.Reader.ListInboxItems(ctx, 10)
	require.NoError(t, err)
	id := rows[0].ID
	dismiss := "/api/v1/inbox/" + strconv.FormatInt(id, 10) + "/dismiss"
	retry := "/api/v1/inbox/" + strconv.FormatInt(id, 10) + "/retry"

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/inbox"}, {http.MethodPost, dismiss}, {http.MethodPost, retry},
	} {
		assert.Equal(t, http.StatusForbidden, inboxReq(t, srv, c.method, c.path, "viewers").Code, "%s %s", c.method, c.path)
	}

	// An assistant acting for an admin is refused too.
	asAssistant := auth.ContextWithOAuth(ctx, auth.Principal{
		Kind: auth.KindUser, Name: "alice", ExternalUID: "uid-alice",
		AuthProvider: auth.AuthProviderOAuth, UserID: 1, Authenticated: true,
	}, []string{"mcp:review"}, true)
	require.True(t, srv.callerIsAdmin(asAssistant))
	_, err = srv.handleListInbox(asAssistant, nil)
	require.ErrorContains(t, err, "managed by an admin")
	_, err = srv.handleDismissInboxItem(asAssistant, &InboxItemInput{ID: id})
	require.ErrorContains(t, err, "managed by an admin")
	_, err = srv.handleRetryInboxItem(asAssistant, &InboxItemInput{ID: id})
	require.ErrorContains(t, err, "managed by an admin")

	state := func(rec *httptest.ResponseRecorder) string {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var item inboxItemDTO
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &item))
		return item.State
	}
	assert.Equal(t, "DISMISSED", state(inboxReq(t, srv, http.MethodPost, dismiss, "dam-admins")))
	assert.Equal(t, "WAITING", state(inboxReq(t, srv, http.MethodPost, retry, "dam-admins")))
	for _, event := range []string{auditPkg.EventInboxDismissed, auditPkg.EventInboxRetried} {
		_, _, found := findActorAuditRow(t, srv, event)
		assert.True(t, found, event)
	}

	// Filing by hand is admin only, and needs the poller.
	file := func(group string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/"+strconv.FormatInt(id, 10)+"/file",
			strings.NewReader(`{"as":"edit","originalId":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Authentik-Username", "someone")
		req.Header.Set("X-Authentik-Groups", group)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	assert.Equal(t, http.StatusForbidden, file("viewers"))
	assert.Equal(t, http.StatusServiceUnavailable, file("dam-admins"))

	list := inboxReq(t, srv, http.MethodGet, "/api/v1/inbox", "dam-admins")
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), `"fileName":"a.mov"`)
	assert.Equal(t, http.StatusNotFound, inboxReq(t, srv, http.MethodPost, "/api/v1/inbox/999/retry", "dam-admins").Code)

	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SettleInboxItem(ctx, sqlcgen.SettleInboxItemParams{ID: id, SizeBytes: 1, MtimeNs: 1, State: "FILED"})
		return err
	}))
	assert.Equal(t, http.StatusConflict, inboxReq(t, srv, http.MethodPost, dismiss, "dam-admins").Code)
}

func TestInboxIsNotScannedOrPruned(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)
	ctx := context.Background()
	var id int64
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "box", RootPath: "/box", Tier: "TIER1_LOCAL_SCRATCH", Inbox: 1,
		})
		id = loc.ID
		return err
	}))
	in := &StartScanInput{}
	in.Body.StorageLocationID = id
	_, err := srv.handleStartScan(ctx, in)
	require.ErrorContains(t, err, "never scanned")
}
