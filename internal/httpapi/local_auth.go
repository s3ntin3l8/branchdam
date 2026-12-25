package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/mfa"
	"github.com/s3ntin3l8/branchdam/internal/auth/ratelimit"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/email"
)

// errSetupComplete is the sentinel the setup handler returns when
// the count-check inside its InTx closure finds users already exist.
// Translated to 404 at the handler boundary.
var errSetupComplete = errors.New("setup already complete")

// localAuthHandlers bundles the wiring the local-auth endpoints need.
// Constructed once at startup in registerLocalAuthRoutes; carries the
// user service, login rate limiter, and session middleware (which
// knows the cookie name + timeouts).
type localAuthHandlers struct {
	users               *users.Service
	loginLimiter        *ratelimit.Limiter
	resetLimiter        *ratelimit.Limiter
	sessionMw           *session.Middleware
	reset               *users.PasswordResetService
	email               email.Notifier
	mfa                 *mfa.Service
	mfaChallengeLimiter *ratelimit.Limiter
	mfaDisableLimiter   *ratelimit.Limiter
	log                 *slog.Logger
	authMode            auth.AuthMode
	jit                 auth.JITProvisioner

	// resetSlots bounds in-flight password-reset background jobs
	// (password_reset.go's dispatchPasswordResetRequest); resetJobs
	// lets tests wait for them.
	resetSlots chan struct{}
	resetJobs  sync.WaitGroup
}

// registerLocalAuthRoutes mounts /api/v1/setup/status,
// /api/v1/setup/admin, /api/v1/login, and DELETE /api/v1/session
// directly on the mux (Huma's response model is JSON-only; these
// endpoints must write Set-Cookie headers, which Huma's response
// pipeline doesn't expose cleanly). The password-reset endpoints
// (PR #409) mount in the same file because they share the rate-
// limiter and the IP-extraction logic; see password_reset.go.
func (s *Server) registerLocalAuthRoutes(mux *http.ServeMux) {
	if s.localAuth == nil {
		// Local auth disabled. The setup endpoints 503; the session
		// DELETE endpoint is a no-op. We mount them anyway so a
		// SPA accidentally hitting them in forward-only mode gets a
		// clean response, not a 404. Disable and enable work on
		// forward-auth accounts (forward_users.go).
		mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatusNoLocal)
		mux.HandleFunc("POST /api/v1/setup/admin", s.handleSetupAdminNoLocal)
		mux.HandleFunc("POST /api/v1/login", s.handleLoginNoLocal)
		mux.HandleFunc("DELETE /api/v1/session", s.handleLogoutNoLocal)
		mux.HandleFunc("POST /api/v1/password-reset/request", s.handlePasswordResetRequestNoLocal)
		mux.HandleFunc("POST /api/v1/password-reset/confirm", s.handlePasswordResetConfirmNoLocal)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/reset-password", s.handleAdminResetPasswordNoLocal)
		mux.HandleFunc("POST /api/v1/admin/users", s.handleAdminCreateUserNoLocal)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/disable", s.handleForwardDisableUser)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/enable", s.handleForwardEnableUser)
		mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.handleAdminUpdateUserNoLocal)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/revoke-sessions", s.handleAdminRevokeSessionsNoLocal)
		return
	}
	mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/v1/setup/admin", s.handleSetupAdmin)
	mux.HandleFunc("POST /api/v1/login", s.handleLogin)
	mux.HandleFunc("DELETE /api/v1/session", s.handleLogout)
	mux.HandleFunc("POST /api/v1/password-reset/request", s.handlePasswordResetRequest)
	mux.HandleFunc("POST /api/v1/password-reset/confirm", s.handlePasswordResetConfirm)
	mux.HandleFunc("POST /api/v1/admin/users/{id}/reset-password", s.handleAdminResetPassword)
	mux.HandleFunc("POST /api/v1/admin/users", s.handleAdminCreateUser)
	mux.HandleFunc("POST /api/v1/admin/users/{id}/disable", s.handleAdminDisableUser)
	mux.HandleFunc("POST /api/v1/admin/users/{id}/enable", s.handleAdminEnableUser)
	mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.handleAdminUpdateUser)
	mux.HandleFunc("POST /api/v1/admin/users/{id}/revoke-sessions", s.handleAdminRevokeSessions)
	s.registerMFARoutes(mux)
}

