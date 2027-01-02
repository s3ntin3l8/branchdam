# Local Auth (password login)

branchDAM has two authentication surfaces: a **forward-auth** path
(Authentik + Traefik ForwardAuth, covered in [`docs/forward-auth.md`](forward-auth.md))
and a **local-auth** path (password-based, session cookie, optionally
with forward-auth running side by side). This page is the operator-facing
guide to the local-auth surface. The code-level contracts live in
[`internal/auth/users`](../internal/auth/users), [`internal/auth/session`](../internal/auth/session),
and [`internal/auth/ratelimit`](../internal/auth/ratelimit); the SPA
surface is in [`web/src/pages/LoginPage.tsx`](../web/src/pages/LoginPage.tsx).

This page mirrors the structure of `forward-auth.md` (auth.mode semantics,
env contract, bring-up, runtime contract, security knobs, troubleshooting
at the end) so an operator reading one can read the other.

To try local login on one machine with no reverse proxy, follow the
[single-host quickstart](../README.md#try-it-on-one-machine).

## 1. `auth.mode`: which chain runs

The `auth.mode` config field (in `config.yaml`, under the top-level
`auth:` key) selects the chain. The default is **`forward`**, byte-identical
to branchDAM's pre-local-auth behavior — an operator who never touches
`auth.mode` keeps the existing ForwardAuth path with no other change.

| Value     | Behavior                                                                 |
|-----------|--------------------------------------------------------------------------|
| `forward` | (default) Authentik ForwardAuth via the Traefik layer only               |
| `local`   | Password-based session-cookie login only. The `X-Authentik-*` chain is off |
| `both`    | Either path authenticates. Groups from both union; local wins on Name/Email collision |

The `both` mode is the migration path: an operator can run forward-auth
for their existing users AND let a second human create a local password
account, without flipping the entire deployment. The collision rule
(local wins on Name/Email) is deliberate — the interactive login is
the source of truth for who someone is once they have a local account.

**`both` requires `http.trustedProxies`.** In `both` mode the port is also
reachable without ForwardAuth (local users log in directly), so the
`X-Authentik-*` headers are only honoured when the TCP peer matches an
**explicitly configured** `http.trustedProxies` entry (your Traefik's
IP/CIDR). With the list empty or unset, forward identity is ignored and
the server logs an error at startup; local login keeps working.
Requests with neither a trusted forward identity nor a local session get
no principal, so reads are refused as well as writes (in `forward` mode
reads stay open by design: ForwardAuth is the gate).

Empty / unset `auth.mode` is treated as `forward` (the default), so
existing configs upgrade without modification. Any other value —
including a different case such as `Both` — is a startup error
(`config validation: auth.mode "Both" is not valid: ...`); it used to
fall back to `forward` silently.

**What loads without a session** (`local` and `both`): `GET`/`HEAD` of the web app itself (the
page, its client-side routes such as `/login`, and its build files) and of `/healthz`, so a fresh
browser reaches the login or first-run setup form. `/readyz` needs no credentials either. Everything
under `/api/v1` needs a session or another credential, apart from the setup, login, logout and
password-reset endpoints the forms call.

## 2. Required env: `BRANCHDAM_SECRET_KEY`

When `auth.mode` is `local` or `both`, the server **refuses to boot**
unless `BRANCHDAM_SECRET_KEY` is set and is valid base64-decoded 32 bytes.
This is a hard fail at startup, with a log line that names the env var
verbatim:

```
auth: auth.mode is local or both, but BRANCHDAM_SECRET_KEY is missing or invalid -- refusing to boot.
Set a 32-byte base64 key in BRANCHDAM_SECRET_KEY before enabling local auth.
```

The 32-byte key is the HMAC-SHA-256 secret that signs the session cookie.
A missing or guessable secret would mean any attacker who knows the
cookie format (which is in the repo) can forge a session. The hard-fail
is the same posture as agent authentication: fail closed rather
than silently accept an insecure default.

Generate a key with:

```sh
openssl rand -base64 32
```

Store it in a gitignored `.env`.
Treat it with the same care as a database password — see section 9 for
backup implications.

## 3. First-user setup

On a fresh database, the users table is empty. The SPA's `/login` page
calls `GET /api/v1/setup/status` on mount; when the response is
`{readyForSetup: true, mode: "local"}` (or `"both"`), the page renders
the **first-user setup form** instead of the regular login. Submitting
that form POSTs to `/api/v1/setup/admin`, which:

1. Hashes the password with argon2id (parameters in section 5).
2. Inserts a `source='local', is_admin=1` user inside a single write
   transaction (count-check + create are atomic; the count being zero
   IS the implicit setup token).
3. Mints a session cookie, persists the session row, and writes a
   `login_audit` row with `source='local', outcome='ok'`.
4. Returns 200 with the session cookie set.

The setup endpoint is **not** exposed when `auth.mode='forward'` —
calling it returns 409 Conflict. It's also not re-runnable: the moment
any user exists, `readyForSetup` becomes `false` and the form goes away.
The only way to bootstrap a new database's first admin is via the form.

Why not a CLI subcommand? Because the SPA's setup form is the one path
that doesn't require the operator to have shell access on the server.
A homelab operator who can reach the web UI but lost SSH can still
recover; a CLI bootstrap would lock that recovery behind shell access.

## 4. Cookie contract

| Attribute     | Value                                                  |
|---------------|--------------------------------------------------------|
| Name          | `branchdam_session` (configurable via `auth.local.cookieName`) |
| Value         | `<cookie_id_hex>.<hmac_hex>` — 32-byte random ID + HMAC-SHA-256 over the ID, using the 32-byte `BRANCHDAM_SECRET_KEY`-derived key |
| `HttpOnly`    | `true` — JavaScript cannot read the cookie              |
| `Secure`      | `true` when the request reached us over TLS directly, or via `X-Forwarded-Proto: https` from a configured trusted proxy (see `http.trustedProxies` in `docs/configuration.md`); `false` only in plain-HTTP local dev |
| `SameSite`    | `Lax`                                                   |
| `Path`        | `/`                                                     |
| Idle timeout  | `auth.local.idleTimeout`, default `24h`; sliding, refreshed at most once a minute per session |
| Absolute timeout | `auth.local.absoluteTimeout`, default `720h` (30d)    |

`SameSite=Lax` is the same posture as the rest of the SPA: top-level
navigations from external links carry the cookie, but cross-site `POST`s
do not. `SameSite=Lax` still treats a sibling subdomain as same-site, so
the server additionally refuses state-changing requests (`POST`/`PUT`/
`PATCH`/`DELETE`, except machine `/agent/` routes) that the browser marks
`Sec-Fetch-Site: same-site|cross-site`, or, when that header is absent,
whose `Origin` scheme or host differs from the request's (the forwarded
ones are read only from `http.trustedProxies`). A TLS-terminating proxy
must therefore be trusted and send `X-Forwarded-Proto`, or browsers that
omit `Sec-Fetch-Site` are refused. Requests carrying neither header (curl,
PAT tooling, the native companion app) are unaffected.

