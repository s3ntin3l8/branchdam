package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Disable and enable for auth.mode forward, where there is no local user
// service. Only forward-auth accounts are handled: a local row has no way
// to sign in there and answers 404, like an unknown id.

var (
	errNotForwardUser  = errors.New("user not found")
	errUserNotDisabled = errors.New("user is not disabled")
)

// handleForwardDisableUser: POST /api/v1/admin/users/{id}/disable
func (s *Server) handleForwardDisableUser(w http.ResponseWriter, r *http.Request) {
	id, ok := s.forwardAdminTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// The account gate would lock the caller out of undoing this. A
	// personal access token names its owner by id, a browser by identity.
	if view, ok := auth.FromUser(ctx); ok && view.UserID == id {
		writeJSONError(w, http.StatusBadRequest, "cannot disable current user")
		return
	}
	own, err := s.isOwnForwardAccount(ctx, id)
	if err != nil {
		s.log.Error("disable user: resolve current user", "err", err)
		writeJSONError(w, http.StatusInternalServerError, "resolve current user failed")
		return
	}
	if own {
		writeJSONError(w, http.StatusBadRequest, "cannot disable current user")
		return
	}
	now := clock.Now().Unix()
	err = s.withForwardUser(ctx, id, func(q *sqlcgen.Queries, _ sqlcgen.GetUserByIDRow) error {
		return q.DisableUser(ctx, sqlcgen.DisableUserParams{
			ID: id, DisabledAt: sql.NullInt64{Int64: now, Valid: true},
		})
	})
	if err != nil {
		s.writeForwardUserError(w, "disable user", err)
		return
	}
	s.finishForwardUserChange(r, audit.EventUserDisabled, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "disabledAt": now})
}

// handleForwardEnableUser: POST /api/v1/admin/users/{id}/enable
func (s *Server) handleForwardEnableUser(w http.ResponseWriter, r *http.Request) {
	id, ok := s.forwardAdminTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := s.withForwardUser(ctx, id, func(q *sqlcgen.Queries, user sqlcgen.GetUserByIDRow) error {
		if !user.DisabledAt.Valid {
			return errUserNotDisabled
		}
		return q.ReenableUser(ctx, id)
	})
	if err != nil {
		s.writeForwardUserError(w, "re-enable user", err)
		return
	}
	s.finishForwardUserChange(r, audit.EventUserEnabled, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// forwardAdminTarget checks that the caller is an admin and returns the
// user id in the path. On false the response has been written.
func (s *Server) forwardAdminTarget(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return 0, false
	}
	if s.db == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database is not configured")
		return 0, false
	}
	id, ok := pathInt64Param(r, "id")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "missing or invalid user id")
		return 0, false
	}
	return id, true
}

// withForwardUser runs change on the forward-auth account id in one writer
// transaction.
func (s *Server) withForwardUser(ctx context.Context, id int64, change func(*sqlcgen.Queries, sqlcgen.GetUserByIDRow) error) error {
	return s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		user, err := q.GetUserByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotForwardUser
		}
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		if user.Source != "forward-link" && user.Source != "forward-jit" {
			return errNotForwardUser
		}
		return change(q, user)
	})
}

func (s *Server) writeForwardUserError(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, errNotForwardUser):
		writeJSONError(w, http.StatusNotFound, errNotForwardUser.Error())
	case errors.Is(err, errUserNotDisabled):
		writeJSONError(w, http.StatusBadRequest, errUserNotDisabled.Error())
	default:
		s.log.Error(action+" failed", "err", err)
		writeJSONError(w, http.StatusInternalServerError, action+" failed")
	}
}

// finishForwardUserChange records the change and nudges open pages.
func (s *Server) finishForwardUserChange(r *http.Request, event string, id int64) {
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(r.Context(), principalFromCtx(r.Context()), event, "user", strconv.FormatInt(id, 10), map[string]any{"id": id}); err != nil {
			s.log.Warn("failed to write actor audit for user change", "event", event, "error", err)
		}
	}
	s.broadcastUserState()
}
