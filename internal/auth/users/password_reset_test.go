package users

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// newPasswordResetService builds a Service + PasswordResetService
// against a fresh on-disk SQLite file, with migrations applied. Used
// by every test in this file; mirrors newTestService from
// users_test.go. The DB is returned alongside the service so tests
// can seed raw table rows (mfa_credentials / mfa_recovery_codes) for
// the Issue 10 clearing assertions.
func newPasswordResetService(t *testing.T, ttl time.Duration) (*Service, *PasswordResetService, *db.DB) {
	t.Helper()
	svc, reset, database, _ := newPasswordResetServiceWithPath(t, ttl, ServiceOptions{})
	return svc, reset, database
}

// newPasswordResetServiceWithPath is newPasswordResetService plus the
// database file's path, for the test that reads the login_audit rows
// straight from the file (the generated query layer does not select the
// details column).
func newPasswordResetServiceWithPath(t *testing.T, ttl time.Duration, opts ServiceOptions) (*Service, *PasswordResetService, *db.DB, string) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "users.db")
	database, err := db.Open(context.Background(), dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	svc := NewService(database, testSecretBase64, opts)
	reset := NewPasswordResetService(svc, PasswordResetServiceOptions{TokenTTL: ttl})
	return svc, reset, database, dbPath
}

// makeLocalUser inserts a local user with the given email so the
// password-reset path can find them via GetUserByEmailSource.
func makeLocalUser(t *testing.T, svc *Service, username, email, password string, isAdmin bool) int64 {
	t.Helper()
	hash, err := svc.HashPassword(password)
	require.NoError(t, err)
	var emailNS any = nil
	if email != "" {
		emailNS = email
	}
	created, err := svc.CreateLocalUser(
		context.Background(),
		username, emailFromAny(emailNS), password,
		isAdmin, time.Now().Unix(), "test",
	)
	require.NoError(t, err)
	_ = hash
	_ = emailNS
	return created.ID
}

// emailFromAny returns the email string from a possibly-nil value.
// Local helper so the test file doesn't have to import database/sql
// just to pass a null-string.
func emailFromAny(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestRequestPasswordReset_NoSuchUser_ReturnsFalse(t *testing.T) {
	_, reset, _ := newPasswordResetService(t, time.Hour)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "ghost@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	assert.False(t, ok, "no user exists -- request must return ok=false")
	assert.Empty(t, issue.PlaintextToken)
}

func TestRequestPasswordReset_HappyPath_MintsToken(t *testing.T) {
	const ttl = time.Hour
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	svc, reset, _, _ := newPasswordResetServiceWithPath(t, ttl, ServiceOptions{
		Now: func() time.Time { return now },
	})
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "correct horse battery staple", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotEmpty(t, issue.PlaintextToken, "operator-facing plaintext must be returned")
	assert.Greater(t, issue.Token.ID, int64(0))
	assert.Equal(t, now.Add(ttl), issue.ExpiresAt)
	assert.Equal(t, now.Add(ttl).Unix(), issue.Token.ExpiresAt)
}

func TestRequestPasswordReset_DisabledUser_SilentlyIgnored(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	// Non-admin: disabling the only (admin) account is refused by the
	// last-local-admin guard, which is not what this test is about.
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "correct horse battery staple", false)
	require.NoError(t, svc.DisableUser(context.Background(), id, time.Now()))
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	assert.False(t, ok, "disabled user must NOT get a token -- the response is enumeration-identical to no-such-user")
	assert.Empty(t, issue.PlaintextToken)
}

func TestConfirmPasswordReset_HappyPath(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)

	result, err := reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "new password 123", "127.0.0.1", "test")
	require.NoError(t, err)
	assert.Equal(t, id, result.User.ID)

	// Old password no longer works
	assert.ErrorIs(t, svc.VerifyPassword("old password", result.User.PasswordHash.String), ErrPasswordMismatch)
	// New password works
	assert.NoError(t, svc.VerifyPassword("new password 123", result.User.PasswordHash.String))
}