The `Secure` attribute is conditional on the request's transport —
a plain-HTTP request from `make dev-api` (loopback) is intentionally
allowed to set a non-Secure cookie so the browser accepts it on the
local dev path. The conditional logic is in
`internal/auth/session/middleware.go`'s `SecureCookie(r, trustedProxies)`.

## 5. argon2id parameters and what they cost

The password-hash primitive is argon2id (the only modern choice that
survives the parallel-attack era; the rest of the KDF family — bcrypt,
scrypt, PBKDF2 — falls behind at current hardware). Defaults:

| Parameter   | Default | Notes                                           |
|-------------|---------|-------------------------------------------------|
| `memoryKB`  | 19456   | 19 MiB per password hash                        |
| `iterations`| 2       | Two passes over the memory cost                  |
| `parallelism` | 1     | Single-threaded per hash (simpler, portable)     |
| `saltLength` | 16     | 128-bit random salt                              |
| `keyLength`  | 32     | 256-bit derived key                              |

These match the [OWASP password-storage cheat sheet](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)
baseline. On a typical x86_64 server, a single hash takes ~50ms — high
enough to make offline brute force on a stolen database expensive, low
enough that the login flow doesn't feel slow.

Memory cost: under sustained load the server holds roughly
`memoryKB × parallelism × concurrent_logins` of argon2 working memory
(≈19 MiB per in-flight login). For a homelab serving one user, this is
negligible. For a multi-tenant deployment behind a load balancer, scale
the hash worker budget in `auth.local.argon2.*` down before scaling
the login rate up — the resource ceiling is the box's RAM, not its
CPU.

