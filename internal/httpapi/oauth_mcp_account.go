package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

// sourceForwardJIT is users.source of a row forward-JIT provisioned.
const sourceForwardJIT = "forward-jit"

// oauthUser is the users row an OAuth access token acts as.
type oauthUser struct {
	id          int64
	username    string
	email       string
	externalUID string
}

// oauthAccount picks the users row of a verified access token, or
// sql.ErrNoRows. The forward-auth row keyed on sub wins. Without one, a
// forward-jit row is matched on everything forward-JIT itself trusts:
// see forwardJITAccount.
func (s *Server) oauthAccount(ctx context.Context, ident auth.OAuthIdentity) (oauthUser, error) {
	row, err := s.db.Reader.GetAttributionUserByExternalUID(ctx, sqlcgen.GetAttributionUserByExternalUIDParams{
		AuthProvider: attributionusers.AuthProviderAuthentik,
		ExternalUid:  ident.Subject,
	})
	if err == nil {
		return oauthUser{row.ID, row.Username, row.Email.String, row.ExternalUid}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return oauthUser{}, err
	}
	return s.forwardJITAccount(ctx, ident)
}

// forwardJITAccount matches a token to a forward-jit row. All of these
// must hold, else sql.ErrNoRows:
//   - the groups claim meets auth.forward.adminGroups, the gate JIT
//     applies before it looks up any row;
//   - preferred_username is the row's username, because an identity
//     provider need not keep email addresses unique or immutable;
//   - the email claim is the row's email. A token without one matches
//     only a row without one, and only when requireEmailForJIT is off.
func (s *Server) forwardJITAccount(ctx context.Context, ident auth.OAuthIdentity) (oauthUser, error) {
	cfg := s.cfg()
	name, _ := ident.Claims["preferred_username"].(string)
	email, _ := ident.Claims["email"].(string)
	if cfg == nil || name == "" || !slices.ContainsFunc(ident.ClaimStrings("groups"), func(g string) bool {
		return slices.Contains(cfg.Auth.Forward.AdminGroups, g)
	}) {
		return oauthUser{}, sql.ErrNoRows
	}

	if email != "" {
		jit, err := s.db.Reader.GetUserByEmailSource(ctx, sqlcgen.GetUserByEmailSourceParams{
			Email:  sql.NullString{String: email, Valid: true},
			Source: sourceForwardJIT,
		})
		if err != nil {
			return oauthUser{}, err
		}
		if jit.Username != name {
			return oauthUser{}, sql.ErrNoRows
		}
		return oauthUser{jit.ID, jit.Username, jit.Email.String, jit.ExternalUid}, nil
	}

	if cfg.Auth.Forward.RequireEmailForJIT {
		return oauthUser{}, sql.ErrNoRows
	}
	jit, err := s.db.Reader.GetUserByUsername(ctx, name)
	if err != nil {
		return oauthUser{}, err
	}
	if jit.Source != sourceForwardJIT || jit.Email.String != "" {
		return oauthUser{}, sql.ErrNoRows
	}
	return oauthUser{id: jit.ID, username: jit.Username, externalUID: jit.ExternalUid}, nil
}