func TestConfirmPasswordReset_RejectsReusedToken(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)

	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "first new password", "127.0.0.1", "test")
	require.NoError(t, err)
	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "second new password", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound, "second attempt must fail with the same error as 'never existed' -- no enumeration of used vs. unknown")
}

func TestConfirmPasswordReset_RejectsExpiredToken(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, 50*time.Millisecond)
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)
	time.Sleep(60 * time.Millisecond) // comfortably past expiry
	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "new password 123", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound, "expired token must report the same error as never-existed")
}

func TestConfirmPasswordReset_RejectsShortPassword(t *testing.T) {
	_, reset, _ := newPasswordResetService(t, time.Hour)
	_, err := reset.ConfirmPasswordReset(context.Background(), "any-token", "short", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound, "short password should fail with the same generic error, not a 422 -- keeps confirm 1:1 with token validity")
}

func TestConfirmPasswordReset_RejectsEmptyToken(t *testing.T) {
	_, reset, _ := newPasswordResetService(t, time.Hour)
	_, err := reset.ConfirmPasswordReset(context.Background(), "", "any password here", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound)
}

func TestConfirmPasswordReset_RejectsTamperedToken(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)
	tampered := issue.PlaintextToken + "x" // length differs -> different sha256
	_, err = reset.ConfirmPasswordReset(context.Background(), tampered, "new password 123", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound)
}

func TestAdminResetPassword_RotatesAndReturnsNew(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", false)
	result, err := reset.AdminResetPassword(context.Background(), id, "admin:bob", "127.0.0.1", "test")
	require.NoError(t, err)
	assert.Equal(t, id, result.User.ID)
	assert.NotEmpty(t, result.NewPassword)
	assert.GreaterOrEqual(t, len(result.NewPassword), 16, "admin-issued passwords must be at least 16 chars")
	// Old password no longer works
	assert.ErrorIs(t, svc.VerifyPassword("old password", result.User.PasswordHash.String), ErrPasswordMismatch)
	// New password works
	assert.NoError(t, svc.VerifyPassword(result.NewPassword, result.User.PasswordHash.String))
}

func TestAdminResetPassword_NoSuchUser(t *testing.T) {
	_, reset, _ := newPasswordResetService(t, time.Hour)
	_, err := reset.AdminResetPassword(context.Background(), 9999, "admin:bob", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrUserNotFound)
}

func TestRevokeToken_Idempotent(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, reset.RevokeToken(context.Background(), issue.Token.ID))
	require.NoError(t, reset.RevokeToken(context.Background(), issue.Token.ID), "second revoke must succeed (the WHERE used_at IS NULL guard means zero rows, no error)")
	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "new password 123", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound, "revoked token cannot be consumed")
}

func TestListPending_OnlyUnconsumedAndUnexpired(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	_ = makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	_ = makeLocalUser(t, svc, "bob", "bob@example.com", "old password", false)
	// 3 tokens: 2 for alice, 1 for bob
	issue1, _, _ := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	issue2, _, _ := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	issue3, _, _ := reset.RequestPasswordReset(context.Background(), "bob@example.com", "127.0.0.1", "test")
	// Consume one
	_, err := reset.ConfirmPasswordReset(context.Background(), issue1.PlaintextToken, "new pwd 1", "127.0.0.1", "test")
	require.NoError(t, err)
	all, err := reset.ListPending(context.Background(), 100, 0)
	require.NoError(t, err)
	// Should be 2: the unconsumed alice token + the unconsumed bob token
	assert.Len(t, all, 2)
	ids := []int64{all[0].ID, all[1].ID}
	assert.Contains(t, ids, issue2.Token.ID)
	assert.Contains(t, ids, issue3.Token.ID)
}

