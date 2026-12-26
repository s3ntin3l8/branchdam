# Admin Personal Access Tokens (PATs)

Admin PATs are long-lived Bearer tokens an operator (or operator tooling
such as Ansible) can use to call the branchDAM admin API without a
browser session. They are the mechanism behind the issue #453 plan's
"unattended provisioning" story: pair workstations, rotate keys, and
drive the API from configuration management.

## Token format

```
bdam_pat_<43 base64-url characters>
```

The prefix makes tokens grep-able in logs and rotation tooling. The 43
characters encode 32 random bytes (256 bits).

Only the HMAC-SHA256 of the token is stored
(`user_pats.hashed_key`, hex, UNIQUE), keyed with the same pepper
pairing uses for device keys. A database-only compromise cannot
recover any token without the pepper. The plaintext is shown to the
operator exactly once — at mint time — and never re-served.

## Bootstrap mechanism

The kubeadm-init pattern: an env var mints a one-shot wildcard admin
PAT on boot, writes it to a file, and refuses to ever mint again while
the file exists.

```yaml
# config.yaml
admin:
  bootstrapPAT: ${ADMIN_BOOTSTRAP_PAT}   # any non-empty value enables it
```

or directly:

```sh
ADMIN_BOOTSTRAP_PAT=1 branchdam
```

Semantics:

- On boot, if the env var is non-empty **and**
  `<dataDir>/bootstrap-pat.txt` does not exist, the server claims the
  file path first (`O_CREATE|O_EXCL|O_NOFOLLOW`, mode 0600), then
  creates a dedicated bootstrap user (promoted to admin) and mints a
  PAT with scopes `["*"]` in a single transaction, and finally writes
  the plaintext to the already-claimed handle. The exclusive create
  closes both races: a symlink planted at the sentinel path is refused
  rather than followed, and two concurrent boots can't both mint.
  If the DB half fails after the claim, the empty file is removed so
  the failure can't block re-bootstrap.
- If the file already exists, the boot logs a skip and continues —
  the env var is consumed once. Delete the file (and the
  `user_pats` row, if you also want the token dead) to re-bootstrap.
- The bootstrap PAT satisfies every scope-gated route.

For Ansible, the playbook reads the file once, distributes the token
to the target's agent config, and the file stays on the server as the
consume-once sentinel.

## API endpoints

All endpoints require an authenticated identity (session cookie,
forward-auth, or a PAT). A PAT-authenticated request carries its
owner's `users.id`, so the endpoints work identically regardless of
which identity path authenticated the request.

Mint requires a live owner (`disabled_at` NULL). A **live admin**
(`users.is_admin = 1`) may mint any grantable scope list. A **live
non-admin** may mint only `mcp:read` and `mcp:enrich`, and may list
and revoke their own tokens. Any other scope — `admin`, `mcp:review`,
or a mix containing one — is 403, rather than a token that would be
refused on use. A disabled owner is 403 at mint and 403
(`account is disabled`) on the next use of a token they already hold.

| Method | Path | Description |
|---|---|---|
| `POST` | `/api/v1/users/me/pats` | Mint. Body: `{"name": "...", "scopes": ["..."], "expiresAt": 0}`. Returns the **plaintext once** plus metadata. |
| `GET` | `/api/v1/users/me/pats` | List (limit/offset query params). Never includes plaintext — only the first 8 hex chars of the stored hash (`hashedKeyPrefix`). |
| `POST` | `/api/v1/users/me/pats/{id}/revoke` | Soft-delete (sets `revoked_at`). Revoked tokens fail closed with 401. Returns **404** when the id matches no live PAT owned by the caller — revoking an unknown, foreign, or already-revoked id is never a silent success. |

Mint and revoke are written to `actor_audit` (`pat.minted` /
`pat.revoked`) with the hash prefix, never the plaintext or full hash.