Tuning guidance:

- **Homelab (1-5 users)**: defaults are fine. Don't tune.
- **Mid-size (10-50 users)**: leave defaults; monitor `process_resident_memory_bytes`.
- **Multi-tenant / shared**: drop `memoryKB` to 12288 (12 MiB) and `iterations` to 2.
  Going below 12 MiB / 2 iter materially weakens the hash; that's the
  OWASP floor.

Existing hashes retain their original parameters when verified — the
parameter set is encoded in the stored hash itself (`$argon2id$v=19$m=...,t=...,p=...$salt$key`).
An operator can raise `memoryKB` and `iterations` and the next hash
write will use the new values; old hashes verify against their stored
parameters until the user next changes their password.

## 6. Rate limit: per-IP sliding window

The login and password-reset endpoints are gated by a per-IP sliding
window (in `internal/auth/ratelimit`). Two thresholds:

| Window   | Default failures | Default cool-off | Rationale                                |
|----------|------------------|------------------|------------------------------------------|
| Fast     | 5 within 5 min   | 60 s             | Stop a focused brute force               |
| Slow     | 10 within the slow window (defaults to the fast window, 5 min) | 5 min | Stop a slow, persistent attacker |

Both windows are per-**source IP**, not per-account. Behind a reverse
proxy the client IP comes from `X-Forwarded-For` only when the peer
matches `http.trustedProxies`, and is taken from the **right**: hops that
are explicitly listed proxies are skipped and the first remaining entry
wins, so a client-supplied leftmost entry can't be used to dodge the
limit. This
is deliberate: a per-account limiter can be defeated by trying every
account, while a per-IP limiter is shared across the whole /24 (or /48)
that the attacker controls. The trade-off is shared-fate during
NAT-collisions (corporate offices, CGNAT, IPv6 /64s) — a runaway tab on
one workstation affects the whole NAT pool — but the alternative is
unbounded enumeration.

The fast cool-off (60s) is short enough that a fat-fingered user
recovers within a minute. The slow cool-off (5min) is a hard floor for
continued abuse; an operator who needs to allow a known-bad IP
momentarily can restart the process to flush the limiter (it's an
in-process map, not persisted to SQLite).

A successful login does **not** reset an IP's failure count (failures
age out of the window by themselves); otherwise anyone with one valid
account could interleave successful logins to brute-force others
indefinitely. Concurrent attempts each reserve a slot while in flight, so
a burst of parallel guesses can't all pass before the first failure is
recorded. Every `POST /password-reset/request` counts as an attempt.
A login to a disabled account answers the same `401 invalid credentials`
as a wrong password and counts as a failure, so it doesn't reveal that
the guessed password was right.

When the limiter trips, the response is `429 Too Many Requests` with a
`Retry-After` header (in seconds) and a JSON body of the form
`{"error": "rate limited; retry after 1m0s"}`.

## 7. Forward-JIT (only when `auth.mode = both`)

When the chain is `both`, a forward-auth request with a group in
`auth.forward.adminGroups` provisions a local user on the fly. The
provisioning is **JIT (just-in-time)**: the forward-auth headers drive
the insert, the local users table gets a `source='forward-jit'` row,
and from then on the same browser session authenticates via the local
cookie path on subsequent requests (the BrowserChain and the
LocalUserView merge in `internal/auth/route.go`).

The config knobs:

- `auth.forward.adminGroups`: list of group names (forward-auth asserted
  via `X-Authentik-Groups`, pipe-`|`-delimited) that trigger JIT
  provisioning with `is_admin=1`. Empty list = no JIT, even in `both` mode.