func TestListPendingForUser_FiltersByUser(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	aliceID := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	bobID := makeLocalUser(t, svc, "bob", "bob@example.com", "old password", false)
	_, _, _ = reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	_, _, _ = reset.RequestPasswordReset(context.Background(), "bob@example.com", "127.0.0.1", "test")
	aliceTokens, err := reset.ListPendingForUser(context.Background(), aliceID)
	require.NoError(t, err)
	assert.Len(t, aliceTokens, 1)
	assert.Equal(t, aliceID, aliceTokens[0].UserID)
	bobTokens, err := reset.ListPendingForUser(context.Background(), bobID)
	require.NoError(t, err)
	assert.Len(t, bobTokens, 1)
	assert.Equal(t, bobID, bobTokens[0].UserID)
}

func TestTokenTTL_DefaultWhenZero(t *testing.T) {
	// The constructor must fall back to 24h when TokenTTL is zero
	// or negative -- the test exercises the zero case directly.
	_, reset, _ := newPasswordResetService(t, 0)
	assert.Equal(t, 24*time.Hour, reset.TokenTTL(), "zero TokenTTL should fall back to 24h")
}

// mintSessionForResetTest creates a session for a user, returning its
// cookie_id. Used by the session-revoke-on-reset tests below.
func mintSessionForResetTest(t *testing.T, svc *Service, userID int64) string {
	t.Helper()
	cookieID, _, err := svc.MintCookieValue()
	require.NoError(t, err)
	now := time.Now()
	_, err = svc.CreateSession(context.Background(), userID, cookieID, "127.0.0.1", "test", now.Add(time.Hour), now.Add(time.Minute))
	require.NoError(t, err)
	return cookieID
}

func TestConfirmPasswordReset_RevokesExistingSessions(t *testing.T) {
	// Self-service reset must revoke the target user's active sessions:
	// a session stolen alongside the compromised password must not
	// survive the rotation. Sessions are independent DB cookies
	// validated separately from password_hash, so just rotating the
	// hash is insufficient.
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	cookie1 := mintSessionForResetTest(t, svc, id)
	cookie2 := mintSessionForResetTest(t, svc, id)
	cookie3 := mintSessionForResetTest(t, svc, id)

	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)
	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "new password 123", "127.0.0.1", "test")
	require.NoError(t, err)

	for _, cid := range []string{cookie1, cookie2, cookie3} {
		sess, err := svc.GetSessionByCookieID(context.Background(), cid)
		require.NoError(t, err)
		assert.True(t, sess.RevokedAt.Valid, "session for cookie %s must be revoked after self-service reset", cid)
	}
}

func TestAdminResetPassword_RevokesExistingSessions(t *testing.T) {
	// Same security property as the self-service path, but for the
	// admin-initiated path: when an operator resets a user's password
	// (compromised credentials, lost device, offboarding), every
	// active session must be revoked, not just the password rotated.
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", false)
	cookie1 := mintSessionForResetTest(t, svc, id)
	cookie2 := mintSessionForResetTest(t, svc, id)

	_, err := reset.AdminResetPassword(context.Background(), id, "admin:bob", "127.0.0.1", "test")
	require.NoError(t, err)

	for _, cid := range []string{cookie1, cookie2} {
		sess, err := svc.GetSessionByCookieID(context.Background(), cid)
		require.NoError(t, err)
		assert.True(t, sess.RevokedAt.Valid, "session for cookie %s must be revoked after admin reset", cid)
	}
}

func TestConfirmPasswordReset_FailureDoesNotRevokeSessions(t *testing.T) {
	// A wrong-token confirm MUST NOT revoke sessions: a user
	// mistyping their token (or an attacker brute-forcing) would
	// lock the legitimate user out of their own session. The
	// 404-returning path runs the password-rotation logic only on
	// a successful consume (a row was returned by the CAS); a
	// ErrTokenNotFound return path does nothing.
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	cookie := mintSessionForResetTest(t, svc, id)

	_, err := reset.ConfirmPasswordReset(context.Background(), "this-is-not-a-real-token", "new password 123", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrTokenNotFound)

	sess, err := svc.GetSessionByCookieID(context.Background(), cookie)
	require.NoError(t, err)
	assert.False(t, sess.RevokedAt.Valid, "session must remain active on a failed (wrong-token) reset")
}