// --- /api/v1/setup/status ---

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.localAuth.users.CountUsers(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "count users: "+err.Error())
		return
	}
	mode := string(s.localAuth.authMode)
	writeJSON(w, http.StatusOK, map[string]any{
		"readyForSetup": n == 0,
		"mode":          mode,
	})
}

// --- /api/v1/setup/admin ---

func (s *Server) handleSetupAdmin(w http.ResponseWriter, r *http.Request) {
	if s.localAuth.authMode == auth.AuthModeForward {
		writeJSONError(w, http.StatusConflict, "setup form is only available when auth.mode is 'local' or 'both'")
		return
	}
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	username := strings.TrimSpace(body.Username)
	email := strings.TrimSpace(body.Email)
	if username == "" || len(body.Password) < 8 {
		writeJSONError(w, http.StatusUnprocessableEntity, "username required and password must be at least 8 characters")
		return
	}

	// TOCTOU-safe setup (Hermes #407 review): wrap the count-check +
	// create in a single write transaction. The writer pool has
	// SetMaxOpenConns(1) (AGENTS.md invariant #2), which alone
	// serializes the two queries, but doing the whole sequence inside
	// one tx makes the atomicity obvious in the code and survives any
	// future move to a multi-writer pool. The setup token is implicit:
	// the count being zero IS the token.
	var userID int64
	now := clock.Now()
	ctx := r.Context()
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		count, err := q.CountUsers(ctx)
		if err != nil {
			return fmt.Errorf("count users: %w", err)
		}
		if count > 0 {
			return errSetupComplete
		}
		hash, err := s.localAuth.users.HashPassword(body.Password)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
		var emailNS sql.NullString
		if email != "" {
			emailNS = sql.NullString{String: email, Valid: true}
		}
		created, err := q.CreateLocalUser(ctx, sqlcgen.CreateLocalUserParams{
			Username:     username,
			Email:        emailNS,
			PasswordHash: sql.NullString{String: hash, Valid: true},
			IsAdmin:      1,
			CreatedAt:    now.Unix(),
			CreatedBy:    "setup",
		})
		if err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		userID = created.ID
		return nil
	})
	if errors.Is(err, errSetupComplete) {
		writeJSONError(w, http.StatusNotFound, "setup already complete")
		return
	}
	// CountUsers ignores the system rows (the boot-provisioned "system"
	// sentinel), but their usernames are still taken: the one failure here
	// that the request body causes. HashPassword (argon2id) rejects no input.
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: users.username") {
		writeJSONError(w, http.StatusUnprocessableEntity, "username is already taken")
		return
	}
	if err != nil {
		// Anonymous caller: the driver text goes to the log only.
		s.log.Error("request failed", "detail", "create admin", "err", sanitizeForLog(err.Error()))
		writeJSONError(w, http.StatusInternalServerError, "create admin")
		return
	}

	_, cookieValue, err := s.localAuth.users.MintCookieValue()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "mint cookie: "+err.Error())
		return
	}
	cookieID, _, err := splitCookieValue(cookieValue)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "parse cookie: "+err.Error())
		return
	}
	_, err = s.localAuth.users.CreateSession(r.Context(), userID, cookieID, clientIP(s, r), r.UserAgent(), now.Add(s.localAuth.sessionMw.AbsoluteTimeout()), now.Add(s.localAuth.sessionMw.IdleTimeout()))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "create session: "+err.Error())
		return
	}
	s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{Int64: userID, Valid: true}, username, "local", "ok", clientIP(s, r), r.UserAgent(), "{}")

	maxAge := int(s.localAuth.sessionMw.AbsoluteTimeout().Seconds())
	s.localAuth.sessionMw.SetSessionCookie(w, r, cookieValue, maxAge, s.cfg().HTTP.TrustedProxies)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- /api/v1/login ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.localAuth.authMode == auth.AuthModeForward {
		writeJSONError(w, http.StatusConflict, "login form is only available when auth.mode is 'local' or 'both'")
		return
	}

	ip := clientIP(s, r)
	d, release := s.localAuth.loginLimiter.Begin(ip)
	defer release()
	if !d.Allowed {
		w.Header().Set("Retry-After", formatRetryAfter(d.RetryAfter))
		writeJSONError(w, http.StatusTooManyRequests, "rate limited; retry after "+d.RetryAfter.String())
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	username := strings.TrimSpace(body.Username)

	user, err := s.localAuth.users.GetUserByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			s.localAuth.loginLimiter.RecordFailure(ip)
			s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{}, username, "local", "no-such-user", ip, r.UserAgent(), "{}")
			// Constant-time-ish: still verify a dummy hash so the
			// response timing is similar to a real failure.
			_ = s.localAuth.users.VerifyPassword(body.Password, "$argon2id$v=19$m=19456,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
			writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "lookup user: "+err.Error())
		return
	}
	if !user.PasswordHash.Valid {
		// Same cost and throttling as an unknown user / wrong password,
		// so a password-less (e.g. forward-JIT) account is not
		// distinguishable by timing or by escaping the rate limit.
		_ = s.localAuth.users.VerifyPassword(body.Password, "$argon2id$v=19$m=19456,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
		s.localAuth.loginLimiter.RecordFailure(ip)
		s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{}, username, "local", "no-such-user", ip, r.UserAgent(), "{}")
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if err := s.localAuth.users.VerifyPassword(body.Password, user.PasswordHash.String); err != nil {
		s.localAuth.loginLimiter.RecordFailure(ip)
		s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{Int64: user.ID, Valid: true}, username, "local", "bad-password", ip, r.UserAgent(), "{}")
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if user.DisabledAt.Valid {
		// Same response and limiter accounting as a wrong password.
		// A distinct "account disabled" 403 (and no limiter hit) told
		// the caller the password they guessed was right, so a
		// disabled account could be brute-forced without throttling
		// and its password tried elsewhere. The audit row keeps the
		// precise reason for the operator.
		s.localAuth.loginLimiter.RecordFailure(ip)
		s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{Int64: user.ID, Valid: true}, username, "local", "user-disabled", ip, r.UserAgent(), "{}")
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	// Check if MFA is enabled.
	mfaEnabled := s.localAuth.mfa != nil && s.localAuth.mfa.HasMFA(r.Context(), user.ID)

	now := clock.Now()
	_, cookieValue, err := s.localAuth.users.MintCookieValue()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "mint cookie: "+err.Error())
		return
	}
	cookieID, _, err := splitCookieValue(cookieValue)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "parse cookie: "+err.Error())
		return
	}
	_, err = s.localAuth.users.CreateSession(r.Context(), user.ID, cookieID, ip, r.UserAgent(), now.Add(s.localAuth.sessionMw.AbsoluteTimeout()), now.Add(s.localAuth.sessionMw.IdleTimeout()))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "create session: "+err.Error())
		return
	}
	s.localAuth.loginLimiter.RecordSuccess(ip)

	maxAge := int(s.localAuth.sessionMw.AbsoluteTimeout().Seconds())
	s.localAuth.sessionMw.SetSessionCookie(w, r, cookieValue, maxAge, s.cfg().HTTP.TrustedProxies)

	if mfaEnabled {
		s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{Int64: user.ID, Valid: true}, username, "local", "mfa-required", ip, r.UserAgent(), "{}")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mfaRequired": true})
		return
	}

	s.localAuth.users.WriteLoginAudit(r.Context(), sql.NullInt64{Int64: user.ID, Valid: true}, username, "local", "ok", ip, r.UserAgent(), "{}")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- /api/v1/session (DELETE = logout) ---

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// Revoke the current session by cookie, if present. Then clear the cookie.
	if cookie, err := r.Cookie(s.localAuth.sessionMw.CookieName()); err == nil {
		if cookieID, err := s.localAuth.users.VerifyCookieValue(cookie.Value); err == nil && cookieID != "" {
			sess, err := s.localAuth.users.GetSessionByCookieID(r.Context(), cookieID)
			if err == nil {
				_ = s.localAuth.users.RevokeSession(r.Context(), sess.ID)
			}
		}
	}
	s.localAuth.sessionMw.ClearSessionCookie(w, r, s.cfg().HTTP.TrustedProxies)
	w.WriteHeader(http.StatusNoContent)
}

