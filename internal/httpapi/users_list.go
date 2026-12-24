package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// --- /api/v1/users ---

// ListUsersInput backs GET /api/v1/users. The route is admin-only and
// used by the pairing UI's "Owned by" selector + the attribution
// column filter ("uploaded by") on the assets list.
type ListUsersInput struct {
	Limit  int64 `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset int64 `query:"offset" default:"0" minimum:"0"`
	// Q is a case-insensitive substring match on username or email, so
	// the Users page searches the whole table, not just the loaded page.
	Q string `query:"q" maxLength:"256"`
	// IDs restricts the result to these user ids (comma-separated). The
	// asset list passes the uploader ids on its current page, so the
	// "Uploaded by" column resolves names on every page rather than only
	// for users that happen to fall in the first page of /users.
	IDs []int64 `query:"ids" maxItems:"200"`
}

type attributionUserDTO struct {
	ID           int64  `json:"id"`
	AuthProvider string `json:"authProvider"`
	ExternalUID  string `json:"externalUid"`
	Username     string `json:"username"`
	Email        string `json:"email,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSeenAt   int64  `json:"lastSeenAt"`
	IsAdmin      bool   `json:"isAdmin"`
	// IdpAdminLost is set while a forward-jit account's last forward-auth
	// sign-in carried no admin group: IsAdmin then does not count for its
	// personal access tokens.
	IdpAdminLost bool   `json:"idpAdminLost"`
	Source       string `json:"source"`
	DisabledAt   *int64 `json:"disabledAt,omitempty"`
	MfaEnabled   bool   `json:"mfaEnabled"`
}

type ListUsersOutput struct {
	Body struct {
		Users []attributionUserDTO `json:"users"`
		Total int64                `json:"total"`
	}
}

// handleListUsers is the admin-only read endpoint for the users
// attribution table. Used by the pairing UI's "Owned by" selector,
// the SPA's "Uploaded by" filter on /assets, and the Admin Users UI. Returns 503 when the
// attribution service hasn't been wired (every existing test).
//
// Admin-gated: every row carries the stable external_uid (Authentik's
// per-user id) and the optional email; that's the directory you'd want
// to keep private in any non-solo deployment.
func (s *Server) handleListUsers(ctx context.Context, in *ListUsersInput) (*ListUsersOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.attribution == nil {
		return nil, huma.Error503ServiceUnavailable("attribution service not configured")
	}
	nameQuery := nameQueryParam(in.Q)
	var idsJSON sql.NullString
	if len(in.IDs) > 0 {
		b, err := json.Marshal(in.IDs)
		if err != nil {
			return nil, huma.Error500InternalServerError("encode user ids", err)
		}
		idsJSON = sql.NullString{String: string(b), Valid: true}
	}
	rows, err := s.db.Reader.ListUsers(ctx, sqlcgen.ListUsersParams{
		Limit:     in.Limit,
		Offset:    in.Offset,
		NameQuery: nameQuery,
		IdsJson:   idsJSON,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list users", err)
	}
	total, err := s.db.Reader.CountUsersFiltered(ctx, sqlcgen.CountUsersFilteredParams{
		NameQuery: nameQuery,
		IdsJson:   idsJSON,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("count users", err)
	}
	out := &ListUsersOutput{}
	out.Body.Users = make([]attributionUserDTO, len(rows))
	for i, r := range rows {
		u := attributionUserDTO{
			ID:           r.ID,
			AuthProvider: r.AuthProvider,
			ExternalUID:  r.ExternalUid,
			Username:     r.Username,
			CreatedAt:    r.CreatedAt,
			LastSeenAt:   r.LastSeenAt,
			IsAdmin:      r.IsAdmin == 1,
			IdpAdminLost: r.IdpAdminLostAt.Valid,
			Source:       r.Source,
			MfaEnabled:   r.MfaEnabled == 1,
		}
		if r.Email.Valid {
			u.Email = r.Email.String
		}
		if r.DisabledAt.Valid {
			v := r.DisabledAt.Int64
			u.DisabledAt = &v
		}
		out.Body.Users[i] = u
	}
	out.Body.Total = total
	return out, nil
}
