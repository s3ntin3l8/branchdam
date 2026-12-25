package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// KeyLookupResult is what AgentConfig.LookupKey returns for an
// authenticated paired device: the server-minted agent_id that should
// be attached to the Principal, plus the per-device HMAC key material
// that issue #453 PR C wires into the signature validator so signed
// requests from paired devices validate against a key the client
// actually has (rather than the env-var shared secret, which
// pairing-only deployments don't set).
//
// Defined here (the consumer) rather than in internal/pairing to keep
// the import graph acyclic: internal/pairing imports internal/audit
// (for audit logging on key events) and internal/audit imports
// internal/auth (for auth.Principal types) -- so internal/auth cannot
// import internal/pairing. The pairing.Service.KeyLookup method
// constructs and returns this type directly.
type KeyLookupResult struct {
	AgentID string
	// SigningKey is the HMAC-SHA256 key bytes the validator uses to
	// verify X-Signature from this device. Always
	// SigningKeyForAPIKey(presented): the raw bytes of the API key the
	// device presented in X-API-Key, which is exactly the key both
	// shipped clients (branchdam-agent and branchdam-mobile) sign with.
	// Never persisted: only the device_pairing_keys row's lookup hash is
	// stored, so a database-only compromise can't reconstruct it.
	SigningKey []byte
	// OwnerDisabled reports that the pairing's owner has disabled_at set.
	// AgentChain answers 403 ACCOUNT_DISABLED, after it has verified the
	// key and any signature.
	OwnerDisabled bool
}

// SigningKeyForAPIKey returns the HMAC-SHA256 key that X-Signature is
// verified against for a request authenticated by the API key
// presented: the raw bytes of that key. This is the single definition
// of the signing-key contract shared with every client --
// branchdam-agent's and branchdam-mobile's Client.signRequest both key
// HMAC-SHA256 with []byte(apiKey) over
// method\nrequestURI\nnonce\ntimestamp\n followed by the body.
//
// An earlier server derived HMAC-SHA256(pepper, "sign:"+apiKey)
// instead. No client could compute that (the pepper never leaves the
// server), so agent.signedRequests=true rejected every real device.
// Using the raw key adds no exposure: the key already travels in the
// X-API-Key header of the same request, and the signature's job is
// replay/tamper protection of the request, not secrecy of the key.
func SigningKeyForAPIKey(presented string) []byte {
	return []byte(presented)
}

// defaultSignedMaxBodyBytes caps the request body the signature validator is
// willing to buffer in memory. Every signed agent endpoint other than the
// upload stream is JSON; 16 MiB is comfortably above any realistic JSON
// payload (handshake + node-status are KiB-sized) and bounded well below
// the 50 GiB upload engine default that the streaming upload route streams
// through -- the upload route is exempt from signature validation entirely
// (see defaultSkipSignaturePaths) precisely because of this asymmetry.
const defaultSignedMaxBodyBytes int64 = 16 * 1024 * 1024

// defaultSkipSignaturePaths lists the agent endpoints that do NOT require
// request signature validation. /api/v1/agent/upload is exempt because the
// agent client (s3ntin3l8/branchdam-agent) never signs the streaming
// upload -- it fully buffers its JSON-bound post/get but the upload body
// is the binary stream itself, and the canonical-string contract
// (method\npath\nnonce\ntimestamp\nbody) was never defined for it.
// Forcing signature validation on upload would either regress the
// streaming optimization (PR #390) by demanding full in-memory buffering
// of up to 50 GiB, or fail every legitimate upload. The resumable (tus)
// mount under /api/v1/agent/uploads/tus is exempt for the same reason: its
// PATCH bodies are the media stream itself. Operators may add
// additional paths via agent.skipSignaturePaths in config.yaml; matching
// is by exact path or strings.HasPrefix when the entry ends in '/'.
var defaultSkipSignaturePaths = []string{
	"/api/v1/agent/upload",
	"/api/v1/agent/uploads/tus",
	"/api/v1/agent/uploads/tus/",
}

const (
	apiKeyHeader    = "X-API-Key"
	timestampHeader = "X-Timestamp"
	nonceHeader     = "X-Nonce"
	signatureHeader = "X-Signature"
)

