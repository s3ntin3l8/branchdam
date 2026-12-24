package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
)

var (
	fwdAdmin = forwardIdentity{name: "root", uid: "u-root", email: "root@example.com", groups: gateAdminGroup}
	fwdLink  = forwardIdentity{name: "alice", uid: "u-alice", email: "alice@example.com", groups: "staff"}
	fwdJIT   = forwardIdentity{name: "bob", uid: "u-bob", email: "bob@example.com", groups: "staff"}
)

func userAction(id int64, action string) string {
	return fmt.Sprintf("/api/v1/admin/users/%d/%s", id, action)
}

// listedDisabled reads disabledAt for every user from GET /api/v1/users.
func listedDisabled(t *testing.T, e gateEnv, as forwardIdentity) map[int64]bool {
	t.Helper()
	rr := e.forward(http.MethodGet, "/api/v1/users", "", as)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct {
		Users []struct {
			ID         int64  `json:"id"`
			DisabledAt *int64 `json:"disabledAt"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	m := map[int64]bool{}
	for _, u := range out.Users {
		m[u.ID] = u.DisabledAt != nil
	}
	return m
}

func userAuditCount(t *testing.T, e gateEnv, event string, id int64) int {
	t.Helper()
	rr := e.forward(http.MethodGet, fmt.Sprintf("/api/v1/audit?event=%s&resourceType=user&resourceId=%d", event, id), "", fwdAdmin)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct {
		Total int `json:"total"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out.Total
}

// jitRow inserts the row JIT provisioning leaves behind after an instance
// moves from auth.mode both to forward.
func jitRow(t *testing.T, e gateEnv, id forwardIdentity) int64 {
	t.Helper()
	row, err := e.users.CreateForwardJITUser(context.Background(), id.name, id.email, true, 1, "forward:"+id.name)
	require.NoError(t, err)
	return row.ID
}

func TestForwardMode_DisableAndEnableUser(t *testing.T) {
	e := newGateEnv(t, auth.AuthModeForward)
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", fwdAdmin).Code)

	// Admins, so their tokens can reach /api/v1/me.
	link, jit := fwdLink, fwdJIT
	link.groups, jit.groups = gateAdminGroup, gateAdminGroup

	linkToken := e.mintForward(t, link, "*")
	jitID := jitRow(t, e, jit)
	linkID := e.userByName(t, fwdLink.name).ID
	require.Equal(t, "forward-link", e.userByName(t, fwdLink.name).Source)
	require.Equal(t, "forward-jit", e.userByName(t, fwdJIT.name).Source)
	// A forward-jit account's token dates from auth.mode both.
	jitToken, _, err := e.pats.Mint(context.Background(), jitID, "cli", []string{"*"}, 0)
	require.NoError(t, err)

	for _, tc := range []struct {
		who   forwardIdentity
		id    int64
		token string
	}{{link, linkID, linkToken}, {jit, jitID, jitToken}} {
		t.Run(tc.who.name, func(t *testing.T) {
			rr := e.forward(http.MethodPost, userAction(tc.id, "disable"), "", fwdAdmin)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			assert.True(t, listedDisabled(t, e, fwdAdmin)[tc.id])
			assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", tc.who))
			assertDisabled(t, e.bearer(http.MethodGet, "/api/v1/me", tc.token))
			assert.Equal(t, 1, userAuditCount(t, e, audit.EventUserDisabled, tc.id))

			rr = e.forward(http.MethodPost, userAction(tc.id, "enable"), "", fwdAdmin)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			assert.False(t, listedDisabled(t, e, fwdAdmin)[tc.id])
			assert.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", tc.who).Code)
			assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", tc.token).Code)
			assert.Equal(t, 1, userAuditCount(t, e, audit.EventUserEnabled, tc.id))

			rr = e.forward(http.MethodPost, userAction(tc.id, "enable"), "", fwdAdmin)
			assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
		})
	}
}

func TestForwardMode_DisableUserRefusals(t *testing.T) {
	e := newGateEnv(t, auth.AuthModeForward)
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", fwdLink).Code)
	adminToken := e.mintForward(t, fwdAdmin, "admin")
	adminID := e.userByName(t, fwdAdmin.name).ID
	linkID := e.userByName(t, fwdLink.name).ID
	local, err := e.users.CreateLocalUser(context.Background(), "carol", "", "correct horse battery", false, 1, "test")
	require.NoError(t, err)

	rr := e.forward(http.MethodPost, userAction(adminID, "disable"), "", fwdAdmin)
	assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "cannot disable current user")
	rr = e.bearer(http.MethodPost, userAction(adminID, "disable"), adminToken)
	assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	assert.False(t, e.userByName(t, fwdAdmin.name).DisabledAt.Valid)

	for _, action := range []string{"disable", "enable"} {
		rr = e.forward(http.MethodPost, userAction(linkID, action), "", fwdJIT)
		assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
		for _, id := range []int64{99999, local.ID} {
			rr = e.forward(http.MethodPost, userAction(id, action), "", fwdAdmin)
			assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
		}
	}
	assert.False(t, e.userByName(t, fwdLink.name).DisabledAt.Valid)
	assert.False(t, e.userByName(t, "carol").DisabledAt.Valid)
	assert.Zero(t, userAuditCount(t, e, audit.EventUserDisabled, adminID))
}
