package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// accountGateTimeout bounds the gate's indexed lookups and its rare write.
const accountGateTimeout = 5 * time.Second

// idpConfirmInterval is how often at most a row's admin confirmation is
// written.
const idpConfirmInterval = time.Hour

// accountGate refuses a request whose user has users.disabled_at set,
// whichever auth source produced the Principal. It runs after principal
// resolution and reads only the Principal, never identity headers.
//
// Exempt are requests with no user behind them (anonymous, devices) and
// the endpoints that work without a session, so first-run setup, login,
// logout and password reset stay reachable from a browser that still
// carries a disabled account's cookie. A lookup error fails closed.
//
// For a forward-auth user it also brings the stored admin status in line
// with the groups this request asserts (syncIdPAdmin): personal access
// tokens are authorized against that status and carry no groups.
func (s *Server) accountGate(next http.Handler) http.Handler {
	if s.db == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := noAuthLocalAuthPaths[r.Method+" "+r.URL.Path]; ok || isOAuthMetadataPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// Detached from the request's cancellation: an aborted request
		// must not leave a demotion unrecorded, and the handler, not the
		// gate, answers for a cancelled or expired context.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), accountGateTimeout)
		disabled, err := s.accountDisabled(ctx)
		cancel()
		if err != nil {
			s.log.Error("account gate: lookup failed", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if disabled {
			auth.WriteAccountDisabled(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) accountDisabled(ctx context.Context) (bool, error) {
	if auth.AccountDisabled(ctx) {
		return true, nil
	}
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindUser || !p.Authenticated {
		return false, nil
	}
	// Session, PAT, OAuth and forward-JIT requests know their users.id.
	if view, ok := auth.FromUser(ctx); ok && view.UserID != 0 {
		status, err := s.db.Reader.GetUserAdminStatus(ctx, view.UserID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("get user status: %w", err)
		}
		if status.DisabledAt.Valid {
			return true, nil
		}
	}
	fwd, ok := auth.ForwardIdentity(ctx)
	if !ok {
		return false, nil
	}
	rows, err := s.forwardIdentityRows(ctx, fwd)
	if err != nil {
		return false, err
	}
	// Beside a local session the session's account is the acting one, and
	// it was checked above. No row at all is a first sight: provisioning
	// happens downstream.
	if p.AuthProvider != auth.AuthProviderLocal {
		for _, row := range rows {
			if row.DisabledAt.Valid {
				return true, nil
			}
		}
	}
	// This request is authorized from its own identity, so a failed sync
	// does not affect it; the next one tries again.
	if err := s.syncIdPAdmin(ctx, fwd, rows); err != nil {
		s.log.Warn("account gate: could not record admin status", "err", err)
	}
	return false, nil
}

func (s *Server) forwardIdentityRows(ctx context.Context, p auth.Principal) ([]sqlcgen.ListForwardIdentityRowsRow, error) {
	rows, err := s.db.Reader.ListForwardIdentityRows(ctx, sqlcgen.ListForwardIdentityRowsParams{
		ExternalUid: p.ExternalUID,
		Username:    p.Name,
		Email:       sql.NullString{String: p.Email, Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("list forward identity rows: %w", err)
	}
	return rows, nil
}

// syncIdPAdmin records on rows whether the forward-auth groups of p still
// make its user an admin, so tokens minted as an admin stop carrying that
// once the browser would not get it either. It writes only on a change,
// plus the periodic confirmation.
//
//   - forward-link rows: only the demotion is written here;
//     internal/users.ResolveOrCreate does the promotion.
//   - forward-jit rows: the loss is a separate column that regaining the
//     group clears, so is_admin keeps a branchDAM admin's own choice. It
//     is cleared only for the identity JIT provisioning would map to the
//     row, not for somebody who merely has the same username.
//   - both: asserting an admin group stamps idp_admin_confirmed_at, under
//     the same identity rule.
func (s *Server) syncIdPAdmin(ctx context.Context, p auth.Principal, rows []sqlcgen.ListForwardIdentityRowsRow) error {
	cfg := s.cfg()
	if cfg == nil {
		return nil
	}
	linkAdmin := auth.IsAdmin(p, cfg.Authz.Groups, auth.LocalUserView{})
	// auth.forward.adminGroups grants admin in auth.mode both only.
	jitAdmin := linkAdmin || (s.localAuth != nil && s.localAuth.authMode == auth.AuthModeBoth &&
		slices.ContainsFunc(p.Groups, func(g string) bool {
			return slices.Contains(cfg.Auth.Forward.AdminGroups, g)
		}))
	now := clock.Unix()
	due := now - int64(idpConfirmInterval/time.Second)
	for _, row := range rows {
		var writes []func(q *sqlcgen.Queries) error
		changed, nowAdmin, confirm := false, false, false
		switch row.Source {
		case "forward-link":
			confirm = linkAdmin && isLinkIdentity(p, row)
			if row.IsAdmin != 0 && !linkAdmin {
				changed = true
				writes = append(writes, func(q *sqlcgen.Queries) error { return q.DemoteUserFromAdmin(ctx, row.ID) })
			}
		case "forward-jit":
			confirm = jitAdmin && isJITIdentity(p, row)
			if (!jitAdmin && !row.IdpAdminLostAt.Valid) || (confirm && row.IdpAdminLostAt.Valid) {
				changed, nowAdmin = true, jitAdmin
				lost := sql.NullInt64{Int64: now, Valid: !jitAdmin}
				writes = append(writes, func(q *sqlcgen.Queries) error {
					return q.SetIdPAdminLost(ctx, sqlcgen.SetIdPAdminLostParams{ID: row.ID, IdpAdminLostAt: lost})
				})
			}
		}
		// Checked here too, so a fresh row costs no writer transaction.
		if confirm && (!row.IdpAdminConfirmedAt.Valid || row.IdpAdminConfirmedAt.Int64 <= due) {
			writes = append(writes, func(q *sqlcgen.Queries) error {
				return q.SetIdPAdminConfirmed(ctx, sqlcgen.SetIdPAdminConfirmedParams{
					ID:                    row.ID,
					IdpAdminConfirmedAt:   sql.NullInt64{Int64: now, Valid: true},
					IdpAdminConfirmedAt_2: sql.NullInt64{Int64: due, Valid: true},
				})
			})
		}
		if len(writes) == 0 {
			continue
		}
		if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, write := range writes {
				if err := write(q); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("sync identity-provider admin status: %w", err)
		}
		if changed {
			s.log.Info("auth: admin status changed at the identity provider", "user_id", row.ID, "admin", nowAdmin)
		}
	}
	return nil
}

// isLinkIdentity reports whether p is the holder of a forward-link row and
// not merely somebody with the same username: the row's uid, or, for a row
// keyed before the proxy started or stopped sending a uid, its email and
// username together.
func isLinkIdentity(p auth.Principal, row sqlcgen.ListForwardIdentityRowsRow) bool {
	return row.ExternalUid == p.ExternalUID ||
		(p.Email != "" && row.Email.String == p.Email && row.Username == p.Name)
}

// isJITIdentity applies the key JIT provisioning uses
// (internal/auth/users/jit.go): the email, or the username without one.
func isJITIdentity(p auth.Principal, row sqlcgen.ListForwardIdentityRowsRow) bool {
	if p.Email != "" {
		return row.Email.String == p.Email
	}
	return row.Username == p.Name
}

// isOwnForwardAccount reports whether users row id belongs to the
// forward-auth user behind the request.
func (s *Server) isOwnForwardAccount(ctx context.Context, id int64) (bool, error) {
	p, ok := auth.ForwardIdentity(ctx)
	if !ok || s.db == nil {
		return false, nil
	}
	rows, err := s.forwardIdentityRows(ctx, p)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(rows, func(row sqlcgen.ListForwardIdentityRowsRow) bool { return row.ID == id }), nil
}