// --- "not configured" stubs (local auth disabled at startup) ---

func (s *Server) handleSetupStatusNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"readyForSetup": false, "mode": "forward"})
}
func (s *Server) handleSetupAdminNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleLoginNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleLogoutNoLocal(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) handlePasswordResetRequestNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handlePasswordResetConfirmNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleAdminResetPasswordNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleAdminCreateUserNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleAdminUpdateUserNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}
func (s *Server) handleAdminRevokeSessionsNoLocal(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
}

// handleAdminCreateUser: POST /api/v1/admin/users
// (admin-only, gated by requireSettingsAdmin)
func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		IsAdmin  bool   `json:"isAdmin"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	username := strings.TrimSpace(body.Username)
	email := strings.TrimSpace(body.Email)
	if username == "" {
		writeJSONError(w, http.StatusUnprocessableEntity, "username is required")
		return
	}
	password := body.Password
	var temporaryPassword string
	if password == "" {
		var err error
		temporaryPassword, err = users.RandomStrongPassword(16)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "generate password: "+err.Error())
			return
		}
		password = temporaryPassword
	} else if len(password) < 8 {
		writeJSONError(w, http.StatusUnprocessableEntity, "password must be at least 8 characters")
		return
	}

	actor := adminActorName(r)
	now := clock.Now().Unix()
	user, err := s.localAuth.users.CreateLocalUser(r.Context(), username, email, password, body.IsAdmin, now, actor)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			if strings.Contains(err.Error(), "email") {
				writeJSONError(w, http.StatusConflict, "email is already taken")
				return
			}
			writeJSONError(w, http.StatusConflict, "username is already taken")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "create user: "+err.Error())
		return
	}

	respUser := map[string]any{
		"id":           user.ID,
		"username":     user.Username,
		"isAdmin":      user.IsAdmin == 1,
		"source":       user.Source,
		"authProvider": user.AuthProvider,
		"externalUid":  user.ExternalUid,
		"createdAt":    user.CreatedAt,
		"createdBy":    user.CreatedBy,
		"lastSeenAt":   user.LastSeenAt,
	}
	if user.Email.Valid {
		respUser["email"] = user.Email.String
	}
	resp := map[string]any{
		"user": respUser,
	}
	if temporaryPassword != "" {
		resp["temporaryPassword"] = temporaryPassword
		resp["shownOnceNotice"] = "Copy this password now; we won't show it again."
	}
	if s.audit != nil {
		details := map[string]any{
			"username": user.Username,
			"isAdmin":  user.IsAdmin == 1,
			"source":   user.Source,
		}
		if user.Email.Valid {
			details["email"] = user.Email.String
		}
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), audit.EventUserCreated, "user", strconv.FormatInt(user.ID, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for user create", "error", err)
		}
	}
	writeJSON(w, http.StatusCreated, resp)
}

// handleAdminDisableUser: POST /api/v1/admin/users/{id}/disable
// (admin-only, gated by requireSettingsAdmin)
func (s *Server) handleAdminDisableUser(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return
	}
	if localUser, ok := auth.FromUser(r.Context()); ok && localUser.UserID == id {
		writeJSONError(w, http.StatusBadRequest, "cannot disable current user")
		return
	}
	// A forward-auth admin has no LocalUserView; the account gate would
	// lock them out of undoing this.
	own, err := s.isOwnForwardAccount(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "resolve current user: "+err.Error())
		return
	}
	if own {
		writeJSONError(w, http.StatusBadRequest, "cannot disable current user")
		return
	}
	if _, err := s.localAuth.users.GetUserByID(r.Context(), id); err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			writeJSONError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "get user: "+err.Error())
		return
	}
	now := clock.Now()
	if err := s.localAuth.users.DisableUser(r.Context(), id, now); err != nil {
		if errors.Is(err, users.ErrLastLocalAdmin) {
			writeJSONError(w, http.StatusConflict, "cannot disable the last active local admin")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "disable user: "+err.Error())
		return
	}
	if s.audit != nil {
		details := map[string]any{
			"id": id,
		}
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), audit.EventUserDisabled, "user", strconv.FormatInt(id, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for user disable", "error", err)
		}
	}
	s.broadcastUserState()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"id":         id,
		"disabledAt": now.Unix(),
	})
}

// handleAdminUpdateUser: PATCH /api/v1/admin/users/{id}
// (admin-only, gated by requireSettingsAdmin). Toggles is_admin. Re-enabling
// a disabled account is handled by POST /api/v1/admin/users/{id}/enable.
func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return
	}
	if localUser, ok := auth.FromUser(r.Context()); ok && localUser.UserID == id {
		writeJSONError(w, http.StatusBadRequest, "cannot modify current user")
		return
	}
	user, err := s.localAuth.users.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			writeJSONError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "get user: "+err.Error())
		return
	}

	var body struct {
		IsAdmin *bool `json:"isAdmin"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	changed := false

	if body.IsAdmin != nil {
		newAdmin := *body.IsAdmin
		if (user.IsAdmin != 0) != newAdmin {
			if err := s.localAuth.users.SetAdmin(r.Context(), id, newAdmin); err != nil {
				if errors.Is(err, users.ErrLastLocalAdmin) {
					writeJSONError(w, http.StatusConflict, "cannot demote the last active local admin")
					return
				}
				writeJSONError(w, http.StatusInternalServerError, "set admin: "+err.Error())
				return
			}
			changed = true
		}
	}

	if !changed {
		writeJSONError(w, http.StatusBadRequest, "no changes requested")
		return
	}

	// Re-fetch to return updated state
	user, err = s.localAuth.users.GetUserByID(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "re-fetch user: "+err.Error())
		return
	}

	if s.audit != nil {
		details := map[string]any{"action": "set_admin", "isAdmin": *body.IsAdmin}
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), audit.EventUserUpdated, "user", strconv.FormatInt(id, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for user update", "error", err)
		}
	}

	respUser := map[string]any{
		"id":           user.ID,
		"username":     user.Username,
		"isAdmin":      user.IsAdmin == 1,
		"source":       user.Source,
		"authProvider": user.AuthProvider,
		"externalUid":  user.ExternalUid,
		"createdAt":    user.CreatedAt,
		"createdBy":    user.CreatedBy,
		"lastSeenAt":   user.LastSeenAt,
	}
	if user.Email.Valid {
		respUser["email"] = user.Email.String
	}
	if user.DisabledAt.Valid {
		respUser["disabledAt"] = user.DisabledAt.Int64
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": respUser})
}

