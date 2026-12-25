package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
)

const confirmMaxAge = 30 * 24 * time.Hour

var confirmStart = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func withConfirmMaxAge(d time.Duration) func(*config.Config) {
	return func(c *config.Config) { c.Authz.AdminConfirmMaxAge = config.MaxAge(d) }
}

func (e gateEnv) confirmedAt(t *testing.T, name string) sql.NullInt64 {
	t.Helper()
	status, err := e.db.Reader.GetUserAdminStatus(context.Background(), e.userByName(t, name).ID)
	require.NoError(t, err)
	return status.IdpAdminConfirmedAt
}

var confirmOwners = map[string]struct {
	mode  auth.AuthMode
	group string
}{
	"forward-link": {auth.AuthModeForward, gateAdminGroup},
	"forward-jit":  {auth.AuthModeBoth, gateJITGroup},
}

// Not parallel: these freeze the process-wide clock.
func TestPAT_AdminConfirmationExpires(t *testing.T) {
	for name, tc := range confirmOwners {
		t.Run(name, func(t *testing.T) {
			clock.Freeze(confirmStart)
			t.Cleanup(clock.Unfreeze)
			e := newGateEnv(t, tc.mode, withConfirmMaxAge(confirmMaxAge))
			id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: tc.group}
			admin := e.mintForward(t, id, "*")
			mcp := e.mintForward(t, id, "mcp:read")
			require.Equal(t, name, e.userByName(t, "alice").Source)
			me := func(token string) int { return e.bearer(http.MethodGet, "/api/v1/me", token).Code }
			require.Equal(t, http.StatusOK, me(admin))

			clock.Freeze(confirmStart.Add(confirmMaxAge))
			assert.Equal(t, http.StatusOK, me(admin))
			clock.Freeze(confirmStart.Add(confirmMaxAge + time.Second))
			assert.Equal(t, http.StatusUnauthorized, me(admin))
			// GET /mcp is 404 past the token gate while MCP is off.
			assert.Equal(t, http.StatusNotFound, e.bearer(http.MethodGet, "/mcp", mcp).Code)

			ownerID := e.userByName(t, "alice").ID
			_, _, err := e.pats.Mint(context.Background(), ownerID, "late", []string{"*"}, 0)
			assert.ErrorIs(t, err, auth.ErrPATOwnerNotAdmin)

			// A request without the group confirms nothing.
			other := id
			other.groups = "viewers"
			before := e.confirmedAt(t, "alice")
			e.forward(http.MethodGet, "/api/v1/me", "", other)
			assert.Equal(t, before, e.confirmedAt(t, "alice"))

			require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
			assert.Equal(t, http.StatusOK, me(admin))
		})
	}
}

func TestPAT_AdminConfirmationThrottled(t *testing.T) {
	for name, tc := range confirmOwners {
		t.Run(name, func(t *testing.T) {
			clock.Freeze(confirmStart)
			t.Cleanup(clock.Unfreeze)
			e := newGateEnv(t, tc.mode, withConfirmMaxAge(confirmMaxAge))
			id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: tc.group}
			visit := func(after time.Duration) int64 {
				clock.Freeze(confirmStart.Add(after))
				require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
				return e.confirmedAt(t, "alice").Int64
			}
			visit(0)
			assert.Equal(t, confirmStart.Unix(), visit(0))
			assert.Equal(t, confirmStart.Unix(), visit(time.Hour-time.Second))
			assert.Equal(t, confirmStart.Add(time.Hour).Unix(), visit(time.Hour))
		})
	}
}

func TestPAT_AdminConfirmationDisabled(t *testing.T) {
	for name, tc := range confirmOwners {
		t.Run(name, func(t *testing.T) {
			clock.Freeze(confirmStart)
			t.Cleanup(clock.Unfreeze)
			e := newGateEnv(t, tc.mode, withConfirmMaxAge(0))
			id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: tc.group}
			token := e.mintForward(t, id, "*")
			clock.Freeze(confirmStart.Add(10 * 365 * 24 * time.Hour))
			assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
		})
	}
}

func TestPAT_AdminConfirmationIgnoresLocalAndServiceAccounts(t *testing.T) {
	clock.Freeze(confirmStart)
	t.Cleanup(clock.Unfreeze)
	e := newGateEnv(t, auth.AuthModeLocal, withConfirmMaxAge(confirmMaxAge))
	ctx := context.Background()
	_, localID := mintSessionForUser(t, e.db, e.users, "lena", true, "local")
	local, _, err := e.pats.Mint(ctx, localID, "all", []string{"*"}, 0)
	require.NoError(t, err)
	systemID := e.userByName(t, "system").ID
	_, err = e.db.ExecInTx(ctx, "UPDATE users SET is_admin = 1 WHERE id = ?1", systemID)
	require.NoError(t, err)
	service, _, err := e.pats.Mint(ctx, systemID, "all", []string{"*"}, 0)
	require.NoError(t, err)

	clock.Freeze(confirmStart.Add(2 * confirmMaxAge))
	assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", local).Code)
	assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", service).Code)
}

// A forward-link row keyed before the proxy sent a uid is confirmed by its
// email and username together, never by the username alone.
func TestPAT_AdminConfirmationNeedsMoreThanUsername(t *testing.T) {
	clock.Freeze(confirmStart)
	t.Cleanup(clock.Unfreeze)
	e := newGateEnv(t, auth.AuthModeForward, withConfirmMaxAge(confirmMaxAge))
	id := forwardIdentity{name: "jay", email: "jay@example.com", groups: gateAdminGroup}
	token := e.mintForward(t, id, "*")

	clock.Freeze(confirmStart.Add(2 * confirmMaxAge))
	other := forwardIdentity{name: "jay", uid: "uid-2", email: "other@example.com", groups: gateAdminGroup}
	e.forward(http.MethodGet, "/api/v1/me", "", other)
	assert.Equal(t, confirmStart.Unix(), e.confirmedAt(t, "jay").Int64)
	assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)

	id.uid = "uid-jay"
	e.forward(http.MethodGet, "/api/v1/me", "", id)
	assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
}
