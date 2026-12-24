package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const clashStoredName = "alice@authentik:uid-2"

// clashEnv is a server with a local admin "alice" and the forward identity
// of somebody the proxy also calls "alice".
type clashEnv struct {
	gateEnv
	cookie  string
	localID int64
	fwd     forwardIdentity
}

func newClashEnv(t *testing.T, mode auth.AuthMode, groups string) clashEnv {
	t.Helper()
	e := newGateEnv(t, mode)
	cookie, localID := mintSessionForUser(t, e.db, e.users, "alice", true, "local")
	// The keys CreateLocalUser writes.
	_, err := e.db.ExecInTx(context.Background(),
		"UPDATE users SET auth_provider = 'local', external_uid = username WHERE id = ?1", localID)
	require.NoError(t, err)
	return clashEnv{gateEnv: e, cookie: cookie, localID: localID,
		fwd: forwardIdentity{name: "alice", uid: "uid-2", email: "alice@idp.example.com", groups: groups}}
}

func (e clashEnv) local() int {
	return e.do(withSessionCookie(http.MethodGet, "/api/v1/me", e.cookie, nil)).Code
}

// me returns the attribution user id /api/v1/me resolves for id.
func (e clashEnv) me(t *testing.T, id forwardIdentity) int64 {
	t.Helper()
	rr := e.forward(http.MethodGet, "/api/v1/me", "", id)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct{ AttributionUserID int64 }
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out.AttributionUserID
}

func TestAccountGate_UsernameClash_OwnRow(t *testing.T) {
	t.Parallel()
	for _, mode := range []auth.AuthMode{auth.AuthModeForward, auth.AuthModeBoth} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			e := newClashEnv(t, mode, "viewers")
			before := e.userByName(t, "alice")

			fwdID := e.me(t, e.fwd)
			require.NotZero(t, fwdID)
			assert.NotEqual(t, e.localID, fwdID)
			row := e.userByName(t, clashStoredName)
			assert.Equal(t, fwdID, row.ID)
			assert.Equal(t, "forward-link", row.Source)
			assert.Zero(t, row.IsAdmin, "the local account's admin status is not inherited")
			assert.Equal(t, fwdID, e.me(t, e.fwd), "a later request keeps the row")
			assert.Equal(t, before, e.userByName(t, "alice"), "the local row is untouched")

			token := e.mintForward(t, e.fwd, "mcp:read")
			owned, err := e.db.Reader.ListUserPATs(context.Background(), sqlcgen.ListUserPATsParams{UserID: fwdID, Limit: 10})
			require.NoError(t, err)
			assert.Len(t, owned, 1)
			assert.NotEmpty(t, token)
		})
	}
}

func TestAccountGate_UsernameClash_DisableForward(t *testing.T) {
	t.Parallel()
	e := newClashEnv(t, auth.AuthModeBoth, "viewers")
	fwdID := e.me(t, e.fwd)

	rr := e.do(withSessionCookie(http.MethodPost, "/api/v1/admin/users/"+itoa(fwdID)+"/disable", e.cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", e.fwd))
	assert.Equal(t, http.StatusOK, e.local())

	// Losing the uid header does not shed the flag.
	noUID := e.fwd
	noUID.uid = ""
	assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", noUID))

	// Somebody else under the same username is a third identity.
	other := e.fwd
	other.uid, other.email = "uid-3", "other@idp.example.com"
	otherID := e.me(t, other)
	assert.NotZero(t, otherID)
	assert.NotContains(t, []int64{fwdID, e.localID}, otherID)

	list := e.do(withSessionCookie(http.MethodGet, "/api/v1/users?q=alice", e.cookie, nil))
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var out struct{ Users []attributionUserDTO }
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &out))
	names := map[string]bool{}
	for _, u := range out.Users {
		names[u.Username] = u.DisabledAt != nil
	}
	assert.Equal(t, map[string]bool{"alice": false, clashStoredName: true, "alice@authentik:uid-3": false}, names)
}

func TestAccountGate_UsernameClash_DisableLocal(t *testing.T) {
	t.Parallel()
	for name, uid := range map[string]string{"with uid": "uid-2", "without uid": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newClashEnv(t, auth.AuthModeBoth, "viewers")
			e.fwd.uid = uid
			fwdID := e.me(t, e.fwd)
			require.NotZero(t, fwdID)

			e.setDisabled(t, e.localID, true)
			assertDisabled(t, e.do(withSessionCookie(http.MethodGet, "/api/v1/me", e.cookie, nil)))
			assert.Equal(t, fwdID, e.me(t, e.fwd))
		})
	}
}

// A JIT-group member cannot get a forward-jit row under a taken username:
// they get their own forward-link row and none of the local admin rights.
func TestAccountGate_UsernameClash_JITGroup(t *testing.T) {
	t.Parallel()
	e := newClashEnv(t, auth.AuthModeBoth, gateJITGroup)
	fwdID := e.me(t, e.fwd)
	require.NotZero(t, fwdID)
	assert.NotEqual(t, e.localID, fwdID)
	row := e.userByName(t, clashStoredName)
	assert.Equal(t, "forward-link", row.Source)
	assert.Zero(t, row.IsAdmin)
	rr := e.forward(http.MethodGet, "/api/v1/users", "", e.fwd)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	n, err := e.db.Reader.CountUsersFiltered(context.Background(), sqlcgen.CountUsersFilteredParams{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), n, "system, local and forward-link")
}