// handleAdminEnableUser: POST /api/v1/admin/users/{id}/enable
// (admin-only, gated by requireSettingsAdmin). Clears disabled_at.
func (s *Server) handleAdminEnableUser(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return
	}
	user, err := s.localAuth.users.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			writeJSONError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "get user: "+err.Error())
		return
	}
	if !user.DisabledAt.Valid {
		writeJSONError(w, http.StatusBadRequest, "user is not disabled")
		return
	}
	if err := s.localAuth.users.ReenableUser(r.Context(), id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "re-enable user: "+err.Error())
		return
	}
	if s.audit != nil {
		details := map[string]any{"action": "enable"}
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), audit.EventUserUpdated, "user", strconv.FormatInt(id, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for user enable", "error", err)
		}
	}
	s.broadcastUserState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// broadcastUserState nudges open pages after a disable or enable: the
// companion pairing list shows each device owner's disabled state.
func (s *Server) broadcastUserState() {
	if s.hub != nil {
		s.hub.Broadcast()
	}
}

// handleAdminRevokeSessions: POST /api/v1/admin/users/{id}/revoke-sessions
// (admin-only, gated by requireSettingsAdmin). Logs the user out everywhere.
func (s *Server) handleAdminRevokeSessions(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return
	}
	if localUser, ok := auth.FromUser(r.Context()); ok && localUser.UserID == id {
		writeJSONError(w, http.StatusBadRequest, "cannot revoke your own sessions")
		return
	}
	if _, err := s.localAuth.users.GetUserByID(r.Context(), id); err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			writeJSONError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "get user: "+err.Error())
		return
	}
	count, err := s.localAuth.users.RevokeAllUserSessions(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "revoke sessions: "+err.Error())
		return
	}
	if s.audit != nil {
		details := map[string]any{
			"id":           id,
			"revokedCount": count,
		}
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), audit.EventUserSessionsRevoked, "user", strconv.FormatInt(id, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for revoke sessions", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"id":           id,
		"revokedCount": count,
	})
}