- `auth.forward.requireEmailForJIT` (default `true`): when true, refuse
  JIT if the forward-auth asserted email is empty. A homelab Authentik
  deployment that doesn't surface email can set this to `false`; the
  JIT user is then keyed by username and the second forward-auth
  request for the same username returns the same user row.

Username-clash behavior: JIT never adopts another account's row.

- A forward-auth username that equals a local account's username gets no
  `forward-jit` row, with or without an email: the username is taken, so
  provisioning fails or is refused, a warning (`auth: forward-JIT
  provisioning failed`) is logged and the request continues without the JIT
  admin override. The user still gets the separate
  `<username>@authentik:<uid>` row described under "Disabling users", whose
  admin status follows `authz.groups` only. To give that person the JIT
  override, use a different username at the identity provider.
- A username held by a `forward-jit` row that has an email is not adopted by
  anyone presenting a different email or none. A row without an email cannot
  tell people apart: whoever sends that username without an email, and has no
  row of their own, gets that row and what it owns.
  A forward-auth user uses the `forward-jit` row only when both the username
  and the email match it, for instance after a move from `both` to `forward`,
  so their uploads and tokens stay on that row. Two empty emails also match,
  but only for a user who has no row of their own yet. Anyone else with the
  username, including a request whose email differs, gets
  `<username>@authentik:<uid>`, whose admin status follows `authz.groups`
  only. With `requireEmailForJIT: false`, JIT likewise refuses a request
  without an email for a row that has one. An MCP OAuth token does not
  resolve to a `forward-jit` row that JIT created.
- A matching email alone is not a clash. `forward-jit` rows are looked up
  by email among `forward-jit` rows only, so a local account with the same
  email stays a separate account.
- When a request carries both a local session and a forward-auth identity,
  the session's name, email and `is_admin` win (`mergePrincipals` in
  `route.go`) and JIT does not run.
- An MCP OAuth token (`mcp.oauth`) acts as the forward-auth row whose
  `external_uid` is the token's `sub`. Without such a row it can act as a
  `forward-jit` row, only if all of these hold (otherwise it is refused with
  403):
  - its `groups` claim contains one of `auth.forward.adminGroups`;
  - its `preferred_username` claim equals the row's username;
  - its `email` claim equals the row's email. A token without `email`
    matches only a row without one, and only when `requireEmailForJIT` is
    `false`.

  The email alone is not enough, because an identity provider need not keep
  addresses unique or stop users changing them. The access token must carry
  `groups`, `preferred_username` and (for a row with an email) `email`.
  Authentik adds a scope mapping's claims only when the client requests that
  scope, and `/mcp` advertises only `mcp:read`, `mcp:review` and
  `mcp:enrich`. So either add a scope mapping that returns these claims under
  the `mcp:*` scope name the client requests, or have the client also request
  `email` and `profile`. `email_verified` is not read: forward-auth headers
  carry no such flag either. A disabled row is refused, and `mcp:review`
  needs the row to be an admin that has not lost the identity-provider admin
  group. OAuth never creates a row.

## 8. Login audit log

Every authentication event — successful login, failed password, rate
limit trip, disabled-account attempt — writes a row to `login_audit`
(defined in migration `00018_local_auth.sql`). The schema:

| Column              | Notes                                                    |
|---------------------|----------------------------------------------------------|
| `id`                | Auto-incrementing                                          |
| `user_id`           | FK to `users.id`, NULL for unknown-user attempts          |
| `username_presented`| What the caller typed, before lookup                      |
| `source`            | `local`, `forward-jit-create`, or `forward-noop` (one of the three CHECK-enum values) |
| `outcome`           | `ok`, `bad-password`, `rate-limited`, `user-disabled`, `no-such-user`, `user-locked` |
| `ip`                | Source IP, resolved via `http.trustedProxies`              |
| `user_agent`        | Request `User-Agent`, truncated to 512 chars at write     |
| `details`           | Free-form JSON, default `{}`                              |
| `created_at`        | Unix seconds                                              |