// AgentConfig bundles the configuration options for the agent authentication chain.
type AgentConfig struct {
	SignedRequests     bool
	ReplayWindow       time.Duration
	SignedMaxBodyBytes int64            // max body bytes the signature validator buffers (0 = defaultSignedMaxBodyBytes)
	SkipSignaturePaths []string         // paths that bypass signature validation (default defaultSkipSignaturePaths)
	Now                func() time.Time // optional clock override for testing clock skew
	Cache              *ReplayCache     // optional in-memory replay cache

	// LookupKey resolves a presented X-API-Key value to the agent_id of
	// the paired device it authenticates AND the per-device HMAC key
	// material that signed requests from that device validate against
	// (issue #453 PR C). Returns an empty KeyLookupResult + nil error
	// when no active key matches. Wired at server startup from
	// internal/pairing.Service's KeyLookup method -- see
	// cmd/branchdam/main.go. LookupKey is the ONLY authentication path
	// for agent routes as of issue #453 PR F: the historical shared-
	// secret `BRANCHDAM_AGENT_API_KEY` (env-bootstrap principal) was
	// retired once Companion Pairing (PRs B/C) and admin PATs
	// (PR E) covered every operator-flow it used to serve.
	//
	// Contract: every LookupKey hit MUST return a non-nil SigningKey.
	// A nil SigningKey on a hit causes AgentChain to fail closed
	// (reject the request with 401) -- silently downgrading to a
	// shared secret would re-open the env-key/paired-device cross-
	// signing authority issue #453 PR C removes. The wired
	// internal/pairing.Service.KeyLookup satisfies this contract
	// (always returns 32 bytes on a hit, nil on a miss).
	LookupKey func(ctx context.Context, presented string) (result KeyLookupResult, err error)
}