func TestAdminResetPassword_FailureDoesNotRevokeSessions(t *testing.T) {
	// Same as above for the admin path: a no-such-user target
	// returns ErrUserNotFound without touching the (non-existent)
	// user's sessions. This is a no-op for the (missing) user but
	// also guards against future bugs where a partially-applied
	// state could leak: a tx failure mid-rotation must not also
	// revoke sessions for an unrelated user.
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", false)
	cookie := mintSessionForResetTest(t, svc, id)

	_, err := reset.AdminResetPassword(context.Background(), 9999 /* not alice's id */, "admin:bob", "127.0.0.1", "test")
	assert.ErrorIs(t, err, ErrUserNotFound)

	sess, err := svc.GetSessionByCookieID(context.Background(), cookie)
	require.NoError(t, err)
	assert.False(t, sess.RevokedAt.Valid, "session must remain active when admin reset targets a non-existent user")
}

// TestConfirmPasswordReset_BadTokenDoesNotRevoke covers the
// no-side-effects invariant for the wrong-token case. The
// audit-row-content (outcome='bad-password', identifier=token hash
// prefix) is verified end-to-end in the HTTP-layer test in
// internal/httpapi/local_auth_routes_test.go; the
// underlying side-effect invariant (no session revocation on
// failure) is what the service-layer test guards. A future
// regression that swaps the CAS update for an unconditional
// session-revoke would break this test but not the HTTP one.
func TestConfirmPasswordReset_BadTokenDoesNotRevoke(t *testing.T) {
	svc, reset, _ := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)
	cookie := mintSessionForResetTest(t, svc, id)

	_, err := reset.ConfirmPasswordReset(context.Background(), "this-token-does-not-exist", "newpassword123", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, ErrTokenNotFound)

	// The session must remain active -- a failed confirm never
	// touches the user's session table.
	sess, err := svc.GetSessionByCookieID(context.Background(), cookie)
	require.NoError(t, err)
	assert.False(t, sess.RevokedAt.Valid, "session must remain active on a failed (wrong-token) confirm -- matches the no-side-effects invariant for ErrTokenNotFound")
}

// TestAdminResetPassword_PlaintextNeverReachesTheAuditTrail pins the
// invariant AdminResetPassword's doc comment states: the new plaintext
// exists in exactly one place, the HTTP response body.
//
// The login_audit table is append-only and retained, so a plaintext
// written there would be the one copy of the credential the rest of
// the system works to never make -- and rotating the password would
// not retire it, because the historical row would still hold it. This
// reads the rows straight from the database file: the generated query
// layer does not select the details column.
func TestAdminResetPassword_PlaintextNeverReachesTheAuditTrail(t *testing.T) {
	svc, reset, _, dbPath := newPasswordResetServiceWithPath(t, time.Hour, ServiceOptions{})
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", false)

	result, err := reset.AdminResetPassword(context.Background(), id, "admin:bob", "127.0.0.1", "test")
	require.NoError(t, err)
	require.NotEmpty(t, result.NewPassword)

	raw, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })

	rows, err := raw.QueryContext(context.Background(), "SELECT COALESCE(details, '') FROM login_audit")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	seen := 0
	for rows.Next() {
		var details string
		require.NoError(t, rows.Scan(&details))
		seen++
		assert.NotContains(t, details, result.NewPassword,
			"the admin-reset plaintext must not be written to the audit trail")
	}
	require.NoError(t, rows.Err())
	assert.Greater(t, seen, 0, "the admin reset should have written at least one audit row")
}