Two indexes: `login_audit_user_time_idx` for "what happened to this
user" queries, `login_audit_ip_time_idx` for "who is coming from this
IP" queries. The table is append-only — there is no UPDATE or DELETE
path; the only operator-side cleanup is a manual SQLite `DELETE FROM
login_audit WHERE created_at < ?` for retention.

The follow-up PR #408 (admin user-management UI) will surface a 50-row
tail of this table on the `/admin/users` page, filterable by source and
outcome. Until that lands, the audit is queryable only via `sqlite3` on
the database file directly.

## 9. Operational notes

**Rotating `BRANCHDAM_SECRET_KEY`**: every existing session becomes
invalid the moment the key changes. There is no graceful migration —
the cookie HMAC tag is verified against the active key, and a tag
signed with the old key fails verification. The expected rotation
workflow is:

1. Notify users to log out (or just let the rotation happen; the SPA
   redirects to `/login` once `/api/v1/me` answers 401/403 for the
   now-invalid cookie, and returns the user to the page they were on).
2. Stop the server, set the new `BRANCHDAM_SECRET_KEY` in `.env`.
3. Restart. All users log in again with their existing credentials
   (password hashes are unaffected; only the cookie HMAC key changed).

Sessions do not survive a rotation. There is no key-versioning on the
cookie itself — a deliberate "fail loud" posture so an operator who
accidentally rotates can diagnose it from the symptom (everyone
unexpectedly logged out) rather than the silent alternative (some
sessions working, some not, depending on which key was active when
they were minted).

**Password-reset requests are fire-and-forget**: `POST
/api/v1/password-reset/request` always answers 200 after validating the
body, then does the account lookup, token mint and email send on a
background job. That keeps the response identical for known and unknown
addresses, but it also means a 200 does not prove an email went out.
When the job fails (a database error, the email provider failing, or the
32-job cap dropping a request during a flood) the server logs a WARN:
`password-reset: request failed`, `password-reset: email delivery failed` or
`password-reset: too many reset requests in flight`. Each of those means
a user is waiting for an email that will not arrive. Alert on them, and
use the admin reset (`POST /api/v1/admin/users/{id}/reset-password`) for
a user who reports a missing email. A server shutdown or restart lets a token
mint in progress finish but aborts an email still being sent, which logs the
same `password-reset: email delivery failed`.

**Backups**: a `branchdam.db` backup pairs with the `BRANCHDAM_SECRET_KEY`
that was active when the backup was taken. Restoring the database
without restoring the key makes the app_settings table's encrypted
fields unreadable (and the session cookies unverifiable, but those are
transient). Treat `.env` with the same care as the database file — back
it up alongside.

**Forward-auth identity stays intact**: the local-auth surface does not
change how the `X-Authentik-*` headers are read or trusted. The header
isolation invariant in `AGENTS.md` is unchanged: `internal/auth.BrowserChain`
is still the only code in the repo that reads those headers, and the
`X-Authentik-*` chain still runs in front of the local-auth chain when
`auth.mode='both'`.

**No triggers, no CASCADE**: the `users` table has no `ON DELETE`
actions on its foreign keys — every FK is `RESTRICT`. Disabling a
user (via `POST /api/v1/admin/users/{id}/disable`) sets
`disabled_at`; it does not delete the row. The flag applies to every
auth source: a forward-auth user, a local session, an OAuth token on
`/mcp` and a personal access token of a disabled account all get 403
`account is disabled` (`internal/httpapi/account_gate.go`). Login, logout,
setup and password-reset endpoints stay reachable. Devices the user paired
are refused with `403 ACCOUNT_DISABLED` on every agent route until the user
is re-enabled; no key is revoked, so they resume without re-pairing (revoke
the pairing to cut a device off for good). The one exception is a key
rotation the device had not picked up yet: its old key still expires at the
end of the grace window, and after that the device has to be re-paired. Only the account recorded as the
pairing's owner counts, and pairings with no owner are unaffected. The
Companion page marks affected devices. A local account and a
forward-auth account are separate rows, so disable both if a person has
both. The flag is enforced in every mode, and the disable and enable
endpoints (and the Users page actions) work in every mode. In `auth.mode`
`forward` they act on forward-auth accounts only: a `local` row left over
from another mode cannot sign in there and answers `404`. An admin cannot
disable their own account.

