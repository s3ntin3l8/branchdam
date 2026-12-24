package httpapi

import (
	"context"
	"database/sql"
	"errors"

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
// sql.ErrNoRows. The forward-auth row keyed on sub wins. Without one,
// a forward-jit row is matched by the key forward-JIT itself uses: the
// email claim, or, only when the token has none and requireEmailForJIT
// is off, the preferred_username of a row that has no email either.
// A token with an email never falls back to the username.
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

	if email, _ := ident.Claims["email"].(string); email != "" {
		jit, err := s.db.Reader.GetUserByEmailSource(ctx, sqlcgen.GetUserByEmailSourceParams{
			Email:  sql.NullString{String: email, Valid: true},
			Source: sourceForwardJIT,
		})
		if err != nil {
			return oauthUser{}, err
		}
		return oauthUser{jit.ID, jit.Username, jit.Email.String, jit.ExternalUid}, nil
	}

	cfg := s.cfg()
	name, _ := ident.Claims["preferred_username"].(string)
	if cfg == nil || cfg.Auth.Forward.RequireEmailForJIT || name == "" {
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