// AgentChainWithConfig builds the agent auth middleware using the supplied AgentConfig.
// Every rejection is an apierr problem+json body with a stable code
// (AUTH_NOT_CONFIGURED, AUTH_INVALID_KEY, AUTH_INVALID_SIGNATURE, ...); the
// HTTP statuses are unchanged from the earlier text/plain responses.
// When SignedRequests is true, it verifies X-Timestamp, X-Nonce, and X-Signature
// (HMAC-SHA256 over method\nrequestURI\nnonce\ntimestamp\nbody, where requestURI
// is path plus raw query, keyed by the per-device signing key -- the raw
// presented API key, see SigningKeyForAPIKey) within the replay
// window. Paths in SkipSignaturePaths bypass the signature check (not the API key).
//
// Issue #453 PR F removed the historical env-bootstrap / shared-secret
// fallback (`cfg.Agent.APIKey`, env var BRANCHDAM_AGENT_API_KEY): with
// Companion Pairing (PRs B/C) and admin PATs (PR E) covering every
// operator-flow it used to serve, the server-wide key had become
// dead-weight with a real cross-signing risk. Agent routes now
// authenticate strictly through cfg.LookupKey; if no pairing service
// is wired at startup, every agent route fails closed with 503.
func AgentChainWithConfig(cfg AgentConfig, log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.LookupKey == nil {
		log.Warn("auth: no Companion Pairing LookupKey configured -- agent routes will fail closed with 503 until then")
	}

	window := cfg.ReplayWindow
	if window <= 0 {
		window = 5 * time.Minute
	}
	cache := cfg.Cache
	if cache == nil {
		cache = NewReplayCache()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		// The skew window is measured against the agent's own clock, which a
		// frozen server clock (demo) does not move.
		nowFn = clock.Real
	}
	maxBody := cfg.SignedMaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultSignedMaxBodyBytes
	}
	skipPaths := cfg.SkipSignaturePaths
	if skipPaths == nil {
		skipPaths = defaultSkipSignaturePaths
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stripAuthentikHeaders(r)

			if cfg.LookupKey == nil {
				apierr.Write(w, apierr.New(http.StatusServiceUnavailable, apierr.CodeAuthNotConfigured, "agent authentication is not configured"))
				return
			}

			provided := r.Header.Get(apiKeyHeader)
			if provided == "" {
				apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidKey, "invalid or missing "+apiKeyHeader))
				return
			}
			// Companion Pairing is the only authentication path.
			// The callback returns the agent_id AND the per-device HMAC
			// signing key for the presented plaintext
			// (SigningKeyForAPIKey; issue #453 PR C). A non-nil error
			// is a genuine DB failure and propagates as 500.
			result, lookupErr := cfg.LookupKey(r.Context(), provided)
			if lookupErr != nil {
				if isCancelledLookupError(r.Context(), lookupErr) {
					log.Debug("auth: agent key lookup cancelled", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path), "err", sanitizeForLog(lookupErr.Error()))
				} else {
					log.Error("auth: agent key lookup failed", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path), "err", sanitizeForLog(lookupErr.Error()))
				}
				apierr.Write(w, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "internal error"))
				return
			}
			if result.AgentID == "" {
				apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidKey, "invalid or missing "+apiKeyHeader))
				return
			}
			principal := Principal{Kind: KindMachine, Name: result.AgentID}
			signingKey := result.SigningKey

			// The API key check above always runs. Signature validation is
			// skipped only for endpoints the agent client cannot satisfy the
			// canonical-string contract for (see defaultSkipSignaturePaths).
			requireSignature := cfg.SignedRequests && !matchesAnyPath(r.URL.Path, skipPaths) &&
				!isUnsignedInboxStream(r, skipPaths)

			if requireSignature {
				tsStr := r.Header.Get(timestampHeader)
				nonce := r.Header.Get(nonceHeader)
				sig := r.Header.Get(signatureHeader)

				if tsStr == "" || nonce == "" || sig == "" {
					log.Warn("auth: agent signature rejected", "reason", "missing_header", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path))
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}

				tsNano, err := strconv.ParseInt(tsStr, 10, 64)
				if err != nil {
					log.Warn("auth: agent signature rejected", "reason", "bad_timestamp_format", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path))
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}

				now := nowFn()
				reqTime := time.Unix(0, tsNano)
				skew := now.Sub(reqTime)
				if skew > window || skew < -window {
					log.Warn("auth: agent signature rejected", "reason", "clock_skew", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path), "skew", skew.String(), "window", window.String())
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}

				var bodyBytes []byte
				if r.Body != nil {
					// http.MaxBytesReader caps the body the signature
					// validator is willing to buffer in memory; any read
					// past the cap returns *http.MaxBytesError so the
					// generic ReadAll error path below can return 413
					// instead of an arbitrary 400.
					r.Body = http.MaxBytesReader(w, r.Body, maxBody)
					var readErr error
					bodyBytes, readErr = io.ReadAll(r.Body)
					if readErr != nil {
						var maxBytesErr *http.MaxBytesError
						if errors.As(readErr, &maxBytesErr) {
							log.Warn("auth: agent signature rejected", "reason", "body_too_large", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path), "limitBytes", maxBody)
							apierr.Write(w, apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePayloadTooLarge, "request body exceeds signed body limit"))
							return
						}
						log.Warn("auth: agent signature rejected", "reason", "body_read_error", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path), "err", readErr.Error())
						apierr.Write(w, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "failed to read request body"))
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				}

				// r.URL.RequestURI() returns the raw path + query string as
				// it appeared on the wire (decoded by Go's HTTP parser but
				// not re-encoded), matching the agent client's signing
				// contract in internal/branchdam.Client.signRequest. Using
				// r.URL.Path here would silently drop the query and break
				// signed-query endpoints (e.g. /agent/check-content?fastHash=...)
				// without any error.
				//
				// HMAC key selection (issue #453 PR C): every paired
				// client signs with its per-device key (signingKey,
				// populated above). Fail closed if the LookupKey
				// implementation violates its non-nil-on-hit contract --
				// silently signing with a shared secret would re-open
				// the cross-device authority issue.
				if signingKey == nil {
					log.Error("auth: agent signature rejected (paired-path lookup returned nil signing key)", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path))
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}
				mac := hmac.New(sha256.New, signingKey)
				mac.Write([]byte(r.Method + "\n" + r.URL.RequestURI() + "\n" + nonce + "\n" + tsStr + "\n"))
				mac.Write(bodyBytes)
				expectedSig := hex.EncodeToString(mac.Sum(nil))

				if !constantTimeEqual(sig, expectedSig) {
					log.Warn("auth: agent signature rejected", "reason", "signature_mismatch", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path))
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}

				expiresAt := reqTime.Add(window)
				if !cache.CheckAndRecord(nonce, expiresAt, now) {
					log.Warn("auth: agent signature rejected", "reason", "replayed_nonce", "remoteAddr", r.RemoteAddr, "method", r.Method, "path", sanitizeForLog(r.URL.Path))
					apierr.Write(w, apierr.New(http.StatusUnauthorized, apierr.CodeAuthInvalidSignature, "invalid or missing signature"))
					return
				}
			}

			// Last, so only a caller that proved it holds the key (and
			// signed the request, when required) learns the owner's state.
			if result.OwnerDisabled {
				apierr.Write(w, apierr.New(http.StatusForbidden, apierr.CodeAccountDisabled, "the device owner's account is disabled; ask an administrator to re-enable it"))
				return
			}

			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), principal)))
		})
	}
}