// TestAdminResetPassword_ClearsMFACredentials pins Issue 10 (PR #459
// review): admin-initiated password reset must delete the target
// user's mfa_credentials and mfa_recovery_codes rows. Without this
// clear, a user who lost phone + recovery codes would be permanently
// locked out: /mfa/disable requires a valid TOTP, so neither the
// user nor an admin can disable MFA after the reset.
//
// The test directly inserts the credential and recovery rows via
// ExecInTx (no MFA service needed -- just the raw table writes).
// Asserts both rows are gone after AdminResetPassword.
func TestAdminResetPassword_ClearsMFACredentials(t *testing.T) {
	svc, reset, database := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", false)

	_, err := database.ExecInTx(context.Background(),
		"INSERT INTO mfa_credentials (user_id, secret_encrypted, algo, digits, period, last_used_step, recovery_code_salt) VALUES (?1, ?2, ?3, ?4, ?5, 0, ?6)",
		id, "v1:dummy", "SHA1", 6, 30, "salt-1234567890",
	)
	require.NoError(t, err)
	_, err = database.ExecInTx(context.Background(),
		"INSERT INTO mfa_recovery_codes (user_id, code_hash) VALUES (?1, ?2)",
		id, "hash1",
	)
	require.NoError(t, err)
	_, err = database.ExecInTx(context.Background(),
		"INSERT INTO mfa_recovery_codes (user_id, code_hash) VALUES (?1, ?2)",
		id, "hash2",
	)
	require.NoError(t, err)

	_, err = reset.AdminResetPassword(context.Background(), id, "admin:bob", "127.0.0.1", "test")
	require.NoError(t, err)

	// mfa_credentials row for this user must be gone.
	_, err = database.Reader.GetMFACredentials(context.Background(), id)
	assert.ErrorIs(t, err, sql.ErrNoRows, "mfa_credentials row must be cleared by admin reset")

	// mfa_recovery_codes rows for this user must be gone.
	count, err := database.Reader.CountRecoveryCodesForUser(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, int64(0), count, "mfa_recovery_codes rows must be cleared by admin reset")
}

// TestConfirmPasswordReset_KeepsMFACredentials pins the opposite of the
// admin path: the self-service confirm must NOT clear MFA. The token is
// delivered out of band (email), so whoever holds it controls the
// mailbox, not necessarily the account; clearing MFA here turned mailbox
// access into a full account takeover (mint token, set password, log in
// with no second factor).
func TestConfirmPasswordReset_KeepsMFACredentials(t *testing.T) {
	svc, reset, database := newPasswordResetService(t, time.Hour)
	id := makeLocalUser(t, svc, "alice", "alice@example.com", "old password", true)

	_, err := database.ExecInTx(context.Background(),
		"INSERT INTO mfa_credentials (user_id, secret_encrypted, algo, digits, period, last_used_step, recovery_code_salt) VALUES (?1, ?2, ?3, ?4, ?5, 0, ?6)",
		id, "v1:dummy", "SHA1", 6, 30, "salt-1234567890",
	)
	require.NoError(t, err)
	_, err = database.ExecInTx(context.Background(),
		"INSERT INTO mfa_recovery_codes (user_id, code_hash) VALUES (?1, ?2)",
		id, "hash1",
	)
	require.NoError(t, err)

	issue, ok, err := reset.RequestPasswordReset(context.Background(), "alice@example.com", "127.0.0.1", "test")
	require.NoError(t, err)
	require.True(t, ok)

	_, err = reset.ConfirmPasswordReset(context.Background(), issue.PlaintextToken, "new password 123", "127.0.0.1", "test")
	require.NoError(t, err)

	_, err = database.Reader.GetMFACredentials(context.Background(), id)
	assert.NoError(t, err, "mfa_credentials row must survive a self-service reset confirm")

	count, err := database.Reader.CountRecoveryCodesForUser(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count, "mfa_recovery_codes rows must survive a self-service reset confirm")
}
