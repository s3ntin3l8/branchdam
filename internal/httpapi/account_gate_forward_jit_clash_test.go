package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// jitClashEnv is a server holding the forward-jit admin row "bob", as
// auth.mode both leaves it.
func jitClashEnv(t *testing.T, mode auth.AuthMode, email string) (clashEnv, sqlcgen.GetUserByUsernameRow) {
	t.Helper()
	e := newGateEnv(t, mode)
	_, err := e.users.CreateForwardJITUser(context.Background(), "bob", email, true, time.Now().Unix(), "test")
	require.NoError(t, err)
	return clashEnv{gateEnv: e}, e.userByName(t, "bob")
}

func (e gateEnv) patOwners(t *testing.T, userID int64) int {
	t.Helper()
	owned, err := e.db.Reader.ListUserPATs(context.Background(), sqlcgen.ListUserPATsParams{UserID: userID, Limit: 10})
	require.NoError(t, err)
	return len(owned)
}

func TestForwardJITClash_SamePersonUsesTheJITRow(t *testing.T) {
	t.Parallel()
	for _, mode := range []auth.AuthMode{auth.AuthModeForward, auth.AuthModeBoth} {
		for name, tc := range map[string]struct{ email, uid string }{
			"with uid":    {email: "bob@example.com", uid: "uid-bob"},
			"without uid": {email: "bob@example.com"},
			"no email":    {uid: "uid-bob"},
		} {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				t.Parallel()
				e, jit := jitClashEnv(t, mode, tc.email)
				id := forwardIdentity{name: "bob", uid: tc.uid, email: tc.email, groups: gateAdminGroup}

				assert.Equal(t, jit.ID, e.me(t, id))
				e.mintForward(t, id, "*")
				assert.Equal(t, 1, e.patOwners(t, jit.ID))
				after := e.userByName(t, "bob")
				assert.Equal(t, "forward-jit", after.Source)
				assert.Equal(t, jit.IsAdmin, after.IsAdmin)

				e.setDisabled(t, jit.ID, true)
				assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", id))
				assertDisabled(t, e.forward(http.MethodPost, "/api/v1/users/me/pats", `{"name":"x","scopes":["mcp:read"]}`, id))
			})
		}
	}
}

func TestForwardJITClash_OtherPersonGetsOwnRow(t *testing.T) {
	t.Parallel()
	for _, mode := range []auth.AuthMode{auth.AuthModeForward, auth.AuthModeBoth} {
		for name, tc := range map[string]struct{ email, groups string }{
			"other email":           {email: "other@example.com", groups: gateAdminGroup},
			"no email":              {groups: gateAdminGroup},
			"other email, JIT team": {email: "other@example.com", groups: gateJITGroup},
		} {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				t.Parallel()
				e, jit := jitClashEnv(t, mode, "bob@example.com")
				id := forwardIdentity{name: "bob", uid: "uid-2", email: tc.email, groups: tc.groups}

				got := e.me(t, id)
				require.NotZero(t, got)
				assert.NotEqual(t, jit.ID, got)
				row := e.userByName(t, "bob@authentik:uid-2")
				assert.Equal(t, got, row.ID)
				assert.Equal(t, "forward-link", row.Source)
				assert.Equal(t, tc.groups == gateAdminGroup, row.IsAdmin != 0, "admin follows authz.groups only")
				assert.Equal(t, got, e.me(t, id), "a later request keeps the row")

				e.mintForward(t, id, "mcp:read")
				assert.Equal(t, 1, e.patOwners(t, got))
				assert.Zero(t, e.patOwners(t, jit.ID))
				if tc.groups == gateJITGroup {
					rr := e.forward(http.MethodGet, "/api/v1/users", "", id)
					assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
				}
			})
		}
	}
}

// One request with another email, or none, does not move the person off the
// forward-jit row.
func TestForwardJITClash_BackAfterAMismatch(t *testing.T) {
	t.Parallel()
	for name, uid := range map[string]string{"with uid": "uid-bob", "without uid": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, jit := jitClashEnv(t, auth.AuthModeForward, "bob@example.com")
			id := forwardIdentity{name: "bob", uid: uid, email: "bob@example.com", groups: gateAdminGroup}
			other := id
			other.email = "other@example.com"

			require.NotEqual(t, jit.ID, e.me(t, other))
			assert.Equal(t, jit.ID, e.me(t, id))
		})
	}
}

// Without requireEmailForJIT, a JIT-group member who sends no email does not
// adopt a forward-jit row that has one.
func TestForwardJITClash_EmaillessJITMember(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth, func(c *config.Config) { c.Auth.Forward.RequireEmailForJIT = false })
	ctx := context.Background()
	row, err := e.users.CreateForwardJITUser(ctx, "bob", "bob@example.com", true, time.Now().Unix(), "test")
	require.NoError(t, err)
	_, _, err = e.pats.Mint(ctx, row.ID, "bobs", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	id := forwardIdentity{name: "bob", uid: "uid-2", groups: gateJITGroup}

	got := clashEnv{gateEnv: e}.me(t, id)
	require.NotZero(t, got)
	assert.NotEqual(t, row.ID, got)
	rr := e.forward(http.MethodGet, "/api/v1/users/me/pats", "", id)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "bobs")
	rr = e.forward(http.MethodGet, "/api/v1/users", "", id)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
}