Usernames are unique in the table. A forward-auth user whose username
belongs to a local account, or to somebody else's `forward-jit` row, is
stored as `<username>@authentik:<uid>` (the uid is the `X-Authentik-Uid`
value, or the username again if the proxy sends none). The Users page and the
"Uploaded by" column show that stored name, so there are two rows to tell
apart. The forward row gets its admin status from `authz.groups`, never from
the other account. Disabling a local account leaves the forward row usable,
and the reverse. Disabling a `forward-jit` row refuses every forward-auth
request with that username or that row's email, including a user who has a
suffixed row. The row is created on the user's first `GET /api/v1/me` or first
write; until then there is nothing to disable. Audit log entries keep the name
the proxy sent. If the proxy stops sending the uid, a disabled suffixed row is
still matched by username. Without the uid, that match covers every suffixed
row stored for the username, whatever uid it carries, so a second forward
identity sharing the username inherits the disabled flag too (fail closed).
Bear this in mind if usernames are reused across uids.

Sessions for a disabled
user are revoked by clearing `revoked_at`; their `login_audit` rows
are preserved. Recovery from a "deleted everything by accident" is via
backup, not via FK behavior.

**Code paths for the load-bearing pieces**:

- Cookie mint/verify: `internal/auth/users/users.go` (`MintCookieValue`,
  `VerifyCookieValue`).
- Session CRUD: `internal/auth/users/users.go` (`CreateSession`,
  `GetSessionByCookieID`, `TouchSession`, `RevokeSession`).
- Password hash: `internal/auth/users/users.go` (`HashPassword`,
  `VerifyPassword`).
- Rate limit: `internal/auth/ratelimit/ratelimit.go`.
- HTTP handlers: `internal/httpapi/local_auth.go`.
- SPA entry point: `web/src/pages/LoginPage.tsx`.

For changes to the auth surface, run `make check` and `make check-web`
before pushing; both gates must be green. For new env vars, update
`config.example.yaml` and `docs/configuration.md` in the same PR.

## 10. TOTP multi-factor authentication

Local users can enroll a TOTP authenticator (`internal/httpapi/mfa_handlers.go`). The endpoints
are self-service: any local user, admin or not, manages their own second factor, from the SPA's
**Account security** page (`/account`, in the account menu). `GET /api/v1/me` reports
`mfaEnabled` for a local user with MFA enrolled. All four endpoints are `POST`, need a local
session, and return `503` when local auth isn't configured:

| Endpoint | Body | Effect |
|---|---|---|
| `/api/v1/mfa/setup` | none | Stores a pending secret and returns `otpauthURI`, `asciiQR` and `qrSvg` (an SVG QR code of the same URI). `409` if MFA is already enabled. |
| `/api/v1/mfa/enable` | `{"code"}` | Verifies a code from the authenticator, activates MFA, marks the calling session MFA-verified and returns `recoveryCodes` once (never shown again). |
| `/api/v1/mfa/disable` | `{"password","code"}` | Requires the current password and a valid code; rate-limited per IP (`429` + `Retry-After`). |
| `/api/v1/mfa/challenge` | `{"code"}` | Completes login for a half-authenticated session with a TOTP **or** recovery code; rate-limited per IP; `401` on a bad code, `400` if already verified. |

For a user with MFA enrolled, a password login yields a half-authenticated session: every
`/api/v1/*` route outside the MFA allowlist (the four endpoints above, `GET /api/v1/me`,
`DELETE /api/v1/session`) answers `403` with `"mfaChallengeRequired": true` until
`/mfa/challenge` succeeds. MFA outcomes are recorded in the login audit log (section 8).

A self-service password reset (`/password-reset/confirm`) keeps MFA enrolled, so a reset link
alone (mailbox access) is not enough to take over an MFA-protected account. An admin reset
(`/admin/users/{id}/reset-password`) clears MFA and recovery codes; that is the recovery path for
a user who lost both their authenticator and their recovery codes.