// --- helpers ---

// clientIP returns the originating client IP. Honors X-Forwarded-For
// ONLY when (a) a non-empty http.trustedProxies list is configured AND
// (b) the direct connection came from one of those proxies. When no
// proxies are configured, falls back to r.RemoteAddr verbatim -- the
// X-Forwarded-For header is meaningless without a proxy in front, and
// trusting it unconditionally would let a direct client spoof the
// source IP and bypass the /login rate limiter.
//
// Wired through the Server so the live-resolved config is consulted.
func clientIP(s *Server, r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remoteIP, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	trusted := currentTrustedProxies(s)
	// Hermes Critical (#407): when no proxies are configured, the
	// X-Forwarded-For header MUST be ignored. isTrustedProxy's nil =>
	// true behavior is a backward-compat default for header-rewriting
	// features (requestOrigin, Secure-cookie auto-detection) that
	// degrade gracefully on misconfiguration; the rate limiter cannot
	// afford that default -- an attacker who sets the header directly
	// to a rotating IP would otherwise bypass the brute-force control.
	if len(trusted) == 0 {
		return remoteIP.String()
	}
	if !isTrustedProxy(remoteIP.String(), trusted) {
		return remoteIP.String()
	}
	// X-Forwarded-For is appended to by every hop, so only the entries the
	// trusted proxies themselves wrote are believable: walk right-to-left,
	// skip hops that are explicitly-listed proxies, and take the first
	// remaining entry. The leftmost entry is client-controlled and must
	// never be used on its own. (A bare "*" entry can't classify hops, so
	// the rightmost entry -- what the adjacent proxy appended -- wins.)
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		var explicit []string
		for _, e := range trusted {
			if e = strings.TrimSpace(e); e != "" && e != "*" {
				explicit = append(explicit, e)
			}
		}
		hops := strings.Split(fwd, ",")
		for i := len(hops) - 1; i >= 0; i-- {
			hop := strings.TrimSpace(hops[i])
			if hop == "" {
				continue
			}
			if len(explicit) > 0 && isTrustedProxy(hop, explicit) {
				continue
			}
			if _, err := netip.ParseAddr(hop); err != nil {
				break
			}
			return hop
		}
	}
	return remoteIP.String()
}

