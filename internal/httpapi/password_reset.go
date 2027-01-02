// Package httpapi is branchDAM's HTTP surface: middleware chain, the
// Huma-generated REST API, the SSE progress stream, and the embedded SPA
// fallback.
//
// Password-reset HTTP handlers (PR #409). Three endpoints:
//
//	POST /api/v1/password-reset/request   -- no auth, 200 always
//	POST /api/v1/password-reset/confirm   -- no auth, 200 / 404
//	POST /api/v1/admin/users/{id}/reset-password   -- admin-only, returns new password
//
// The /request handler's background job emits a slog.WARN with only
// numeric fields (user_id, token_id, expires_at). The plaintext token and the
// request IP/User-Agent are deliberately NOT logged here. The
// plaintext token is delivered to admins via the admin-UI pending-
// resets panel (PR #408) and via the admin reset-password endpoint's
// response body, so logging it in slog would only widen the attack
// surface for log exfiltration. Request IP/UA flow into the audit
// row written by RequestPasswordReset; they are user-controlled and
// must never cross into a slog line (CodeQL go/log-injection).

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	emailpkg "github.com/s3ntin3l8/branchdam/internal/email"
)

// handlePasswordResetRequest: POST /api/v1/password-reset/request
// body: {"email": "..."}
//
// Always returns 200 OK with a fixed body. The user lookup, the token
// mint, the operator log marker and the email send all run in a
// background job (runPasswordResetRequest) that is dispatched before the
// 200 is written, so the request path does the same work whether or not
// the address belongs to an account. Earlier revisions ran the lookup
// and -- for a found user only -- a writer-pool transaction (token row +
// audit row) synchronously; that extra writer round-trip, which queues
// behind every other writer on the single-connection pool, was a timing
// side-channel that let a caller enumerate which addresses have
// accounts despite the byte-identical response. On a no-such-user, no
// token is minted and no log line is written.
//
// Rate-limited by resetLimiter (NOT loginLimiter -- a separate
// per-IP budget, so a user who tripped the login limiter can still
// request a reset; see cmd/branchdam/main.go's resetLimiter init).
// Every request is recorded as a limiter failure (see below), and the
// number of in-flight background jobs is capped (resetJobSlots) so an
// unauthenticated flood from many IPs cannot pile up goroutines.
func (s *Server) handlePasswordResetRequest(w http.ResponseWriter, r *http.Request) {
	if s.localAuth == nil || s.localAuth.reset == nil || s.localAuth.resetLimiter == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	ip := clientIP(s, r)
	d, release := s.localAuth.resetLimiter.Begin(ip)
	defer release()
	if !d.Allowed {
		w.Header().Set("Retry-After", formatRetryAfter(d.RetryAfter))
		writeJSONError(w, http.StatusTooManyRequests, "rate limited; retry after "+d.RetryAfter.String())
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" {
		writeJSONError(w, http.StatusUnprocessableEntity, "email is required")
		return
	}

	// Every well-formed request counts as an attempt, whether or not an
	// account matches: a found address mints a token row and sends an
	// email, and counting only those would let the limiter itself reveal
	// which addresses exist. Malformed bodies are rejected above without
	// a strike because they never reach the background job.
	s.localAuth.resetLimiter.RecordFailure(ip)

	s.dispatchPasswordResetRequest(email, ip, r.UserAgent()) //nolint:contextcheck // the job deliberately outlives the request
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// resetJobSlots caps concurrently running password-reset background jobs.
// A full set of slots drops the request (logged) rather than blocking the
// handler, which would re-open the timing side-channel under load.
const resetJobSlots = 32

// resetJobTimeout bounds one background password-reset job: lookup +
// token mint on the writer pool, plus the email send (which has its own
// emailpkg.SendTimeout inside this budget).
const resetJobTimeout = emailpkg.SendTimeout + 15*time.Second

// dispatchPasswordResetRequest runs runPasswordResetRequest on a
// background goroutine detached from the request context (which is
// canceled as soon as the handler returns). Every value the job needs is
// passed by value; r is never shared with it. Once WaitBackgroundJobs ran
// the request is dropped (logged): the database is about to close.
func (s *Server) dispatchPasswordResetRequest(email, ip, userAgent string) {
	la := s.localAuth
	la.resetMu.Lock()
	defer la.resetMu.Unlock()
	if la.resetClosed {
		la.log.Warn("password-reset: server is shutting down; dropping this request")
		return
	}
	select {
	case la.resetSlots <- struct{}{}:
	default:
		la.log.Warn("password-reset: too many reset requests in flight; dropping this one",
			slog.String("ip", sanitizeForLog(ip)),
			slog.Int("in_flight", len(la.resetSlots)),
			slog.Int("slots", cap(la.resetSlots)))
		return
	}
	la.resetJobs.Add(1)
	go func() {
		defer la.resetJobs.Done()
		defer func() { <-la.resetSlots }()
		ctx, cancel := context.WithTimeout(context.Background(), resetJobTimeout)
		defer cancel()
		s.runPasswordResetRequest(ctx, email, ip, userAgent)
	}()
}

// WaitBackgroundJobs joins the database work that outlives its HTTP request:
// password-reset jobs and personal-access-token last_used_at updates. It
// refuses new ones, lets a token mint already answered with a 200 finish, and
// aborts reset emails still being sent. main calls it after the HTTP server
// stopped and before closing the database.
func (s *Server) WaitBackgroundJobs() {
	if la := s.localAuth; la != nil {
		la.resetMu.Lock()
		la.resetClosed = true
		la.resetMu.Unlock()
		la.resetMailCancel()
	}
	s.waitPasswordResetJobs()
	if s.patService != nil {
		s.patService.Wait()
	}
}

// waitPasswordResetJobs blocks until every dispatched password-reset job
// has finished, without refusing new ones or aborting emails. Tests also use
// it directly as a synchronization point.
func (s *Server) waitPasswordResetJobs() {
	if s.localAuth != nil {
		s.localAuth.resetJobs.Wait()
	}
}

// runPasswordResetRequest is the off-request-path half of
// /password-reset/request: look the address up, mint a token for an
// enabled local user, emit the operator marker and (when configured)
// email the link. Errors are logged; the caller already got its 200.
func (s *Server) runPasswordResetRequest(ctx context.Context, email, ip, userAgent string) {
	la := s.localAuth
	issue, ok, err := la.reset.RequestPasswordReset(ctx, email, ip, userAgent)
	if err != nil {
		la.log.Warn("password-reset: request failed", slog.String("error", err.Error()))
		return
	}
	if !ok {
		// No such (enabled, local) user: nothing minted, nothing logged.
		return
	}
	// Operator-facing: emit a token-minted marker to slog so journalctl
	// picks it up. Only numeric fields (user_id, token_id, expires_at)
	// are logged: the plaintext token and request IP/User-Agent are
	// omitted deliberately. The plaintext token is surfaced to admins
	// via the admin-UI pending-resets panel (PR #408) and via the
	// admin reset-password endpoint's newPassword response body, so
	// logging it here would only widen the attack surface for log
	// exfiltration. Request IP/UA flow into the audit row written by
	// RequestPasswordReset; they are user-controlled and CodeQL's
	// go/log-injection rule flags them in slog output regardless of
	// the lgtm suppression.
	// Go's typed slog fields (Int64, Int) make it clear to CodeQL
	// that these are numeric, not user-controlled strings.
	la.log.Warn("password-reset: token minted (operator: retrieve via admin pending-resets panel)",
		slog.Int64("user_id", issue.Token.UserID),
		slog.Int64("token_id", issue.Token.ID),
		slog.Int64("expires_at", issue.ExpiresAt.Unix()),
	)

	// Email delivery: when the notifier is configured, send the reset
	// link to the user's email address. The notifier is nil when
	// auth.email.provider is unset (default "log"), which silently
	// skips delivery. Enumeration defense: email is only sent when a
	// token was minted (user found), and it happens after the 200.
	if la.email == nil {
		return
	}
	// baseURL is resolved from config only (auth.email.baseURL), with
	// NO fallback to the inbound request's Host header, for ANY
	// provider -- including provider=log. An earlier revision of this
	// fix fell back to the Host header only when provider != "smtp",
	// reasoning that logSender never transmits externally so there's
	// no real victim inbox. That reasoning is correct at runtime, but
	// CodeQL's go/email-content-injection query resolves Send through
	// the email.Notifier INTERFACE: it can't see that the provider
	// check guarantees only logSender.Send runs on that branch, so it
	// conservatively still traces the Host-derived value into
	// smtpSender.Send's parameters and re-flagged w.Write(msg)
	// (verified live: alert #86 reopened on that revision). The fix
	// has to keep Host-derived data out of every call to
	// la.email.Send, not just the ones reachable via SMTP at runtime.
	// So: fail closed for every provider when baseURL is unset,
	// including the provider=log dev-mode preview.
	baseURL, ok := passwordResetBaseURL(s)
	if !ok {
		la.log.Warn("password-reset: auth.email.baseURL is not configured; skipping email delivery (including the provider=log preview). Set auth.email.baseURL in config.yaml to enable the emailed reset link.")
		return
	}
	resetLink := fmt.Sprintf("%s/password-reset?token=%s", baseURL, issue.PlaintextToken)
	subject := "Reset your branchDAM password"
	expiresLabel := issue.ExpiresAt.Format("15:04 UTC, Mon Jan 2")
	userID := issue.Token.UserID
	user, lookupErr := la.users.GetUserByID(ctx, userID)
	if lookupErr != nil || !user.Email.Valid || user.Email.String == "" {
		// Token-mint already happened; just skip delivery. No
		// slog.WARN -- a missing/empty email is an operator
		// configuration choice (the admin UI doesn't require
		// email on local users) and spamming the log every time
		// such a user requests a reset would be noise.
		return
	}
	data := emailpkg.ResetEmailData{
		Username:  user.Username,
		ResetLink: resetLink,
		ExpiresAt: expiresLabel,
	}
	sendCtx, cancel := context.WithTimeout(ctx, emailpkg.SendTimeout)
	defer cancel()
	defer context.AfterFunc(la.resetMailCtx, cancel)() //nolint:contextcheck // the server-lifetime context that shutdown cancels
	if sendErr := la.email.Send(sendCtx, user.Email.String, subject, emailpkg.PasswordResetHTML(data), emailpkg.PasswordResetText(data)); sendErr != nil {
		la.log.Warn("password-reset: email delivery failed",
			slog.Int64("user_id", userID),
			slog.String("error", sendErr.Error()),
		)
	}
}

// handlePasswordResetConfirm: POST /api/v1/password-reset/confirm
// body: {"token": "<plaintext>", "newPassword": "..."}
//
// Returns 200 on success, 404 on any of: token not in DB, used,
// expired, malformed, or newPassword < 8 chars. The error message
// is identical in all failure modes -- an attacker who has guessed
// or stolen a token cannot distinguish "wrong" from "right but
// already used".
//
// Rate-limited by resetLimiter. Unlike /request, /confirm DOES
// call RecordFailure on a wrong-token result: the 404 response
// hides the failure reason from the caller but the limiter sees
// the wrong attempt and accumulates toward a cool-off. A successful
// confirm calls RecordSuccess to clear the IP's failure history.
func (s *Server) handlePasswordResetConfirm(w http.ResponseWriter, r *http.Request) {
	if s.localAuth == nil || s.localAuth.reset == nil || s.localAuth.resetLimiter == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	ip := clientIP(s, r)
	d, release := s.localAuth.resetLimiter.Begin(ip)
	defer release()
	if !d.Allowed {
		w.Header().Set("Retry-After", formatRetryAfter(d.RetryAfter))
		writeJSONError(w, http.StatusTooManyRequests, "rate limited; retry after "+d.RetryAfter.String())
		return
	}

	var body struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeSmallJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(body.NewPassword) < 8 {
		writeJSONError(w, http.StatusUnprocessableEntity, "newPassword must be at least 8 characters")
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		writeJSONError(w, http.StatusUnprocessableEntity, "token is required")
		return
	}

	_, err := s.localAuth.reset.ConfirmPasswordReset(r.Context(), body.Token, body.NewPassword, ip, r.UserAgent())
	if err != nil {
		if errors.Is(err, users.ErrTokenNotFound) {
			// Record the failure -- the user-visible response is 404
			// (no enumeration), but the limiter sees the wrong attempt
			// and accumulates toward a cool-off. Wrong-format inputs
			// (empty token, short password) are 422 above and don't
			// count as failures -- they're request-shape errors, not
			// authentication attempts.
			s.localAuth.resetLimiter.RecordFailure(ip)
			writeJSONError(w, http.StatusNotFound, "token not found, used, or expired")
			return
		}
		s.writeJSONServerError(w, "confirm reset", err)
		return
	}
	// Clear the IP's failure history on a successful confirm.
	s.localAuth.resetLimiter.RecordSuccess(ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAdminResetPassword: POST /api/v1/admin/users/{id}/reset-password
// (admin-only, gated by requireSettingsAdmin)
//
// Rotates the target user's password hash and returns the new
// plaintext exactly once. The response is the ONLY place the
// plaintext exists; the database stores only the argon2id hash.
// Caller is expected to copy the password out of the response
// before navigating away -- the SPA "copy now or we won't show it
// again" pattern (PR #408 builds the admin UI panel that surfaces
// this).
func (s *Server) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	if s.localAuth == nil || s.localAuth.reset == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "local auth is not configured")
		return
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return
	}
	ip := clientIP(s, r)
	actor := adminActorName(r)

	result, err := s.localAuth.reset.AdminResetPassword(r.Context(), id, actor, ip, r.UserAgent())
	if err != nil {
		if errors.Is(err, users.ErrUserNotFound) {
			writeJSONError(w, http.StatusNotFound, "user not found")
			return
		}
		s.writeJSONServerError(w, "admin reset", err)
		return
	}
	user := map[string]any{
		"id":        result.User.ID,
		"username":  result.User.Username,
		"isAdmin":   result.User.IsAdmin == 1,
		"source":    result.User.Source,
		"createdAt": result.User.CreatedAt,
		"createdBy": result.User.CreatedBy,
	}
	if result.User.Email.Valid {
		user["email"] = result.User.Email.String
	}
	if result.User.DisabledAt.Valid {
		user["disabledAt"] = result.User.DisabledAt.Int64
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":            user,
		"newPassword":     result.NewPassword,
		"shownOnceNotice": "Copy this password now; we won't show it again.",
	})
}

// pathInt64Param extracts a positive int64 from a path parameter.
// Mirrors the parsing approach used by the rest of the httpapi
// package; the {id} segment on the route is the only integer path
// parameter in the password-reset surface.
func pathInt64Param(r *http.Request, name string) (int64, bool) {
	raw := r.PathValue(name)
	if raw == "" {
		return 0, false
	}
	var n int64
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	if n <= 0 {
		return 0, false
	}
	return n, true
}

// adminActorName returns the principal name of the calling admin.
// Falls back to "admin:<ip>" when the principal is not in context
// (shouldn't happen under RequireAdmin, but the audit row needs
// SOMETHING and we don't want to silently lose the actor).
func adminActorName(r *http.Request) string {
	if p, ok := auth.From(r.Context()); ok && p.Name != "" {
		return p.Name
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return "admin:" + host
}
