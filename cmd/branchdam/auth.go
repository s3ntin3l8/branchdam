package main

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/mfa"
	"github.com/s3ntin3l8/branchdam/internal/auth/ratelimit"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/email"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
)

// authDeps is what wireAuth hands to the HTTP server.
type authDeps struct {
	pairing *pairing.Service
	// localAuth is nil in auth.mode forward.
	localAuth *httpapi.LocalAuthDeps
}

// wireAuth builds companion pairing, seals legacy pairing credentials, mints
// the admin bootstrap PAT and builds local auth. A startup failure calls
// exitStartup.
func wireAuth(ctx context.Context, log *slog.Logger, cfg *config.Config, st *storageDeps, exitStartup func()) *authDeps {
	database, secretBox := st.database, st.secretBox
	pairingPepper, patPepper := st.pairingPepper, st.patPepper

	// Companion pairing: per-device API keys for /api/v1/agent/*.
	// The service is always constructed -- it's stateless and cheap --
	// but it only matters when the agent routes are reachable (they
	// are, behind the agent key check). Wiring the pairing service's
	// KeyLookup into the AgentConfig (see httpapi/server.go's Handler())
	// is what lets a device-paired API key authenticate. secretBox seals
	// credential material at rest (qr_svg + pairing_url); nil when
	// BRANCHDAM_SECRET_KEY is unset, in which case pairing_url stays
	// NULL and credential re-display degrades to QR-only.
	pairingService := pairing.NewService(database, log, pairingPepper, secretBox)

	// Seal any plaintext qr_svg rows left from before sealing existed.
	// SQL migrations cannot run the crypto, so this runs here, after
	// goose has applied migration 00034 (which added pairing_url).
	// Best-effort at boot: a failure logs but does not block startup --
	// the backfill is idempotent and reruns on the next boot.
	if _, err := pairingService.BackfillSealedCredentials(ctx); err != nil {
		log.Error("seal legacy pairing credentials", "err", err)
	}

	// Admin PATs (issue #453 PR E): the kubeadm-init bootstrap-token
	// pattern for unattended operator tooling. Mint once at startup if
	// configured and the bootstrap file doesn't already exist; refuse
	// to mint again on subsequent starts. The config field
	// (admin.bootstrapPAT, typically ${ADMIN_BOOTSTRAP_PAT}) wins; a
	// direct env var works too, so operators can bootstrap without
	// editing config.yaml.
	bootstrapValue := cfg.Admin.BootstrapPAT
	if bootstrapValue == "" {
		bootstrapValue = os.Getenv(auth.BootstrapMintsPAT)
	}
	if bootstrapValue != "" {
		dataDir := filepath.Dir(cfg.Database.Path)
		if _, err := auth.RunBootstrapPAT(ctx, database, patPepper, bootstrapValue, dataDir, log); err != nil {
			if errors.Is(err, auth.ErrBootstrapAlreadyMinted) {
				// consume-once: file exists from a prior boot, env var
				// still set. Continue silently -- the operator's
				// previous mint is in their vault, not ours.
				log.Info("admin bootstrap: PAT already minted, skipping",
					"path", filepath.Join(dataDir, auth.BootstrapPATFileName))
			} else {
				log.Error("admin bootstrap failed", "err", err.Error())
				exitStartup()
			}
		}
	}

	// Local auth: only built when the configured mode is anything other
	// than "forward". The service is also stateless and cheap, but
	// skipping it in forward-only mode means every existing test (and
	// every existing deployment that doesn't opt in) keeps its
	// current behavior byte-identical. The cookie HMAC key derives
	// from BRANCHDAM_SECRET_KEY via users.CookieKey; a missing or
	// invalid key is a hard error here (Hermes #407 review) because
	// falling back to a public dev constant would mean every session
	// cookie in production is signed with a known key.
	var localAuthDeps *httpapi.LocalAuthDeps
	authMode := auth.AuthMode(cfg.Auth.Mode)
	if authMode != "" && !authMode.Valid() {
		// config.Load already rejects an unknown mode; this is the
		// backstop so a config path that skips Load can't silently
		// fall back to forward-only either.
		log.Error("auth: unknown auth.mode -- refusing to boot. Use forward, local or both.", "mode", cfg.Auth.Mode)
		exitStartup()
	}
	switch authMode {
	case "":
		authMode = auth.AuthModeForward
		cfg.Auth.Mode = string(authMode)
	case auth.AuthModeLocal, auth.AuthModeBoth:
		rawKey := os.Getenv("BRANCHDAM_SECRET_KEY")
		// CookieKey returns nil when the secret is missing/empty/not a
		// 32-byte base64 value. Hand the user a clear error so they
		// don't silently boot with a guessable cookie HMAC.
		if _, err := base64.StdEncoding.DecodeString(rawKey); err != nil || len(rawKey) == 0 {
			log.Error("auth: auth.mode is local or both, but BRANCHDAM_SECRET_KEY is missing or invalid -- refusing to boot. Set a 32-byte base64 key in BRANCHDAM_SECRET_KEY before enabling local auth.")
			exitStartup()
		}
		usersService := users.NewService(database, rawKey, users.ServiceOptions{
			Log:   log,
			Argon: argonParams(cfg.Auth.Local.Argon),
		})
		rlCfg, err := rateLimitConfig(cfg.Auth.Local.RateLimit)
		if err != nil {
			log.Error("auth: invalid rate-limit config", "err", err.Error())
			exitStartup()
		}
		idleTimeout, err := parseOptionalDuration("idleTimeout", cfg.Auth.Local.IdleTimeout)
		if err != nil {
			log.Error("auth: invalid config", "err", err.Error())
			exitStartup()
		}
		absoluteTimeout, err := parseOptionalDuration("absoluteTimeout", cfg.Auth.Local.AbsoluteTimeout)
		if err != nil {
			log.Error("auth: invalid config", "err", err.Error())
			exitStartup()
		}
		loginLimiter := ratelimit.NewFromConfig(rlCfg)
		// resetLimiter is a separate sliding-window failure budget for
		// the password-reset endpoints (PR #409, Hermes review).
		// Rationale: the existing loginLimiter never records failures
		// from the reset endpoints (they don't call RecordFailure),
		// so wrong-token confirms accumulate no cool-off; meanwhile a
		// user who tripped the loginLimiter (the most likely state of
		// someone who forgot their password) gets 429 on
		// /password-reset/request for the cool-off window. A separate
		// budget also gives /confirm its own failure counter, so
		// wrong-token attempts eventually cool off. Per-IP, same
		// defensive posture as loginLimiter (no per-account, to avoid
		// leaking which addresses are registered via lockout timing).
		resetLimiter := ratelimit.NewFromConfig(rlCfg)
		// mfaChallengeLimiter is a per-IP sliding-window failure budget
		// for /api/v1/mfa/challenge (Issue 2, PR #459 review): a 6-digit
		// TOTP with +/-1 drift gives ~333k guesses per step, so a
		// password-holder who reached /mfa/challenge could otherwise
		// brute-force 3 tries per 30s. 5/min/IP matches loginLimiter's
		// default fast threshold (60s cool-off after 5 failures).
		mfaChallengeLimiter := ratelimit.NewFromConfig(rlCfg)
		// mfaDisableLimiter is a per-IP sliding-window failure budget
		// for /api/v1/mfa/disable (PR #459 review follow-up). The
		// endpoint takes password + 6-digit TOTP, so without
		// throttling a password-holder who reaches it could brute-
		// force the TOTP and permanently remove MFA. Same default
		// Config as mfaChallengeLimiter (5 failures/min -> 60s
		// cool-off) -- reusing the threshold keeps operator mental
		// model simple.
		mfaDisableLimiter := ratelimit.NewFromConfig(rlCfg)
		sessionMw := session.New(usersService, session.Config{
			CookieName:      cfg.Auth.Local.CookieName, // blank -> "branchdam_session"
			IdleTimeout:     idleTimeout,               // zero -> 24h
			AbsoluteTimeout: absoluteTimeout,           // zero -> 30d
			Log:             log,
		})
		// Password-reset service: PR #409. tokenTTL defaults to 24h;
		// operators can tighten (homelab) or loosen (1h, with active
		// monitoring) via auth.local.passwordReset.tokenTTL. The
		// service is built unconditionally because the rate-limiter
		// and the admin panel both need access to it regardless of
		// whether any user has actually minted a token yet.
		//
		// Blank value -> 24h: existing local/both-mode deployments that
		// upgrade without adding the new config key would otherwise fail
		// to boot, because time.ParseDuration("") returns an error and
		// the < 0 default at the next line is unreachable for an empty
		// string. The hard-fail is reserved for non-empty malformed
		// values, which are operator typos.
		var resetTTL time.Duration
		if raw := cfg.Auth.Local.PasswordReset.TokenTTL; raw == "" {
			resetTTL = 24 * time.Hour
		} else if d, err := time.ParseDuration(raw); err != nil {
			log.Error("auth: invalid auth.local.passwordReset.tokenTTL -- refusing to boot", "value", raw, "err", err.Error())
			exitStartup()
		} else {
			resetTTL = d
		}
		if resetTTL <= 0 {
			resetTTL = 24 * time.Hour
		}
		passwordResetService := users.NewPasswordResetService(usersService, users.PasswordResetServiceOptions{
			TokenTTL: resetTTL,
		})
		emailNotifier := email.New(email.Config{
			Provider: cfg.Auth.Email.Provider,
			Host:     cfg.Auth.Email.Host,
			Port:     cfg.Auth.Email.Port,
			Username: cfg.Auth.Email.Username,
			Password: cfg.Auth.Email.Password,
			From:     cfg.Auth.Email.From,
			TLS:      cfg.Auth.Email.TLS,
			BaseURL:  cfg.Auth.Email.BaseURL,
		}, log)
		localAuthDeps = &httpapi.LocalAuthDeps{
			Users:               usersService,
			LoginLimiter:        loginLimiter,
			ResetLimiter:        resetLimiter,
			SessionMw:           sessionMw,
			Reset:               passwordResetService,
			Email:               emailNotifier,
			MFA:                 mfa.NewService(database, secretBox, log),
			MFAChallengeLimiter: mfaChallengeLimiter,
			MFADisableLimiter:   mfaDisableLimiter,
			AuthMode:            authMode,
		}
		// Pre-build the JIT provisioner closure so httpapi/Handler()
		// can pass it to auth.RouteWithConfigAndJIT. nil when no admin
		// groups are configured -- the route then skips JIT entirely.
		if len(cfg.Auth.Forward.AdminGroups) > 0 {
			localAuthDeps.JIT = users.JITProvisioner(usersService, cfg.Auth.Forward.AdminGroups, cfg.Auth.Forward.RequireEmailForJIT, log)
			log.Info("auth: forward-JIT provisioning enabled", "adminGroups", cfg.Auth.Forward.AdminGroups, "requireEmail", cfg.Auth.Forward.RequireEmailForJIT)
		}
		log.Info("auth: local auth enabled", "mode", authMode)
	}

	return &authDeps{pairing: pairingService, localAuth: localAuthDeps}
}