// passwordResetBaseURL returns the operator-declared base URL to embed
// in an outbound password-reset email, and whether one is configured.
//
// This deliberately has NO fallback to the inbound request's Host
// header (or X-Forwarded-Proto/r.URL), for ANY provider -- including
// provider=log. Earlier revisions fell back to the request when
// auth.email.baseURL was unset; that let an attacker send a reset
// request with a spoofed Host header and have the victim's email
// carry a reset link pointing at the attacker's domain, handing over
// the one-time token on click (CWE-640). A later revision tried to
// keep the fallback for provider=log only (reasoning that logSender
// never transmits externally, so there's no real victim inbox for
// that branch) -- but CodeQL's go/email-content-injection query
// resolves Send through the email.Notifier INTERFACE and can't see
// that a provider string comparison guarantees which concrete Send
// implementation runs, so it conservatively re-flagged the Host-
// derived value as reaching smtpSender.Send's parameters regardless
// (verified live on PR #460: the alert reopened on that revision).
// The caller must skip sending the reset email entirely when ok is
// false, for every provider -- see handlePasswordResetRequest.
func passwordResetBaseURL(s *Server) (baseURL string, ok bool) {
	cfg := s.cfg()
	if cfg == nil || cfg.Auth.Email.BaseURL == "" {
		return "", false
	}
	return strings.TrimRight(cfg.Auth.Email.BaseURL, "/"), true
}

// currentTrustedProxies reads s.cfg().HTTP.TrustedProxies through a
// thin indirection so tests can stub it without exporting a mutable
// package variable. Nil/empty is intentional: it means "no proxy in
// front" and triggers the safe default in clientIP (no header trust).
func currentTrustedProxies(s *Server) []string {
	if s == nil {
		return nil
	}
	cfg := s.cfg()
	if cfg == nil {
		return nil
	}
	return cfg.HTTP.TrustedProxies
}

func splitCookieValue(v string) (cookieID, hmacHex string, err error) {
	dot := strings.IndexByte(v, '.')
	if dot < 0 || dot == 0 || dot == len(v)-1 {
		return "", "", errors.New("malformed cookie value")
	}
	return v[:dot], v[dot+1:], nil
}

func formatRetryAfter(d time.Duration) string {
	secs := int(d.Seconds() + 0.5)
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

// writeJSON is the localAuth file's small JSON helper. Avoids colliding
// with web_upload.go's writeJSONError (different shapes: writeJSON
// here returns a 200 body; writeJSONError elsewhere writes an error).
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSONError(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"$schema": "https://huma.rocks/schema/error.json",
		"title":   http.StatusText(status),
		"status":  status,
		"detail":  detail,
	})
}