// isUnsignedInboxStream reports whether r is the inbox upload and the
// single-request upload is exempt. Both bodies are the media stream, which no
// client can sign, so a skip list written before the inbox route existed
// covers it too. GET on the same path keeps its signature.
func isUnsignedInboxStream(r *http.Request, skipPaths []string) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent/inbox" &&
		matchesAnyPath("/api/v1/agent/upload", skipPaths)
}

// matchesAnyPath reports whether path matches any prefix in patterns. An
// entry ending in '/' is treated as a path prefix (e.g. "/api/v1/agent/"
// matches "/api/v1/agent/upload/foo"); all other entries are matched by
// exact equality. This is intentionally simpler than http.ServeMux's
// pattern grammar -- the agent endpoint set is small and adding an exotic
// glob language is more risk than reward.
func matchesAnyPath(path string, patterns []string) bool {
	for _, p := range patterns {
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(path, p) {
				return true
			}
			continue
		}
		if path == p {
			return true
		}
	}
	return false
}

// stripAuthentikHeaders deletes every header whose canonical name starts
// with "X-Authentik-", regardless of how many were sent or what they
// contained. Canonical form (http.CanonicalHeaderKey, which r.Header.Get/
// Del already apply) means this catches "x-authentik-username",
// "X-AUTHENTIK-USERNAME", etc. -- HTTP header names are case-insensitive on
// the wire, and Go's http.Header always stores them canonicalized.
func stripAuthentikHeaders(r *http.Request) {
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-authentik-") {
			r.Header.Del(name)
		}
	}
}

// constantTimeEqual reports whether a and b are equal without leaking
// timing information about *where* they first differ. subtle.
// ConstantTimeCompare requires equal-length inputs to make that guarantee;
// the length check itself is not constant-time, but leaking "the provided
// key's length doesn't match" is not a meaningful side channel for a fixed
// shared secret an attacker cannot otherwise probe the length of.
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// sanitizeForLog replaces CR/LF in a user-controlled value (here,
// r.URL.Path) with their visible escape sequences before it's written to a
// log record. A percent-encoded CR/LF (%0d%0a) is decoded back by
// net/url into r.URL.Path, so this is a real client-controlled
// forged-log-entry vector. Replacing rather than deleting keeps the
// injection visible as literal `\r`/`\n` instead of silently concatenating
// the forged suffix (CWE-117).
func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\r", `\r`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

// isCancelledLookupError reports whether err is a direct consequence of ctx
// being cancelled or timed out. With the pinned mattn/go-sqlite3 driver,
// interrupted context-bound statements surface ctx.Err() directly rather
// than sqlite3.ErrInterrupt. Genuine DB or I/O failures return false even
// when ctx is also done.
func isCancelledLookupError(ctx context.Context, err error) bool {
	if ctx == nil || ctx.Err() == nil || err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