In the web UI, every signed-in user manages their own tokens on the
**Account security** page (`/account`, in the account menu): the list
with status, last use and expiry, a create form that reveals the
plaintext once in a dialog only its Done button closes, and revoke with
a confirmation. The create form offers admins every grantable scope and
other users only `mcp:read` and `mcp:enrich`, for connecting AI
assistants over MCP. In `auth.mode: forward` this does not work yet: the three token
routes above answer 403 (`could not resolve user id`,
[#970](https://github.com/s3ntin3l8/branchDAM/issues/970)).

## Scope model

A token's `scopes` is a JSON array of strings. The wildcard `"*"`
satisfies every scope; otherwise the requested scope must appear as an
exact match. An empty scope list satisfies nothing (fail-closed
default).

Scopes are enforced **per admin route group** by the request-routing
wrapper (`patScopeFor` in `internal/httpapi/server.go`):

| Route group | Required scope |
|---|---|
| `/mcp` | any of `mcp:read`, `mcp:review`, `mcp:enrich` (or `*`); review tools also need an admin owner, see below |
| `/api/v1/users/me/pats*` | `pats:write` |
| `/api/v1/companion/pairings*` | `pairings:write` |
| `/api/v1/metrics` | `metrics:read` (see [Metrics](operations.md#metrics)) |
| `GET /api/v1/assets/{id}/segment` | `mcp:read` or `admin` |
| everything else (non-agent) | `admin` |

`/mcp` uses an any-of gate (`PATService.MiddlewareAnyOf`). The
underlying scope check is still exact-match-or-wildcard, so a token
must hold one of those three scopes (or `*`). `mcp:review` does not
imply `mcp:read`. An `mcp:review`-only token reaches `/mcp`; each read
tool checks `mcp:read` and returns a forbidden tool error without it.
When `mcp.enabled` is false, `/mcp` answers 404 after that gate. A
request with no PAT is 401, including a valid session cookie.

An MCP-only token on any other path gets 403: its scopes satisfy
none of `admin`, `pats:write`, `pairings:write` or `metrics:read`.
The few REST exceptions are listed in [mcp.md](mcp.md#0a-mcp-pat-scopes).

So a `["pairings:write"]` token drives the pairing API but gets 403 at
the PAT-management endpoints and at `/mcp`, and the bootstrap PAT's
`["*"]` passes everywhere. A new route group gains its own scope by
adding a prefix to `patScopeFor` and an entry in the handler map.

Minting is scope-capped: a PAT-authenticated caller can only mint a
token whose scopes are a subset of its own, unless it carries `"*"` —
a `pats:write` token can't mint itself a wildcard. Session and
forward-auth admins are unrestricted at mint time (their authority is
the admin model, not a token grant). A non-admin session may mint
only `mcp:read` and `mcp:enrich`; the scope cap still applies when the
caller is itself a PAT.

`is_admin` on a PAT principal is not frozen at mint time. The lookup
joins the owner's `users` row and requires `disabled_at IS NULL`, plus
either a live admin or an MCP-only scope list (mint is stricter, see
above). Demoting the owner invalidates their non-MCP tokens on the
next request (401, identical to a revoked token). Disabling the owner
invalidates every token (403; a token that was already refused for
another reason, such as a demoted owner, stays 401).

An owner whose admin status comes from the identity provider is demoted
by their next browser request that no longer asserts an admin group
(`authz.groups`, or in `auth.mode: both` also `auth.forward.adminGroups`
for a forward-JIT account).
branchDAM learns about group changes only from those requests: if the
person never comes back through the proxy, disable the account in
branchDAM (`auth.mode` `local` or `both`). Regaining the group restores the
tokens, once the user next opens the web UI (it loads `/api/v1/me`).

Because an owner who stops using the browser is never seen to lose the
group, the admin status of a forward-auth user (forward-link or
forward-JIT) also expires. Each browser request that asserts an admin group
confirms it (recorded at most once an hour). Once the last confirmation is
older than `authz.adminConfirmMaxAge` (default `720h`, 30 days), the owner
counts as a non-admin for tokens: admin-scoped tokens answer 401, minting
them is 403, and `mcp:*`-only tokens keep working without admin rights. The
next browser request asserting the group restores them, provided it is
recognisably the same person: a forward-link account is matched by the
proxy's uid (or email and username together), a forward-JIT account by
email (or by username when the proxy sends none). A request that only
shares the username confirms nothing, so a forward-JIT account whose email
changes at the identity provider, or a forward-link account whose uid and
email both change, stays expired; restore the old value, or use an account
branchDAM can match. `0` disables the expiry. Local accounts and the bootstrap token's service account never
expire. On upgrade, current admins count as confirmed at the time of the
migration.

For an MCP-only token, `LocalUserView.IsAdmin`
says whether the owner currently counts as a live admin: `is_admin` and,
for a forward-auth account, neither the admin group lost at the identity
provider nor a confirmation older than `authz.adminConfirmMaxAge`. A
non-admin assistant credential therefore does not pass `RequireAdmin` on
admin routes. Every other token keeps
`IsAdmin=true`, which the lookup's live-admin predicate already
guaranteed.

The `mcp:review` tools check that same flag on every call. A token that
holds `mcp:review` while its owner is not an admin (minted by an
earlier version, or whose owner was demoted) still authenticates and
can use its other scopes, but every review tool refuses it.

**Attribution.** A PAT-authenticated request acts *as the token's
owner*: the request Principal carries the owner's `users.id` and
username (`auth_provider` `pat`), and the attribution layer
(`internal/users.ResolveOrCreate`) returns that existing row by id —
it never provisions a users row for a token. Uploads, scans, device
pairings and `actor_audit` entries made with a PAT are therefore
attributed to the person who minted it. (Before migration `00039`,
each token lazily created a phantom `('authentik', 'pat:<hash
prefix>')` user and was attributed to that; the migration re-points
those rows at the owner and disables the phantoms.)

`last_used_at` is bumped asynchronously, throttled to one write per
60 seconds per token: an in-process per-token gate (`shouldTouch`)
collapses a request burst before any goroutine is spawned, and the SQL
`WHERE` in `TouchUserPAT` is the backstop for the same window.

## Request routing

`Authorization: Bearer bdam_pat_...` on any non-agent path is
authenticated by the PAT middleware and bypasses the forward-auth /
session-cookie identity extraction — a request can't carry both a PAT
and a session, and the PAT path never consults `X-Authentik-*`
headers. Requests without a PAT header, and **all** requests under
`/api/v1/agent/*`, continue through the existing chains unchanged: a
PAT header on an agent route never short-circuits the agent key
validation.
