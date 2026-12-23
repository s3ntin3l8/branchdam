package auth

import (
	"context"
	"errors"
	"net/http"
)

// ErrAccountDisabled is returned by a credential lookup whose credential
// is valid but whose owner's account has disabled_at set. The HTTP layer
// answers it with WriteAccountDisabled.
var ErrAccountDisabled = errors.New("account is disabled")

// WriteAccountDisabled writes the 403 every auth source gives a disabled
// account.
func WriteAccountDisabled(w http.ResponseWriter) {
	writeForbidden(w, "account is disabled; ask an administrator to re-enable it")
}

type accountDisabledKey struct{}

// WithAccountDisabled marks a request that carried a valid session of a
// disabled account. No Principal accompanies it.
func WithAccountDisabled(ctx context.Context) context.Context {
	return context.WithValue(ctx, accountDisabledKey{}, true)
}

// AccountDisabled reports whether WithAccountDisabled marked ctx.
func AccountDisabled(ctx context.Context) bool {
	v, _ := ctx.Value(accountDisabledKey{}).(bool)
	return v
}

type forwardIdentityKey struct{}

func withForwardIdentity(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, forwardIdentityKey{}, p)
}

// ForwardIdentity returns the authenticated forward-auth identity the
// request arrived with. It is present even when a local session is the
// acting Principal (auth.mode both). It is not an authorization input:
// use From for that.
func ForwardIdentity(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(forwardIdentityKey{}).(Principal)
	return p, ok
}
