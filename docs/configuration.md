# Configuration reference

Field-by-field reference for `config.yaml`, sourced from [`internal/config/config.go`](../internal/config/config.go)
— that file is the ground truth; this document explains *effect*, not just shape.
[`config.example.yaml`](../config.example.yaml) is the copyable starting point; use this document
to look up what a field actually does, what happens if you get it wrong, and which fields are easy
to forget because they don't appear in the example at all.

All string values may reference the environment as `${VAR}`, expanded at load time
(`config.Load` → `expandEnv`). **An unset variable is left as the literal `${VAR}` text**, not
emptied — a typo'd variable name fails loudly (as an invalid tier string, etc.) rather than
silently producing an empty value. Two exceptions are handled explicitly by `config.Load`:

- An unresolved `${VAR}` in `immich.apiUrl` (e.g. `IMMICH_API_URL` unset) is treated as **empty**
  and logs a warning: Immich sync is disabled. An unresolved `${VAR}` in `immich.apiKey` is a
  **fatal load error** (`validateSecretExpansion`: "unresolved environment variables in
  security-sensitive fields") only when `immich.apiUrl` is non-empty after that step; with no URL
  the key is ignored. A variable that is *set but empty* (as in `.env.example`) is also fine and
  leaves Immich disabled.
- An unresolved `${VAR}` in `admin.bootstrapPAT` is treated as **empty** (bootstrap off), so the
  literal `${...}` text never becomes a wildcard admin PAT secret.

## Precedence: `.env`/`config.yaml` vs. the settings UI

`.env`/`config.yaml` are the bootstrap: they are read once, at process start, by
`config.Load`. On top of that, `internal/settings` resolves an `app_settings` database table of
UI-configured overrides, keyed by field. **A field having a row in `app_settings` at all is what
makes it an override — its stored value can be an explicit empty string**, which beats a populated
`.env`/`config.yaml` value on purpose (e.g. disabling Immich from the UI even though
`IMMICH_API_URL` is still set in `.env`). This is not a "non-empty wins" merge; a present row always
wins, regardless of what it holds.

For a handful of fields whose own "empty" value already means "not configured" — `immich.apiUrl`
and `immich.libraryId`, where the sync worker already treats either as its off-switch — a literal,
never-expanded `${VAR}` (e.g. one that reaches the sync supervisor through the settings layer
rather than through `config.Load`, which already blanks an unresolved `immich.apiUrl`) is treated identically to an empty value by the worker
(`internal/sync.Supervisor` checks for `${`). This does **not** apply to most fields: the general
"fails loudly on a typo'd variable name" behavior described above is unchanged everywhere else.

`GET`/`PUT /api/v1/settings` (gated to an authenticated admin user, same `authz.groups`
membership every other write route uses — never a machine/agent principal, on either method) is
the API behind the Settings page. It exposes every registered
field's current value, whether it's overridden or coming from `config.yaml`/`.env`
(`source: "override" | "config"`), and whether it takes effect immediately or needs a restart
(`applyMode: "live" | "restart"`) — see `internal/settings/registry_*.go` for the authoritative list.
One domain is intentionally excluded from the registry, not just left for later:

- **`authz.groups` is display-only** (`applyMode: "never"`, `editable: false`) — it gates the
  settings route itself, so a UI edit that locked the operator out of every admin group would have
  no recovery path. Change it only via `config.yaml`/`.env`.

`applyMode` per registered field (authoritative: `internal/settings/registry_*.go`):

- `live`: `immich.apiUrl`, `immich.apiKey`, `immich.libraryId`, `immich.exportPath`, `immich.libraryPathPrefix`, `immich.autoExport`,
  `pruning.enabled`, `pathRewrites`, `ingest.namingTemplate`, `trash.retentionDays`, `trash.removeFromDevicesDefault`,
  `retire.onReject`, `retire.onUsedInFinal`,
  `metadata.autoInherit`, `metadata.defaultTimezone`, `cameraClockOffsets`, `cameraTimezones`,
  `publish.minPreviewEdge` (default 2000: the shortest long edge a RAW's embedded preview needs to be published).
- `restart`: `logLevel`, `workers.*`, `ingest.hashWorkers`, `ingest.probeWorkers`, `thumbnails.*`, `http.readTimeoutSecs`,
  `http.writeTimeoutSecs`, `http.exposeOpenAPI`, `http.trustedProxies`, `agent.signedRequests`,
  `agent.replayWindowSecs`, `agent.signedMaxBodyBytes`, `agent.skipSignaturePaths`.
- `never` (display-only): `listenAddr`, `database.path`, `authz.groups`, `publish.enabled` (set once by
  `POST /api/v1/publish/activate`, `docs/curation.md` 9).

Operator Path Rewrites (`pathRewrites`) are registered with `applyMode: "live"` and `editable: true` — UI overrides take effect immediately for subsequent project file introspection. Reverting the override restores the rules from `config.yaml`.

Naming Template (`ingest.namingTemplate`) and Trash Retention Days (`trash.retentionDays`) are registered with `applyMode: "live"` and `editable: true` — UI overrides take effect immediately for subsequent ingest and background trash pruning passes.

Secret-typed fields (e.g. `immich.apiKey`) are encrypted at rest with a key from
`BRANCHDAM_SECRET_KEY`, never returned by `GET` (only `hasValue: true`), and a `PUT` fails with
`422` if the key isn't configured — see [`operations.md`](operations.md) for backup/restore
implications and what happens if that key is absent or lost.

## Top level

| Key | Type | Default | Effect |
|---|---|---|---|
| `listenAddr` | string | `:8080` | The stdlib `http.Server` bind address. Only ever reached by Traefik in the shipped compose setup — the container publishes no ports. |
| `logLevel` | string | `info` | One of `debug`/`info`/`warn`/`error`. The `-debug` CLI flag or `BRANCHDAM_DEBUG` env var overrides this to `debug` regardless of what's here. |
| `logFormat` | string | `text` | `text` or `json`; any other value fails startup. `json` writes one JSON object per line, for Loki, ELK and the like. An error loading the config file itself, and warnings raised while loading it, are always text. Set only in `config.yaml`; restart to change. |

## `database`

| Key | Type | Default | Effect |
|---|---|---|---|
| `path` | string | `/data/branchdam.db` | **Must be absolute.** `storage.Guard`'s `canonicalize` rejects a relative path; more subtly, a storage location with a bad `rootPath` (see below) doesn't fail startup — it's silently skipped and marked inactive, so check Storage Health after first boot rather than trusting a clean startup log alone. |
| `preMigrationBackups` | int | `3` | Snapshots kept in `backups/` next to `path`, one taken before a startup that applies schema migrations; each is about the size of the database. `0` takes no snapshot and prunes none. If a snapshot fails the server refuses to migrate and exits. Restart to change. See [operations.md](operations.md#backup-and-restore). |

## `http`

| Key | Type | Default | Effect |
|---|---|---|---|
| `readTimeoutSecs` | int | 15 | `http.Server.ReadTimeout`. Authenticated agent/browser uploads use this as the idle budget for each body read instead of a total transfer deadline (`0` disables it). |
| `writeTimeoutSecs` | int | 15 | `http.Server.WriteTimeout`. Authenticated agent/browser uploads clear it during transfer and processing, then apply a fresh deadline when the response begins. |
| `trustedProxies` | list of string | unset | IPs / CIDRs (or `"*"`) from which `X-Forwarded-*` headers are honored. **Unset trusts every source** (backward-compat; logs a startup WARN). **An explicit empty list `[]` denies all forwarded headers.** In `auth.mode: both` forward-auth identity headers are honored only from a non-empty list; with it unset/empty, forward login is disabled (local login still works). The companion-pairing QR is stricter: its `server=` value — the host the paired device's plaintext API key is delivered to — honors `X-Forwarded-Host` **only** from a peer in this list, so with it unset the QR carries the server's own listen address instead. Set it to your reverse proxy's IP/CIDR (Traefik's) for a QR a phone can reach. Restart to change. |
| `accessLog` | bool | `true` | Logs one `http request` line per request: `method`, `pattern` (the matched route, never the raw URL), `status`, `bytes`, `duration` (nanoseconds in `json` format) and `principal` (`user`, `machine`, `pat` or `anonymous`; OAuth callers count as `user`, and a request whose credential was refused, including a token lacking the route's scope, counts as `anonymous`). No path, query, header or user identifier is written. `GET`/`HEAD` of `/healthz`, `/readyz`, `/api/v1/events` and the web app's static files are logged at `debug`, everything else at `info`. Set only in `config.yaml`; restart to change. |
| `exposeOpenAPI` | bool | `false` | Serves `/openapi.json`, `/openapi.yaml`, and `/docs`. **Recommended `true` for a test deploy**: the route is already behind Authentik like everything else, and a live, always-current API reference beats a hand-written one that drifts. Leave `false` once you're not actively poking at the API. |

## `workers`

| Key | Type | Default | Effect |
|---|---|---|---|
| `hashWorkers` | int | `0` (auto) | **Legacy alias** for `ingest.hashWorkers`: honored only when `ingest.hashWorkers` is `0`, so existing configs keep their pool size. 0 with both keys unset means `config.DefaultIngestWorkers` (4). Hashing is I/O-bound on a NAS — going wider than the default can thrash disks rather than speed anything up. |
| `fullHashPolicy` | string | `tier3_and_collision` | One of `always` / `tier3_and_collision` / `never`. Controls when the expensive BLAKE3-256 `full_hash` runs, versus relying on the cheap xxHash64 `fast_hash` remap key alone. |
| `perceptualHash` | bool | `true` | Enables pHash extraction (`internal/hashing.PerceptualHash`, via `internal/probe`'s RAW-preview fallback chain when an image isn't natively decodable, and one `ffmpeg` frame decode per new or changed video). Everything Tier-3 heuristic matching does (Hamming distance ≤ 10) and `/similar` lookups depend on this being on. Turn it off only if you want faster scans and don't need pHash similarity or Tier-3 pHash bonuses. |
| `decodeMemoryMB` | int | `1024` | Memory in MB that all image decodes in the server may hold at once: thumbnails, perceptual hashes (uploads and scans), face, smart search and on-screen text scans, and previews. Each takes a share sized from the image's dimensions (about 350 MB for a 42 MP 4:2:0 JPEG scaled to 1600 px, 150 MB for its thumbnail; progressive JPEGs take more) and waits while the budget is full; uploads, scans and requests go before background work, and an image larger than the whole budget runs alone. The waiting does not count against per-file timeouts. It does not cover `exiftool`, `ffmpeg` or `ffprobe`, and the process can use more than this before Go's garbage collector frees finished images. `0` means the default. Takes effect after a restart. |

## `clock`

Demo instances only (`scripts/demo`, `make demo`).

| Key | Type | Default | Effect |
| --- | --- | --- | --- |
| `fixed` | string (RFC 3339, e.g. `2026-10-15T09:00:00Z`) | unset (the system clock) | Freezes the server's clock (`internal/clock`) at that instant: every timestamp it writes or shows (SQLite's `unixepoch()` included) and every UUIDv7 it generates derive from it, and nothing advances. **The server refuses the key unless `BRANCHDAM_DEMO=1`** and logs a startup WARN when it is set. Deadlines, timeouts, throttle windows, agent request-signing skew and TOTP steps keep running on the real clock. A frozen clock reaches `ServerTimeUnix` in the agent handshake, so a device paired to such an instance sees a large skew against its own clock. |

## `agent`

| Key | Type | Default | Effect |
|---|---|---|---|
| `signedRequests` | bool | `false` | Require HMAC-SHA256 signatures and replay protection on agent endpoints. The HMAC key is the device's own raw API key (the `X-API-Key` value) -- the key `branchdam-agent` and `branchdam-mobile` already sign with; see [`agent-api.md`](agent-api.md#request-signing-agentsignedrequests). |
| `replayWindowSecs` | int | `300` | Maximum allowed clock drift / nonce replay window in seconds. |
| `signedMaxBodyBytes` | int | `16777216` (16 MiB; `0` = default) | Max body the signature validator buffers on signed JSON agent endpoints; over-limit requests get `413`. |
| `skipSignaturePaths` | list of string | `[/api/v1/agent/upload]` | Paths that bypass signature validation (the API key check still runs). Entries ending in `/` match as a prefix, others exactly. Unset uses the default (the streaming upload route); an explicit empty list exempts nothing. `POST /api/v1/agent/inbox` is exempt whenever `/api/v1/agent/upload` is. |
| `trashOnDeviceDeletion` | bool | `false` | **Deprecated.** Replaced by a per-device default (`device_pairings.delete_default`: `ignore`, `trash`, `ask` or `hide_and_review`), edited on the Companion pairing page and returned in the handshake. New pairings start on `ask`. The key still loads, so an existing `config.yaml` works, and it is read once at startup, only to fill the default of a pairing that has none yet (`true` gives `trash`, `false` gives `ask`; an `app_settings` override of the old Settings switch counts). It never overwrites a default that is already set and is read nowhere else. It is no longer a Settings field. See [`EVENT_NODE_DELETED`](agent-api.md#34-event_node_deleted). |
| `minClientVersion` | string | `""` | Oldest `branchdam-agent` / `branchdam-mobile` version you consider current, as `MAJOR.MINOR.PATCH`. The handshake reports it; an older client is still served, but the server logs a warning (once per device per process) and the Companion pairing page shows "Client outdated". A `clientVersion` that is not a semantic version (e.g. `dev`) is never marked. An invalid value fails startup. Set in `config.yaml` only; it is not a field on the Settings page. |

Agent authentication is per-device pairing only — no shared `apiKey` field exists. Each paired device gets its own key via `POST /api/v1/companion/pairings` (see [`agent-api.md`](agent-api.md)).

## `mcp`

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Mounts the in-process MCP server (Streamable HTTP) at `/mcp`. Off, that path stays 404. On, it accepts a personal access token (`mcp:read` for the read tools; `mcp:review` alone can connect but the read tools refuse; the review tools also need an admin user). When `oauth` is set it also accepts an OAuth access token. A browser session or Authentik forward-auth identity alone is 401, even a valid admin one. Restart to change: the route is registered once at startup. See [`deploy.md`](deploy.md) and [`mcp.md`](mcp.md). |
| `oauth.issuer` | string | empty | Issuer URL copied from the Authentik provider's OpenID discovery `issuer`, including a trailing slash if the document has one. Empty (or an empty audience) leaves `/mcp` PAT-only. |
| `oauth.audience` | string | empty | Absolute public MCP URL, for example `https://dam.example.com/mcp`. Tokens must carry this `aud`. It is also the `resource` value in protected-resource metadata. The `WWW-Authenticate` `resource_metadata` URL is this origin plus `/.well-known/oauth-protected-resource`. |
| `oauth.scopeClaims` | map | empty | Claim name, then claim value, then a list of `mcp:read`, `mcp:review`, `mcp:enrich`. `mcp:review` additionally requires the user to be an admin (`users.is_admin`, which for an Authentik user follows `authz.groups`; a `forward-jit` row keeps its stored `is_admin` and loses the authority once `idp_admin_lost_at` is set). Other strings in the list are ignored. A token with no mapped value is 403. A token that matches no existing Authentik user (by `sub`) or `forward-jit` row (by the `groups`, `preferred_username` and `email` claims, see [`local-auth.md`](local-auth.md#7-forward-jit-only-when-authmode--both)) is 403; no user is created. |

## `authz`

| Key | Type | Default | Effect |
|---|---|---|---|
| `groups` | list of string | empty | Groups permitted write (mutating-method) access on browser-routed endpoints, matched against `X-Authentik-Groups`. **Empty means every authenticated forward-auth user has write access** — the solo-homelab default — and logs a startup WARN naming `authz.groups` so the choice isn't silent. Local-session users (`auth.mode` `local`/`both`) are never covered by this list or its empty default: their admin status is the `users.is_admin` column alone, and a non-admin local user can read, plus make the writes listed under [What a non-admin can write](#what-a-non-admin-can-write). Must match the Authentik group name exactly; there's no validation against Authentik's own group list. |
| `adminConfirmMaxAge` | duration | `720h` | How long a forward-auth user (forward-link or forward-JIT) stays an admin for their personal access tokens after the last browser request that asserted an admin group (see [admin-pats.md](admin-pats.md)). `0` disables the check; a negative value fails startup. The confirmation is recorded at most once an hour, so a window of about an hour or less expires while the user is still browsing. Local accounts are unaffected. Set only in `config.yaml`; restart to change. |

### What a non-admin can write

A non-admin is a local user with `users.is_admin` off, or a forward-auth user outside a non-empty
`authz.groups`. The exception: in `auth.mode: both`, such a user is an admin when their groups match
`auth.forward.adminGroups` and their `forward-jit` row has `users.is_admin` on.

Besides reading, `openAPIMiddleware` (`internal/httpapi/server.go`) lets an authenticated non-admin
user through to:

- **Enrichment writes** (`isUserEnrichment`): tags and annotations (`isEnrichmentAPI`; not
  `/api/v1/tags/revert`, which is admin-only), manual locations, capture time, named places and
  location suggestions (`isLocationWriteAPI`), people (`isPeopleWriteAPI`), faces
  (`isFacesWriteAPI`), asset fields (`isFieldsAPI`), collections (`isCollectionsAPI`; a publishing
  collection stays admin-only, `checkCollectionWriter`) and saved filters (`isSavedFiltersAPI`).
  See [`multi-user-attribution.md`](multi-user-attribution.md) for how writes are attributed.
- **Trash purge** (`POST /api/v1/trash/purge`, `trashPurgePath`): permanent deletion, limited to
  assets they uploaded (`handlePurgeTrash`).
- **Their own personal access tokens** (`isOwnPATManagement`): list, revoke, and mint tokens with
  `mcp:read` and `mcp:enrich` only (`internal/httpapi/pats.go`; see [`admin-pats.md`](admin-pats.md)).
- **Agent imports** (`isImportDismissal`): dismiss one (`DELETE /api/v1/imports/{agentId}/{runId}`).
- **Their own MFA** (local accounts, `localSelfServicePaths`): see
  [`local-auth.md`](local-auth.md#10-totp-multi-factor-authentication).

## `auth`

Selects which authentication chain runs, and tunes the local-auth
surface. See [`docs/local-auth.md`](local-auth.md) for the full operator
guide (cookie contract, argon2id parameters, rate-limit thresholds,
forward-JIT semantics, operational notes). The `auth.mode` field is
the only one most operators ever touch; the rest have safe defaults.

| Key | Type | Default | Effect |
|---|---|---|---|
| `mode` | string | `forward` | One of `forward` (default, pre-#407 behavior), `local` (password login only), or `both` (either path authenticates; local wins on Name/Email collision). Empty / unset is treated as `forward`, so existing configs upgrade without modification. Any other value (case-sensitive, so `Both` too) fails startup with `config validation: auth.mode "..." is not valid`. |
| `local.cookieName` | string | `branchdam_session` | The session cookie name. Change if you run multiple branchDAM instances behind the same parent domain and need to disambiguate. |
| `local.idleTimeout` | duration | `24h` | Idle-timeout: the session is revoked if no authenticated request lands within this window after the last `TouchSession`. Activity refreshes the window at most once a minute per session (or every quarter of `idleTimeout`, if shorter), so the effective idle limit can be up to that much shorter than configured. |
| `local.absoluteTimeout` | duration | `720h` (30d) | Absolute timeout: the session is revoked once this elapses, regardless of activity. Reset on each successful login. |
| `local.argon2.memoryKB` | int | `19456` (19 MiB) | Memory cost of the password hash. See local-auth.md §5 for tuning guidance. |
| `local.argon2.iterations` | int | `2` | Iteration count. |
| `local.argon2.parallelism` | int | `1` | Parallelism per hash. |
| `local.argon2.saltLength` | int | `16` | Salt length in bytes. |
| `local.argon2.keyLength` | int | `32` | Derived key length in bytes. |
| `local.rateLimit.maxFailuresFast` | int | `5` | Fast-window failure threshold (per source IP). |
| `local.rateLimit.fastWindow` | duration | `5m` | Sliding window for the fast threshold. |
| `local.rateLimit.coolOffFast` | duration | `60s` | Cool-off applied when the fast threshold trips. |
| `local.rateLimit.maxFailuresSlow` | int | `10` | Slow-window failure threshold. |
| `local.rateLimit.slowWindow` | duration | `5m` (defaults to the fast window; never smaller than it) | Sliding window for the slow threshold. |
| `local.rateLimit.coolOffSlow` | duration | `5m` | Cool-off applied when the slow threshold trips. |
| `local.passwordReset.tokenTTL` | duration | `24h` | Lifetime of a self-service password-reset token. Blank or non-positive uses `24h`; a malformed value refuses to boot. |
| `forward.adminGroups` | list of string | empty | Forward-auth asserted group names that trigger JIT provisioning of a local `is_admin=1` account. Only meaningful when `auth.mode='both'`. Empty list disables JIT entirely. |
| `forward.requireEmailForJIT` | bool | `true` | When true, refuse JIT provisioning if the forward-auth asserted email is empty. A homelab Authentik deployment that doesn't surface email can set this to `false`; the JIT user is then keyed by username. |
| `email.provider` | string | `log` | Outbound-email backend. `log` (default) prints would-be-sent messages to slog — the password-reset handler still mints tokens either way, but the rendered preview (and the `smtp` send) both require `email.baseURL` to be set; see below. `smtp` delivers via `auth.email.host:port`. |
| `email.host` | string | — | SMTP server hostname. Used by `provider=smtp`. |
| `email.port` | int | `587` | SMTP server port. `587` for STARTTLS, `465` for implicit TLS, `25` for plain. |
| `email.username` | string | empty | SMTP AUTH username. Empty = no AUTH. |
| `email.password` | string | empty | SMTP AUTH password. Supports `${VAR}` expansion; keep in a gitignored `.env`. |
| `email.from` | string | — | Sender address, e.g. `branchDAM <noreply@example.com>`. Format-validated at send time (`mail.ParseAddress`); a CR/LF in the configured value refuses to send. |
| `email.tls` | string | `starttls` | TLS mode. `starttls` (default): require STARTTLS — refuses to send if the server doesn't advertise it (no silent downgrade). `implicit`: TLS-from-dial (port 465). `none`: plain (dev only). |
| `email.baseURL` | string | empty | Public-facing base URL used to build links in outbound messages, e.g. `https://branchdam.example.com`. **Required for the reset link to be sent at all, for every provider** (including `log`): there is no fallback to the inbound request's `Host` header, which is attacker-controlled. When `baseURL` is unset, the handler logs a `WARN` and skips email delivery for that request — including the `provider=log` preview — rather than embed an untrusted host in the link. |

When `auth.mode` is `local` or `both`, the server **refuses to boot**
unless `BRANCHDAM_SECRET_KEY` is set and is valid base64-decoded 32 bytes
(see [`docs/local-auth.md`](local-auth.md) §2). When `auth.mode='forward'`
(the default), `BRANCHDAM_SECRET_KEY` is only used for app-settings
encryption (immich / agent API keys stored in the SPA), not for
session-cookie signing — that path is closed off entirely.

## `ingest`

| Key | Type | Default | Effect |
|---|---|---|---|
| `namingTemplate` | string | `{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}` | Path and filename pattern evaluated by server when ingesting media (`POST /api/v1/agent/upload`). The template accepts `{yyyy}`, `{mm}`, `{dd}`, `{hh}`, `{min}`, `{ss}` (capture date and time in UTC, with two-digit time values), `{camera_make}` (fallback `unknown_make`), `{camera_model}` (the canonical camera name, so a DJI still and video of one camera share a folder; folders already made with a raw name such as `PP-101` are not moved, and a repath preview proposes it only on request; fallback `unknown_camera`), `{media_type}` (`timelapse` and `panorama` for frame stills in their original or kept set folders, `video` for video and camera RAW video, `photo` for other images and still RAW, `audio` for standalone audio, `other` otherwise; when `{media_type}` is a whole folder in the directory part, a frame set's folder drops its `<set>_` prefix; a repath plan moves a lone audio file like any other media, places a `.aac` next to the video of the same directory and filename stem as upload does, and places every other indexed audio file, including a `.aac` with no such video, by the template itself), `{lens_model}` (sanitized EXIF lens model, fallback `unknown_lens`), `{original_name}`, `{stem}`, `{ext}`. On upload, companion files follow their master's directory. Devices receive the template in the handshake. Older desktop agents do not recognize `{camera_make}`, `{hh}`, `{min}`, `{ss}`, `{media_type}`, or `{lens_model}`. Editable live via web UI settings. |
| `hashBackfillConcurrency` | int | `1` | Files the background full-hash backfill (`internal/hashbackfill`) reads at once. The backfill computes a missing BLAKE3 `full_hash` for live nodes the `workers.fullHashPolicy` covers (Tier-3 masters by default), which a differential scan never does, so such a master can authorise Tier-1 pruning. It pauses while a scan runs; the remaining backlog shows on Storage Health. Applied at restart. |
| `hashWorkers` | int | `0` (auto: 4, or `workers.hashWorkers` when that is set) | Goroutine count for the **hash stage** of a scan: open through `storage.Guard`, xxHash64 `fast_hash`, and the optional BLAKE3 `full_hash`. Hashing is I/O-bound, so a slow mount is governed by this and by each location's `maxConcurrentReads`, not by going wider. Restart to change. |
| `probeWorkers` | int | `0` (auto: 4) | Goroutine count for the **probe stage**: exiftool, ffprobe and the image/video perceptual hashes. A hashed file is handed from the hash pool to this one over a bounded queue, so a 50 GB video's read no longer occupies the worker that would have probed the next files, and one slow probe cannot stall hashing. Restart to change. |

The two stages share one per-path in-flight set, so the same file submitted twice by concurrent
scans (a full scan and a differential sweep, say) is still processed once. Both queue depths are
reported per stage by `GET /api/v1/progress` and `GET /api/v1/jobs` under `queues.hash` /
`queues.probe` (`queued`, `inFlight`, `capacity`, `workers`).

In **Settings → Ingest & naming**, build the naming template by dragging
tokens, folder separators (`/`), hyphens, underscores, and free text into place. Click a palette
chip to append it. Focus a layout chip and press Left or Right to move it, or Delete to remove
it. **Edit as text** opens the same template as a raw string. The preview shows paths calculated
by the server for up to five recent assets (keeping any already-rendered set folder), or a sample
asset if the library is empty, with one sample timelapse frame shown separately under **Example
timelapse frame**.

Settings saves reject unknown `{...}` tokens, a leading `/`, and path segments equal to `.`
or `..`. The last segment must include `{original_name}` or `{stem}`. An empty template uses
the default. Existing templates from `config.yaml` or saved Settings overrides stay in effect.
The preview shows any validation errors so you can correct the template before saving.
Changes apply to new uploads only. Use **Re-organise archive** to re-path existing files.

### Timelapse and panorama folders

DJI cameras write each timelapse and panorama into its own card folder, and every set restarts at
frame 0001. A file is a frame of a set when both its name and the name of its card folder (the
upload's `sourceFolder`) match, ignoring case:

| Set | File name | Card folder |
|---|---|---|
| `timelapse` | `TIMELAPSE_NNNN.<ext>` | `NNN_NNNN` |
| `panorama` | `PANO_NNNN.<ext>` | `NNN_NNNN` |

For such a file one folder, `<set>_<camera model>_<card folder>`, goes between the template's
folders and the file name: `2026/08/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG`. When the
template already has `{media_type}` as a whole folder in its directory part (not mixed with other
text in a segment or in the file name), the `<set>_` prefix is dropped so the folder is
`<camera model>_<card folder>`: `2026/08/timelapse/DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG`. An
unprefixed `<model>_<card folder>` is recognised as a set folder only when one of its ancestor
folders inside the storage location is named `timelapse` or `panorama` matching the frame's kind.
The camera model keeps two cameras' identical folder numbers apart. Once a frame of a set is stored, later
frames go to the same directory, whatever their own capture date, so upload frame 0001 first. This
looks only at the set folder's name, so if a camera ever reuses a folder number, the new set joins
the old folder and clashing names get a `_1` suffix. Other files render as before. **Path preview**
and **Re-organise archive** both keep an already-rendered set folder (adding or dropping the `<set>_`
prefix to match the template); **Re-organise archive** moves a set folder as a whole (renamed `_1`
frames included), dating it from its lowest-numbered frame, and it also files a `NNN_NNNN` folder
that was copied into the archive the same way.

## `pruning`

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `true` | Global kill-switch for `POST /api/v1/prune`; when `false` the endpoint answers `409` ("pruning is disabled by server configuration"). Per-location eligibility (`prunable`, `cacheTtlHours`) is under `storageLocations`. Live-editable via the settings API. |

## `metadata`

| Key | Type | Default | Effect |
|---|---|---|---|
| `autoInherit` | bool | `true` | Automated EXIF/XMP identity-metadata inheritance from the winning parent edge to the child on edge confirmation or auto-acceptance. **On by default, and it rewrites the child file in place** (`exiftool -overwrite_original`, allow-listed identity tags only -- the EXIF camera fields, GPS, and the resolved place names (city, region, country, ISO country code) written as IPTC/XMP location tags -- through `storage.Guard`, so never on a read-only tier). Camera companion files (DJI `.LRF` proxies, `.SRT` and `.XMP` sidecars, and `.AAC` audio) keep their lineage edge but are never written into. A field the child's file already carries is never overwritten -- the plan reads the child's file to find out, so a city an editor or the user wrote into it survives even on assets indexed before the place names were recorded. Turn it off to keep every file byte-for-byte as ingested. Live-editable via the settings API. |
| `defaultTimezone` | string | `""` | IANA time zone (e.g. `Europe/Berlin`) a capture time with **no zone of its own** is read in when neither the asset's own GPS position, a `cameraTimezones` entry nor geotagged neighbours name one. Empty means UTC, which is how such a time was always read. An unknown name is refused by the settings API and by `config.yaml` validation. See [Capture-time zones](#capture-time-zones). Live-editable via the settings API. |
| `autoLocation` | bool | `true` | Resolve each asset's GPS point (its own EXIF, a DJI `.srt` telemetry proxy, or its winning parent) to city, region and country, and match it against named places. Fully offline: an embedded GeoNames extract and Natural Earth country boundaries, no network calls. Manual locations are never changed. Writes only database rows, except that when `autoInherit` is on, resolving a node's location re-runs inheritance for that node so the newly resolved place reaches an inheritance child's file without waiting for another scan. A DJI video whose embedded telemetry or `.srt` cannot be read, or takes longer than 2 minutes, is logged once as a warning and retried after 1 hour, doubling with each further failure up to 7 days; changing the video or its `.srt` (size or modification time) retries it at once. Live-editable via the settings API. |

## `map`

Configures the `/map` view and the DJI flight path previews in the Location panel on asset detail pages. By default, the browser loads raster map tiles directly from OpenStreetMap's tile servers, which exposes the viewer's IP address and viewport to OpenStreetMap. Tile requests also send this instance's origin (scheme, host and port, never a path) as the `Referer` to whichever host `tileUrl` (or `tileUrlDark`, while the dark theme uses it) names, because OpenStreetMap blocks requests without one; the rest of the app sends no referrer. Set `enabled: false` to disable the map view and omit the tile host from `Content-Security-Policy`, or point `tileUrl` at a self-hosted tile server. All ten fields are live-editable via the settings API.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `true` | Show maps in the Map view and the asset detail Location panel, and permit the configured `tileUrl` and `tileUrlDark` origins in `Content-Security-Policy` `img-src`. Live-editable via the settings API. |
| `tileUrl` | string | `https://tile.openstreetmap.org/{z}/{x}/{y}.png` | Raster tile URL template. Must start with `https://` and include `{z}`, `{x}`, and `{y}` placeholders. The host may also contain `{s}` (a tile subdomain, as in `https://{s}.basemaps.cartocdn.com/...`): `Content-Security-Policy` `img-src` then names the host once per subdomain `a`, `b`, `c` and `d`, and nothing else under that domain. `{s}` outside the host and `{r}` are rejected. Live-editable via the settings API. |
| `tileUrlDark` | string | `""` | Optional tile URL template the web UI uses instead of `tileUrl` while it is in dark theme. Same format as `tileUrl`. Empty uses `tileUrl` in both themes. When set, `img-src` permits both tile hosts. Live-editable via the settings API. |
| `renderer` | string | `raster` | `raster` draws the maps with Leaflet from `tileUrl`. `vector` draws the Map page, the flight path and the location maps on asset detail pages with MapLibre GL (tilted 3D buildings, a "3D" toggle on the interactive maps) from `styleUrl`; browsers without WebGL, or a style that fails to load, fall back to the raster map (on the Map page with a dismissible notice, on the asset detail maps silently). MapLibre is loaded only when one of those maps uses it, so with `vector` those pages request the style, tile, glyph and sprite hosts from `styleUrl`'s origin. With `vector`, `Content-Security-Policy` also gets the `styleUrl` origin in `connect-src` and `img-src`, plus `worker-src 'self' blob:` and `child-src 'self' blob:`; with `raster` the policy is unchanged. One of `raster`, `vector`, `mapbox`. Live-editable via the settings API. `mapbox` does the same with Mapbox GL (Mapbox Standard 3D buildings, Mapbox terrain) from `mapboxStyleUrl` and `mapboxToken`; with no token the maps stay raster. Only with `mapbox`, `Content-Security-Policy` gains `https://api.mapbox.com` (`connect-src`, `img-src`) and `https://events.mapbox.com` (`connect-src`), plus the blob worker, and the MapLibre style and terrain origins are not added. No Mapbox origin appears for `raster` or `vector`. |
| `styleUrl` | string | `https://tiles.openfreemap.org/styles/liberty` | HTTPS URL of a MapLibre style JSON the vector renderer loads (OpenFreeMap needs no token). Must start with `https://`, have a host and contain no whitespace or `;`. Its origin must also serve the style's tiles, glyphs and sprites, as the policy allows only that origin. Live-editable via the settings API. |
| `terrainUrl` | string | `https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png` | Raster-DEM tile URL template in Terrarium encoding (the free AWS open elevation tiles need no key). With `renderer: vector`, switching the "3D" toggle on draws hills, mountains and valleys as relief with hillshading, and a drone flight path at its real height above the terrain (take-off ground elevation plus the relative altitude; the absolute altitude when a flight has no relative one). With the toggle off, the map stays flat and no DEM tile is requested; if the DEM tiles fail to load, the map stays flat and shows no error banner. Must start with `https://` and contain `{z}`, `{x}` and `{y}` and no other placeholder (not even `{s}`). Empty turns terrain off. With `vector` and a terrain URL, `Content-Security-Policy` also gets the terrain origin in `connect-src` and `img-src`; otherwise the policy is unchanged. Live-editable via the settings API. |
| `threeD` | bool | `true` | Show the "3D" tilt button on the vector maps (Map page, flight path, location maps). `false` keeps them flat: no tilt, no terrain and no DEM tile request. No effect with `renderer: raster`. Live-editable via the settings API. |
| `mapboxToken` | string | `""` | Public Mapbox access token (`pk.…`) for `renderer: mapbox`, from mapbox.com → Access tokens; limit it to this site's URL in your Mapbox account. It is sent to every browser (not stored as a secret), so a secret `sk.…` token is refused. Empty falls back to the raster map. Live-editable via the settings API. |
| `mapboxStyleUrl` | string | `mapbox://styles/mapbox/standard` | Style for `renderer: mapbox`, as `mapbox://styles/USER/ID` (e.g. `mapbox://styles/mapbox/outdoors-v12`, or your own Mapbox Studio style). Mapbox bills per map load beyond its free monthly allowance. Live-editable via the settings API. |
| `attribution` | string | `© OpenStreetMap contributors` | Attribution text displayed on the map. Live-editable via the settings API. |

### Map style presets

The Map group in Settings has a **Map style** picker that fills `tileUrl` and `attribution` in one save. It shows the preset's attribution and usage terms. A `tileUrl` that matches no preset reads as **Custom (free text)**; edit the fields below the picker for your own tile server. Presets do not set `tileUrlDark`: to follow the dark theme, paste a dark preset's URL there (for example CARTO Dark Matter next to CARTO Positron).

| Preset | `tileUrl` | Usage terms |
|---|---|---|
| OpenStreetMap standard (default) | `https://tile.openstreetmap.org/{z}/{x}/{y}.png` | Light use under the [OpenStreetMap tile usage policy](https://operations.osmfoundation.org/policies/tiles/): no bulk downloading, a valid `Referer` (sent by the app), attribution. |
| CARTO Positron (light) | `https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png` | CARTO basemaps are free for non-commercial use with attribution; commercial use needs a CARTO licence. |
| CARTO Voyager | `https://{s}.basemaps.cartocdn.com/rastertiles/voyager/{z}/{x}/{y}.png` | As CARTO Positron. |
| CARTO Dark Matter | `https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png` | As CARTO Positron. |
| OpenTopoMap | `https://{s}.tile.opentopomap.org/{z}/{x}/{y}.png` | CC-BY-SA with attribution; asks for moderate use and has no tiles beyond zoom 17. |

Every preset sends the viewer's IP address and viewport to the provider, as the default does. You are responsible for the provider's terms.

The Location panel shows a read-only flight path with start and end markers for clips with DJI telemetry. It shows flight distance and maximum altitude when available, including when tiles are disabled or unconfigured. On the Map page, a dashed outline identifies individual pins with a flight path. Selecting a pin loads the path and fits the map to it.

## `assetList`

Defaults for the asset list in the web UI; see [asset-list.md](asset-list.md#asset-list-views). A link's `?view=` or `?sections=`, and a browser's own stored view or row height, come first. All three fields are live-editable via the settings API.

| Key | Type | Default | Effect |
|---|---|---|---|
| `defaultView` | string | `table` | `table` or `grid`, for a browser that hasn't chosen a view. |
| `defaultSections` | string | `day` | How the grid view is split: `day`, `month`, `year`, `place`, `camera` or `none`. |
| `defaultRowHeightPx` | int | `180` | The grid view's row height for a browser that hasn't chosen one: 100 to 400 in steps of 20. Any other value in `config.yaml` is moved to the nearest step, with a warning in the log. |

## `faces`

Face recognition on originals; see [people.md](people.md). Off by default, because face fingerprints are biometric data. Detection runs in an `immich-machine-learning` service at `mlUrl`, which receives sampled frames **without authentication**: keep it on a private network. All fields are live-editable via the settings API except `concurrency`, which applies on restart.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Scan originals (not proxies or exports) for faces and tag recognised people. |
| `mlUrl` | string | empty | Immich ML URL, used by faces and smart search: base URL of the machine-learning service, e.g. `http://immich-machine-learning:3003`. Empty idles both workers. |
| `model` | string | `buffalo_l` | Facial-recognition model the service runs (Immich's default). Fingerprints of two models are not comparable: while face data from another model exists, nothing is scanned. To switch, wipe face data (`DELETE /api/v1/faces`) first. |
| `minScorePercent` | int | `70` | Minimum face-detection confidence, 1–99. |
| `autoAssignPercent` | int | `60` | Similarity, 1–99, at or above which a face is tagged with a named person without review. From 45 up to this value it is proposed for review. |
| `frameIntervalSec` | int | `3` | Seconds between sampled video frames. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them. |
| `maxFramesPerClip` | int | `200` | Most frames sampled from one video (1–200 in the settings); longer clips are sampled evenly. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them. |
| `frameMaxPx` | int | `1600` | Longest edge frames are scaled to before detection. A still is scaled to this before it is turned upright, so a very large value costs memory on every photo. |
| `concurrency` | int | `1` | Assets sampled and detected at once. Applies on restart. |

## `smartSearch`

Semantic search over footage; see [smart-search.md](smart-search.md). Off by default. Frames and text queries are encoded by the same `immich-machine-learning` service as faces, at `faces.mlUrl`; the vectors stay on this server. All fields are live-editable via the settings API except `concurrency`, which applies on restart.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Embed sampled frames of masters and exports (proxies are searched through their master) and accept `smart=` on `GET /api/v1/assets`. |
| `model` | string | `ViT-B-32__openai` | CLIP model the service runs (512 dims, MIT licence, English only). `XLM-Roberta-Large-Vit-B-16Plus` understands German, English and many more languages (640 dims, about 2 GB of service RAM); see [smart search languages](smart-search.md#languages). Changing it drops the old vectors from search and re-indexes every asset. |
| `minScorePercent` | int | `18` | Minimum text-to-frame cosine similarity, 1–99 percent, for an asset to match. A good match scores about 20–35. |
| `maxResults` | int | `2000` | Most assets one smart search returns, best first. With another filter set, only the filtered assets are ranked, so the cap applies to them. |
| `frameIntervalSec` | int | `5` | Seconds between sampled video frames. Changing it re-embeds existing videos in the background; their old vectors keep answering searches until then. |
| `maxFramesPerClip` | int | `360` | Ceiling on frames sampled from one video; longer clips are sampled evenly. Changing it re-embeds existing videos in the background. |
| `concurrency` | int | `1` | Assets sampled and encoded at once. Applies on restart. |

## `graph`

Lineage resolution beyond the deterministic tiers. All fields are live-editable via the settings API (they show under Smart search in Settings).

| Key | Type | Default | Effect |
|---|---|---|---|
| `clipLineage.enabled` | bool | `false` | Propose a master for an export that is still `UNLINKED` after Tiers 1–3, by visual similarity of its smart-search CLIP vectors ([smart-search.md](smart-search.md#lineage-proposals)). Needs `smartSearch.enabled`. Proposals are always `NEEDS_REVIEW`, never auto-accepted. |
| `clipLineage.minScore` | int | `90` | Minimum best frame-to-frame cosine similarity, 1–99 percent, for a master to be proposed. |
| `clipLineage.maxCandidates` | int | `5` | Most masters proposed for one export (1–20), best match first. |

## `transcribe`

Spoken-word transcription of video and audio; see [transcription.md](transcription.md). Off by default. `ffmpeg` decodes each file locally and only the extracted mono audio is sent, to an OpenAI-compatible engine at `url` that has no authentication: keep it on a private network (the compose `transcribe` profile). The transcript text stays in this server's database. All fields are live-editable via the settings API except `concurrency`, which applies on restart.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Transcribe videos with an audio stream and standalone audio files, and add their spoken words to `q=`. Off by default. |
| `url` | string | empty | Base URL of an OpenAI-compatible transcription service, e.g. `http://branchdam-whisper:8000`. Empty idles the worker and leaves `GET /api/v1/transcribe/status` reporting not configured. |
| `model` | string | `Systran/faster-whisper-large-v3-turbo` | Engine model. The default is multilingual (German and English) with automatic language detection. Changing it re-transcribes every asset. |
| `language` | string | `auto` | Optional ISO 639-1 hint such as `de` or `en`; `auto` detects each clip's language. |
| `languages` | string[] | empty | Allowed ISO 639-1 codes (e.g. `["de", "en"]`). Empty allows any language. The first entry is the main language used to re-transcribe a clip whose detected language is outside the list. Has no effect when `language` is a fixed code instead of `auto`. Live. |
| `maxDurationMin` | int | `120` | Clips longer than this many minutes are skipped (recorded `SKIPPED`), so a feature-length recording does not occupy the engine for hours. |
| `concurrency` | int | `1` | Assets decoded and transcribed at once. Applies on restart. |
| `speechFilter` | bool | `true` | Ask compatible engines to skip non-speech (`vad_filter=true`). Live. BranchDAM filters returned segments regardless of this setting. [Transcription details](transcription.md#filtering-invented-speech). |
| `wordTimestamps` | bool | `false` | Ask the engine for the time of every word (`timestamp_granularities[]=word`) and store them, readable through `get_transcript` with `words=true` ([transcription.md](transcription.md#word-timestamps)). Live. Turning it on re-transcribes each finished transcript once; an engine without word support is asked once and the transcript stays without words. Turning it off keeps stored words. The same audio is sent as before. |

## `llm`

The opt-in server-side language model; see [llm.md](llm.md). Off by default: nothing is sent unless `enabled` and the feature's own switch (`summaries.enabled`) are both on. One OpenAI-compatible `/v1/chat/completions` endpoint, local first (Ollama, llama.cpp server, vLLM). Every field is live-editable from Settings → LLM & summaries; values here are the defaults underneath those overrides. Settings warns when `baseUrl` is not on a private network.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Allow the server to call the language model. |
| `baseUrl` | string | empty | OpenAI-compatible server, e.g. `http://ollama:11434`; a trailing `/v1` is accepted. http/https, no userinfo, query or fragment. Changing it while `apiKey` is set requires re-entering the key. |
| `model` | string | empty | Chat model name, e.g. `qwen2.5:7b`. Changing it regenerates summaries. |
| `apiKey` | string | empty | Optional bearer token (secret, stored encrypted). Local servers need none. |
| `summaries.enabled` | bool | `false` | Write a generated summary and chapters for each `DONE` transcript. |
| `summaries.concurrency` | int | `1` | Transcripts summarised at once, 1-8; missing or `0` means 1. Raise it only if the server runs several requests in parallel. Read at the start of each pass. |

## `ocr`

On-screen text recognition of slates, signs, screen recordings and title
cards; see [ocr.md](ocr.md). Off by default. Sampled frames are sent to a
PaddleOCR serving engine at `url` that has no authentication: keep it on a
private network (the compose `ocr` profile). The recognised text stays in
this server's database. Every field is live-editable via the settings API,
and a change is picked up by the next worker pass.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `false` | Recognise text in videos and still images, and add it to `q=`. Off by default. |
| `url` | string | empty | Base URL of a PaddleOCR serving endpoint, e.g. `http://branchdam-ocr:8080`. Empty idles the worker and leaves `GET /api/v1/ocr/status` reporting not configured. |
| `minConfidence` | int (%) | `60` | Drop recognised lines below this confidence (1-99). Lowering it re-scans assets that found no text above the previous threshold. |
| `maxFramesPerClip` | int | `20` | Most frames sampled from one video (1-200): the first five seconds densely, then one every thirty seconds. Raising it re-scans skipped clips. |

## `admin`

| Key | Type | Default | Effect |
|---|---|---|---|
| `bootstrapPAT` | string | empty | When non-empty, the first boot mints a one-shot wildcard admin PAT and writes the plaintext to `<dir of database.path>/bootstrap-pat.txt` (mode 0600); later boots refuse to mint while that file exists. Empty disables bootstrap. An unresolved `${VAR}` is treated as empty. See [`admin-pats.md`](admin-pats.md). |

## Environment variables and CLI flags

| Name | Effect |
|---|---|
| `BRANCHDAM_CONFIG` | Default for the `-config` flag (`config.yaml` if unset). |
| `BRANCHDAM_DEBUG` | Non-empty enables debug logging (same as `-debug`). |
| `BRANCHDAM_SECRET_KEY` | Base64-encoded 32-byte key for sealing secret settings and signing session cookies; required for `auth.mode` `local`/`both`. |
| `ADMIN_BOOTSTRAP_PAT` | Any non-empty value mints the one-time admin bootstrap token at startup; `main` reads it (`auth.BootstrapMintsPAT`, in `wireAuth`) when `admin.bootstrapPAT` is empty. See [`admin-pats.md`](admin-pats.md#bootstrap-mechanism). |

`-healthcheck` probes the local `/readyz` and exits (used by the container `HEALTHCHECK`).
Any other `${VAR}` is whatever your `config.yaml` references (e.g. `IMMICH_API_URL`).

## `trash`

| Key | Type | Default | Effect |
|---|---|---|---|
| `retentionDays` | int | `30` | Number of days deleted files are safely preserved under `.trash/` in their storage location before permanent background prune. Counted from when the asset was trashed, as recorded in the database (`node_trash_times`); only a `.trash/` file that no trashed asset owns is aged by its mtime. `0` disables automated unlinking. Only writable locations are purged; a `readOnly` location is never touched. A Tier-3 master is trashed logically only (its file never moves to `.trash/`), so retention never deletes it; delete it from the trash view (**Delete permanently** / **Empty trash**, `POST /api/v1/trash/purge`), which only its uploader or an admin may do. After each pass, trashed assets whose files are gone are marked permanently deleted and drop out of the trash view. Editable live via web UI settings. |
| `removeFromDevicesDefault` | bool | `false` | What a server trash does about the copies on paired devices when the request leaves `removeFromDevices` out (`POST /api/v1/assets/{id}/trash`, the MCP `trash_asset` tool). `true` queues a removal for every active pairing that created the node or holds an alias for it; the device fetches them with `GET /api/v1/agent/removals` ([agent API](agent-api.md#106-removals-get-apiv1agentremovals-post-apiv1agentremovalsack)). A restore on the server cancels removals not yet carried out. `DELETE /api/v1/assets/{id}` always follows this default. Editable live via web UI settings. |

## `retire`

What the review list does about a new reject and a newly used clip ([curation](curation.md) 6). It acts only while
publishing is on. Both are editable live in the settings UI, under "Trash & Retention".

| Key | Type | Default | Effect |
|---|---|---|---|
| `onReject` | string | `review` | `ignore`: the file is hidden in Immich and not listed. `review`: it is also listed. `trash`: a newly listed file is moved to the trash, with its companions and exports. Archive bytes stay, and the normal trash rules apply to other locations. A file that is picked, rated, pinned, manually published or used in a film, or whose trash would take such a file or one already listed, is listed for review instead. `trash.removeFromDevicesDefault` applies. **Security:** this needs no admin. Anyone who can set a file's fields, or a paired device whose catalog marks a reject, can then trash it and, with `trash.removeFromDevicesDefault`, queue its removal from devices. |
| `onUsedInFinal` | string | `review` | `ignore`: not listed. `review`: listed, and stays in Immich until someone decides. `hide_and_review`: hidden at once and listed; "keep" makes it visible again. |

A change applies to newly listed files. Setting `ignore` withdraws the open entries of that trigger. Switching to `trash`
never trashes a file that was listed before, including one withdrawn by `ignore`, or one restored from the trash, until
its reject flag is cleared. A reject from any source counts, including one a paired device sends in a catalog snapshot, so with `trash` a device's
reject trashes the file. Rejects that were never listed (made while the value was `ignore`, or before publishing was
turned on) count as new and are trashed, so clear any you want to keep before switching. An unknown value in
`config.yaml` behaves like `review`.

## `immich`

Configures the automatic upload export (used until publishing is turned on, [curation](curation.md) 9), the
external-library scan-trigger client (`internal/immich`), and its sync worker (`internal/sync`). The API URL and library ID enable the worker; the export path and optional
library path prefix control how imported people are matched to branchDAM assets.

All Immich fields are `applyMode: "live"` in the settings registry. A
`PUT /api/v1/settings` changing the scan-trigger configuration runs synchronously inside `internal/sync.Supervisor`'s
`Reload` (registered via `settingsStore.Subscribe` in `cmd/branchdam/ingest.go`), which stops the
currently running worker, waits for it to fully exit, and starts a replacement built from the new
client config — or leaves it stopped, per the off-switch rules below. `Reload` no-ops when a
settings write changes only `autoExport` or an unrelated field (e.g. `logLevel`), so those writes don't bounce the
worker. No restart of the branchDAM process itself is needed for an Immich change to take effect.

| Key | Type | Default | Effect |
|---|---|---|---|
| `apiUrl` | string | — | **Empty, or containing an unresolved `${VAR}`, disables the sync worker entirely** (`internal/sync.Supervisor`). This is a deliberate off-switch, not a misconfiguration — no Immich instance is required to run branchDAM. |
| `apiKey` | string | — | Immich API key. Publishing also needs its `asset.read` and `asset.copy` permissions, to keep albums when an edit replaces an original ([curation](curation.md) 4.5). An unresolved `${VAR}` here is a fatal load error only when `apiUrl` is set; with no `apiUrl` it is ignored. |
| `libraryId` | string | — | Immich external-library ID to trigger scans against. **Also disables the worker if empty or unresolved** — an empty library ID would otherwise call `POST /api/libraries//scan` and 404 forever, retrying until the per-row retry bound trips and the row is stuck `PUSH_FAILED` with no recovery short of a config fix. branchDAM refuses to start the worker rather than run one that can only fail. |
| `exportPath` | string | `/storage/exports/immich` | Container path where Immich's external-library mount indexes; the worker enqueues live nodes under this path. Once publishing is on, published copies are written here, so it must be inside a writable `TIER2_EXPORTS` location. |
| `libraryPathPrefix` | string | empty | Absolute external-library mount path as seen by Immich. Empty uses `exportPath`. People imports replace this prefix with `exportPath` to find branchDAM nodes; relative prefixes are rejected by settings and disable the worker at startup. |
| `autoExport` | bool | `true` | Automatically export eligible new uploads into the `immich/` subdirectory of a writable Tier 2 exports location. Set to `false` to skip automatic exports on subsequent uploads. Used only until publishing is turned on: after that uploads export nothing themselves, a manual choice or a publish rule decides ([curation](curation.md) 3), and the setting is read-only. |

When a hardlink fails and branchDAM falls back to copying the file, it logs a warning with the
configured exports root. A byte copy uses additional disk space, for example when the archive and
exports location are on different filesystems.

## `pathRewrites`

Configures the operator-declared host-path → container-path prefix rewrites that Tier-1
project-file parsers (`.dam.json`, `.drp`, `.fcpxml`, `.edl`) need to resolve the paths those files
reference (an editing workstation's `D:\Footage\...` or `/Volumes/Video/...`, not the container's
`/storage/projects/...`). Full resolution strategy, ambiguity policy, and worked examples:
[`integrations.md#2-nle-timelines--path-rewrites`](integrations.md#2-nle-timelines--path-rewrites).
Without at least one matching rule, project-file references fall through to previous-path history matching and then basename-only fallback matching.
Commented out by default in `config.example.yaml` (and omitted entirely from `config.dev.yaml`) — uncomment and adapt for your workstations.

```yaml
pathRewrites:
  - from: "D:\\Footage\\"
    to: "/storage/projects/Footage/"
  - from: "/Volumes/Video/Projects/"
    to: "/storage/projects/Video/"
```

`pathRewrites` can also be configured and updated live via the Settings UI / Settings API (`PUT /api/v1/settings`), taking effect immediately for all subsequent project file parses without requiring a server restart. Reverting the UI override restores the base rules from `config.yaml`.

## `cameraClockOffsets`

An offset corrects a camera clock by a constant number of seconds, bounded to ±7 days.
The catalogue adds it to the recorded capture time after resolving the time zone.
Use the camera serial as the key. For assets without a serial, use the camera model, either the name the asset is
stored under or the model its file reported (see `cameraNames`). A key that is the file's own model keeps matching
when the camera is renamed, so a rename never moves a capture time.

```yaml
cameraClockOffsets:
  - camera: "SN-123456"
    offsetSeconds: 7200
  - camera: "Sony A7IV"
    offsetSeconds: -3600
```

Edit offsets in Settings or run `PUT /api/v1/settings`. The update applies live.
Existing assets for the affected cameras update in batches, and reverting the override
restores the list from `config.yaml`. The asset detail shows the corrected and recorded
times when they differ.

From an asset's **Capture time** section, an admin can choose **Set offset from a reference**.
Select the same moment in a clip from a different camera, or enter the true UTC time of
the selected frame. The server uses the reference clip's corrected time when available,
rounds the result to the nearest second, and saves an audited settings override.

## `cameraNames`

One camera can report different model names in different files: DJI stills carry an internal code
(`PP-101`) while its videos carry a product name (`OsmoPocket3`). `media_nodes.camera_model` stores one
name per camera, taken from this table of built-in defaults plus your entries
(`internal/cameramodel`, docs/schema.md "Camera names").

Built-in defaults, for make `DJI` (case-insensitive): `PP-101` and `OsmoPocket3` become `Osmo Pocket 3`,
`AC003` and `OsmoAction4` become `Osmo Action 4`, `Mini4 Pro` becomes `Mini 4 Pro`, `NEO2` becomes `Neo 2`.

```yaml
cameraNames:
  - camera: "OsmoPocket3"   # the model a file reports, exact after trimming, any make
    name: "Pocket 3"
  - camera: "AC003"         # a name equal to its camera switches the default off
    name: "AC003"
```

An entry overrides a default for the same raw model. A model with no entry maps to itself. `camera` and `name`
must be non-empty, at most 128 characters, free of control characters and `/`; each `camera` appears once, and a
`name` may not be another entry's `camera` (no chains). A bad list is refused with the entry's index.

`cameraNames` is `applyMode: "live"` and `editable: true`, edited in Settings under **Metadata → Camera names** (one row per raw model, with a per-row Reset; giving two rows the same name merges them). A save queues the
re-apply of existing assets in the same transaction, and the camera-name worker (`internal/cameranames`,
docs/operations.md) renames them in batches. Removing an entry restores the name its default or the file gives,
because the file's own model is kept as `internal:camera_model_raw`. `GET /api/v1/cameras` lists the distinct
models with their name, source (`default`, `user` or `none`) and asset count. The naming template's
`{camera_model}` renders the stored name; folders already made with another name are not moved, and a repath
preview proposes it only on request.

## `cameraTimezones`

The IANA time zone a camera's clock shows, for capture times that carry no zone. Keyed by
`media_nodes.camera_serial`, falling back to `media_nodes.camera_model` (the serial is tried first).
A configured model matches a node by the name it is stored under or by the model its file reported
(`internal:camera_model_raw`, see `cameraNames`), so `PP-101` and `Osmo Pocket 3` both match a still stored as
`Osmo Pocket 3`. A zone keyed by a stored name follows that name: after renaming the camera, re-key it, or key it by the
file's own model, which a rename never changes.
Names are validated against the IANA database (`Local` is refused). Editable in Settings.

```yaml
cameraTimezones:
  - camera: "Canon EOS 600D"
    timezone: "Europe/Berlin"
```

`cameraTimezones` is `applyMode: "live"` and `editable: true`; it applies to files indexed from then
on, and to existing ones when the backfill below runs. Reverting the override restores the list from
`config.yaml`.

### Capture-time zones

A capture time with no zone (`internal:capture_time_source = exif_local`, e.g. a Canon EOS 600D clip
with `EXIF:DateTimeOriginal` and no `OffsetTimeOriginal`) is the camera's wall clock. It is read in
the first zone this order yields, and `media_nodes.captured_at_unix` stores the resulting instant:

1. **The zone at the node's own GPS position**: its own EXIF position, or for a DJI MP4/MOV the first
   fix of its own `.srt` sidecar (same directory and stem, read through `storage.Guard`; DJI Neo 2
   clips carry no GPS in the MP4). An inherited or suggested location is never used: it is derived
   from capture times and edges, so it would be circular. A `0, 0` position (what many cameras
   write when GPS never locked) counts as no position, in the EXIF tags and the `.srt` alike. The zone comes from an embedded,
   offline timezone-boundary dataset (`internal/tz`), including the `Etc/GMT±N` zones over open water.
2. **`cameraTimezones`** for the camera (serial, then model).
3. **Geotagged neighbours.** Live files with a first-hand point (location source `exif`, `dji_srt` or `user`)
   and a trustworthy capture instant (not itself resolved from `default` or `neighbours`, and not a client,
   filename or upload time) are rendered as wall-clock time in the zone at their own point. Those within 6
   hours of this file's wall-clock time are its neighbours. When one uploader shot both the file and some
   neighbours, only that uploader's neighbours count. The zone applies only with at least 2 neighbours that
   all share one UTC offset at their instant; its name is the closest neighbour's in wall-clock time.
   Otherwise this step is skipped. Two offsetless files never confirm each other's zone.
4. **`metadata.defaultTimezone`**, UTC when empty.

The zone and the step that chose it are recorded as `node_metadata` rows (`source = internal`):
`internal:capture_tz` (IANA name, `UTC` included) and `internal:capture_tz_source` (`gps`, `camera`,
`neighbours` or `default`). `capture_time_source` stays `exif_local`. A time read from an upload's file name (`capture_time_source = filename`; no offset either) is resolved through the GPS, camera and default steps (geotagged neighbours are not consulted) and records `capture_tz` the same way, but keeps its `filename` source. Times that carry an offset, `quicktime_utc` and
the other sources are never touched.

A scan applies the order to every file it probes. When a file fell back to `default` at ingest because its
geotagged neighbours had not arrived yet, the background geotag worker (gated by `metadata.autoLocation`,
running on its 2-minute interval and on kicks) automatically re-checks `exif_local` `default`-zone nodes
against trustworthy first-hand geotagged neighbours. When neighbours settle a node's zone, its capture
instant updates, any pending location proposal for it or using it as a basis expires, edge re-resolution
runs for the moved path, and the location-suggestion pass immediately revisits it under the corrected
instant. For other files indexed earlier (for example, nodes with no `capture_tz` row yet or after a
`cameraTimezones` or `defaultTimezone` change), **Settings → Cameras & time →
Capture-time zone backfill** (`POST /api/v1/metadata/capture-timezone/backfill`, admin only) starts a one-off job of
kind `CAPTURE_TZ_BACKFILL`, listed under Ingest Jobs. It pages through the `exif_local` nodes in small
writer transactions (50 rows at most, no file I/O inside; a row a scan changed in between is
skipped), recovers the wall time through the zone already recorded so running it twice never shifts a
time twice, and re-runs edge resolution for the nodes whose time moved. A node placed by its own GPS
whose position is unreadable on a later run (its `.srt` sidecar gone, the file offline) keeps its
recorded zone instead of falling back to the camera or default zone. Re-resolution goes through the
same engine as a scan: with `metadata.autoInherit` on, a newly linked child can have its identity tags
written in place, exactly as after a scan. A human-confirmed or rejected edge still outranks any automated one;
because edges are never deleted, an automatic edge that no longer fits the new time stays until a
person rejects it. Its jobs-list counters are the nodes examined and the nodes whose time moved; a
batch that fails ends the job `FAILED` rather than counting per-file failures. Only one backfill
runs at a time (`409` otherwise). Starting it is audited as
`metadata.capture_tz_backfill_run`. The zone dataset's licence (ODbL 1.0) is in the README.

Clock offsets are a separate concern and are not applied to the stored time.

**Local capture offset.** Separately from the instant, each asset records the UTC offset of the local
time where it was shot (`media_nodes.capture_utc_offset_min`, the API's `captureUtcOffsetMin`). The
order is: the zone at the asset's own GPS position, then the zone recorded here for an `exif_local`
time (the unconfigured `UTC` default is skipped), then the offset the file states itself, which is
ignored when a `cameraClockOffsets` entry applies to the camera, then agreeing geotagged neighbours
within 6 hours. Day, month and year groups use it, and the viewer's `tzOffsetMin` only for assets
without one. A background pass fills existing assets after an upgrade, and again after a location, a
clock offset or the zone backfill changes what it reads; see
[schema.md](schema.md#local-capture-offset).

## `storageLocations`

One entry per mounted storage tier. `tier` must be one of `TIER0_LOCAL_STAGING`,
`TIER1_LOCAL_SCRATCH`, `TIER2_EXPORTS`, `TIER3_MASTER_ARCHIVE`, `PROJECTS`. Applied idempotently on
every startup (`seedStorageLocations`, keyed on `rootPath`'s `UNIQUE` constraint) — no separate
migration step needed when a mount is added, changed, or removed from config.

A `TIER0_LOCAL_STAGING` location serves as the server-side registration namespace for
`branchdam-agent`'s offline ingest queue drain (`EVENT_NODE_CREATED` posted as soon as a file lands
on a workstation, before its bytes reach the Tier-3 archive). Configured with `virtual: true` (or defaulting to virtual for Tier 0), it needs no real media bytes or host directory on the server host — `storage.Guard` resolves virtual locations lexically and skips `EvalSymlinks` and filesystem `statfs` checks.
Per-machine subtree paths (`/storage/staging/<agentId>/...`) should be used to prevent path
collisions across multiple workstations. Virtual locations are never watched or swept, and `TIER0_LOCAL_STAGING` nodes never get a generated thumbnail (`ListPendingThumbnails`
excludes this tier by design, #231) — the node rebases to Tier 3 shortly after, so generation work
is skipped until the final synced master arrives. This is a permanent property of the tier, not a
bug to work around.

| Key | Type | Default | Effect |
|---|---|---|---|
| `name` | string | — | Display name only (non-unique; `rootPath` is the unique mount key, so `rootPath` can be freely edited under an unchanged `name`). |
| `rootPath` | string | — | **Container path**, not host path — must match the right-hand side of the corresponding compose volume mount (or virtual namespace path). See [`deploy.md`](deploy.md)'s tier table. |
| `tier` | string | — | See above. |
| `virtual` | bool | `false` (auto `true` for `TIER0_LOCAL_STAGING`) | Marks the location as a virtual metadata-only namespace. Skips symlink canonicalization and disk presence checks; write attempts via `Guard` are always refused. No container/host volume mount is required. |
| `readOnly` | bool | `false` | Enforced by `storage.Guard.CheckWrite`, which refuses any write against a read-only location before any syscall. Tier 3 is writable by default for server-governed ingest; `readOnly: true` and `:ro` mount are opt-in for archive-only deployments. |
| `prunable` | bool | `false` | Opts this location into TTL cache pruning eligibility (`POST /api/v1/prune`). The schema itself restricts this to `TIER1_LOCAL_SCRATCH` — setting it elsewhere is a config error caught at startup. |
| `cacheTtlHours` | int | `0` (never eligible) | Age by `mtime_unix` (not scan recency) past which an `ACTIVE` node here becomes prunable, **provided it also has a verified (server-computed) `full_hash` on a live Tier-3 ancestor** — `prunable: true` alone never makes anything eligible. **Setting this on a non-prunable location is a fatal startup error** (`validatePruneConfig`), not a silent no-op, except on the `inbox` location, where the config value is ignored (a settings-API override is still refused with `422`); a negative value is also rejected outright, since `handlePrune` would otherwise treat it identically to zero and the mistake would never surface. |
| `watch` | bool | `false` | Opts into continuous fsnotify watching. Use it for local disks only: fsnotify does not fire reliably over SMB/NFS, so use `sweep` for network shares. **Never honored on Tier 3 or virtual locations** regardless of this flag — the master archive and virtual namespaces are never watched. |
| `sweep` | bool | `false` | Opts into a low-priority differential mtime sweep — the polling adjunct for SMB/NFS shares where `watch` doesn't fire. **Never honored on Tier 3 or virtual locations** — the master archive and virtual namespaces are never swept (a manual scan already covers the MISSING-detection case); an archive has [`sweepEdits`](#edits-saved-straight-into-the-archive) instead. |
| `sweepIntervalSecs` | int | `600` (10 min) | Interval between sweep passes. Zero or negative both fall back to the default rather than busy-looping — but a negative value isn't a meaningful setting, just a value that happens to be handled safely. |
| `sweepEdits` | bool | `false` | On a Tier-3 location, looks for [edits saved straight into the archive](#edits-saved-straight-into-the-archive) every `sweepIntervalSecs`. Ignored on any other tier and on virtual locations. |
| `inbox` | bool | `false` | Makes this location the [inbox](#the-inbox) for finished exports. |
| `maxConcurrentReads` | int | `0` (unlimited) | Caps how many hash-stage reads (open + `fast_hash` + optional `full_hash`) this location may have in flight at once. The limit is acquired by the scan producer before a file is submitted to the hash pool, so a deep queue for one slow NAS cannot occupy every hash worker while a fast local SSD waits behind it. `0` means unlimited; a negative value is a fatal startup config error. Probes are bounded separately by `ingest.probeWorkers`. |
| `writeSidecars` | string | `off` | Opt-in sidecar write-back: `off`, `create` or `merge` (anything else is a fatal startup config error). A few seconds after a person edits a rating, label, title, caption, creator, copyright or tag, branchDAM writes those values to `<file name>.xmp` next to the original (`IMG_1.CR2.xmp`) so Lightroom, Resolve and darktable pick them up. `create` writes where no sidecar exists and keeps refreshing the sidecars branchDAM wrote itself (never one another tool wrote or changed); `merge` also updates the branchDAM-owned properties of a sidecar another tool wrote and keeps every other property. Goes through `storage.Guard`, so a `readOnly` or virtual location never writes; the original file, RAW included, is never touched. The value here is the default; the Storage Health page can override it per location (a `storageLocation.<rootPath>.writeSidecars` app setting), and unlike the other overridable location fields an override applies **live** — the next write-back uses the new mode, no restart. See [`operations.md`](operations.md) "Writing sidecars beside the originals". |

Setting both `watch` and `sweep` on the same location is logged as a WARN at startup — wasteful
(both mechanisms will independently notice the same change) but not corrupting, since the writer
DB connection is single-connection and serializes both Commits.

### Edits saved straight into the archive

The archive is never watched or swept, so a new export or a changed `.xmp` sidecar saved onto it over the network
goes unnoticed until a manual scan. `sweepEdits: true` on a Tier-3 location looks for them every
`sweepIntervalSecs` ([curation.md](curation.md) 5.3):

```yaml
- name: archive
  rootPath: /storage/archive
  tier: TIER3_MASTER_ARCHIVE
  sweepEdits: true
  sweepIntervalSecs: 600
```

- Only names, sizes and mtimes are listed; unchanged files are not opened. A new or changed file is taken once its
  size and mtime are the same in two passes, so it is picked up after one to two intervals (and one more after a
  restart).
- A new or changed `.xmp` re-reads the metadata (rating, pick, label, keywords) of the files it belongs to. A
  sidecar branchDAM wrote itself and nobody changed since is ignored. With `writeSidecars: merge`, one merged into
  another tool's sidecar is read again, since it can carry that tool's edit.
- A new photo or video is indexed. With exactly one possible original, found as for the [inbox](#the-inbox), it
  also gets a `DERIVED_FROM` edge and counts as an edit of its own under its file name. It is not renamed, moved
  or written to, even with `metadata.autoInherit` on. A RAW, the camera JPEG beside a RAW, a proxy, and a video with a
  `.dam.json` manifest are never treated as edits.
  When both are new with stems of equal length (`IMG_1.tif`, `IMG_1.jpg`), the one with the older mtime is taken
  as the original. A file whose stem equals a non-RAW original's, with an mtime in the same second, is not treated
  as its edit on the name alone, even when the two arrive in different passes: nothing says which came first.
- A changed photo or video that is already indexed is left to a manual scan, and so are other file types.
- Nothing is ever marked `MISSING`, so an unmounted or empty share changes nothing.

A pass that finds something shows as an `INCREMENTAL` scan job; a differential scan started by hand while it runs
is refused. `sweepEdits` is set in `config.yaml` only, and takes effect after a restart.

### The inbox

`inbox: true` marks the folder that finished edits and renders are dropped into ([curation.md](curation.md) 5.1),
usually a network share the editor exports into. Startup fails unless at most one location sets it, that location
is writable (not `readOnly`, not virtual), its tier is `TIER1_LOCAL_SCRATCH`, and its `rootPath` does not
overlap another location's.

The inbox is never scanned, watched, swept or pruned, whatever `watch`, `sweep`, `prunable` and `cacheTtlHours`
say, and its files never become assets there. The server polls it every 10 seconds, because file events are
unreliable on network mounts. Only the folder's top level is read: folders, symlinks, hidden files and temporary
names (`~`, `.tmp`, `.part`) are skipped. A file is taken once its size and mtime are unchanged across two polls.

- A file the archive already holds is removed from the inbox. The server first reads the archived copy to prove
  it; without that proof the inbox file is kept and held.
- A photo or video with exactly one possible original is filed beside it as `<original stem>_edit_N<ext>`
  ([curation.md](curation.md) 5.3). The original is found by the file's XMP document ids, else by name, capture
  time and camera model. branchDAM writes `xmpMM:DerivedFrom` and `xmpMM:OriginalDocumentID` into the filed
  copy, so a format ExifTool cannot write (MKV, for example) fails to file.
- Every other file is held until a person decides.

A missing or unreachable folder changes no row. A folder that was emptied while the server was down keeps its
old rows until a file is in it again, because it looks the same as a share that did not mount.

Admins decide on held files on the **Inbox** page of the web app. The same is available over the API: they list the files with `GET /api/v1/inbox`, and use `POST /api/v1/inbox/{id}/dismiss` or `.../retry`.
`POST /api/v1/inbox/{id}/file` with `{"as": "edit", "originalId": 123}` files a held photo or video as an edit of
the asset picked.

An SMB share, mounted on the host and passed into the container:

```
# /etc/fstab on the Docker host
//nas.lan/exports-inbox /mnt/inbox cifs credentials=/etc/smb-inbox.cred,uid=1000,gid=1000,_netdev 0 0
```

```yaml
# compose.yaml, under the branchdam service
volumes:
  - /mnt/inbox:/storage/inbox

# config.yaml
storageLocations:
  - name: inbox
    rootPath: /storage/inbox
    tier: TIER1_LOCAL_SCRATCH
    inbox: true
```

Mount the share before the container starts: a folder that is missing at startup is not polled until a restart.

## `thumbnails`

Configures the JPEG thumbnail cache (`internal/thumbs`). The cache directory lives on the app's
own `/data` volume, not inside any `storageLocations` tier, and deliberately does not route
through `storage.Guard` — see `internal/thumbs`' package doc.

| Key | Type | Default | Effect |
|---|---|---|---|
| `enabled` | bool | `true` | Turns the background thumbnail worker on or off. Reads of a JPEG already on disk still work either way; disabling just stops new/invalidated thumbnails from ever leaving `PENDING`. |
| `cacheDir` | string | `/data/thumbs` | Root directory thumbnails are written under, sharded `<uuid[0:2]>/<uuid[2:4]>/<uuid>.jpg`. Must be absolute, same constraint as `database.path`. Already covered by the `branchdam-data` volume mount — no separate compose change needed. |
| `maxEdgePx` | int | `0` (auto: `thumbs.DefaultMaxEdgePx`, 512px) | Longest-edge target in pixels a thumbnail is scaled to; never upscaled. The settings UI accepts `0` or 256-2048. See "Thumbnail size" below. |
| `workers` | int | `0` (auto: `min(4, NumCPU)`) | Goroutine count the worker fans a batch out across for `Generate`/encode, which is CPU/exiftool-subprocess-bound. Mirrors `workers.hashWorkers`' "0 = auto" convention. Each node's DB write still serializes through the single-connection writer pool regardless of this value. |
| `intervalSecs` | int | `0` (auto: `thumbs.DefaultInterval`, 5s) | Polling interval between batches when the pending-thumbnail queue is empty, mirroring `storageLocations[].sweepIntervalSecs`. |
| `previewClips` | bool | `true` | Generates preview clips for videos without a proxy (see "Preview clips"). Needs `enabled` too. Restart to apply. |
| `previewClipWorkers` | int | `1` | Videos transcoded at once, 1-4. Restart to apply. |

### Preview clips

A video with no live, accepted proxy gets a preview clip: H.264 (yuv420p) without audio, at most
640 px on the long edge after rotation, about 600 kbit/s, 6 seconds from 10 % into the video (the
whole video when shorter). The asset list's peek plays it instead of the original. Companion files
(`.lrf`), videos that are themselves proxies, trashed and missing videos, and videos on virtual or
`TIER0_LOCAL_STAGING` locations get none. A video that later gains a proxy keeps its clip, unused.

- **Disk:** about 0.5 MB per video, under `cacheDir/clips/`.
- **CPU:** each clip is a software H.264 encode that also has to decode the source; 4K HEVC can
  take tens of seconds of CPU. The first run after an upgrade processes the whole library. It
  runs one video at a time by default, hands out no new video while a scan runs, and kills an
  `ffmpeg` that runs longer than 5 minutes.

`preview_clip_state` is `NONE`, `PENDING`, `READY`, `UNSUPPORTED` (no `ffmpeg`, no video stream,
or camera raw video `ffmpeg` cannot decode) or `FAILED` (five attempts failed). `UNSUPPORTED` and
`FAILED` are retried after a restart once the clip version or the availability of `ffmpeg` or
`ffprobe` differs, or through **Settings → Processing & performance → Retry failed thumbnails**. The
[Processing page](operations.md#processing) lists `FAILED` clips and retries them one at a time or
together. Settings shows the counts for thumbnails and clips.

### Video segments

`GET /api/v1/assets/{id}/segment?fromMs=&toMs=&quality=` returns a range of a video as a playable
MP4, for a client that has no access to the files themselves. `GET /api/v1/assets/{id}/stream`
serves the whole original and `GET /api/v1/assets/{id}/preview-clip` the fixed preview clip above.

- **Range:** `fromMs` and `toMs` are whole milliseconds, required, with `toMs` greater than
  `fromMs`, at most 120 seconds apart. Times past the end of the video are clamped to it. The
  first frame is the first one at or after `fromMs`, the same frame the `get_frame` MCP tool
  returns for that time.
- **`quality`:** `preview` (default) is at most 1280 px on the long edge at about 3 Mbit/s; `high`
  is at most 3840 px and visually lossless (CRF 16). Neither upscales.
- **Output:** H.264 (yuv420p) at the source's frame rate, with stereo AAC when the source has
  audio, rotated upright, without the source's metadata. Log and HDR footage gets the same
  display transform as its thumbnail.
- **Access:** any signed-in user, as for `/stream`, or a personal access token with `mcp:read`
  ([mcp.md](mcp.md#0a-mcp-pat-scopes)).
- **Errors:** 400 for bad parameters or a range that starts after the end, 404 for an asset
  `/stream` does not serve, 422 for an asset that is not a video, 501 without `ffmpeg` and
  `ffprobe`, 503 while the server shuts down or without a cache directory, 504 when the time
  limit is reached.
- **Cost:** every request is a new software encode, also a repeated or `Range` one; nothing is
  kept on the server, so the client should store the file. The server encodes at most two
  segments at once and further requests wait. Waiting and encoding together may take up to 5
  minutes, during which no byte is sent, so **a reverse proxy's read timeout must be longer than 5
  minutes** for this route. `http.writeTimeoutSecs` does not apply to it. The file is written under
  `cacheDir/segments/` while the request runs.

### Display LUTs

Log footage (today only the `dlog_m` colour profile) gets a display LUT, an Adobe `.cube` 3D LUT
of at most 4 MB, in its thumbnails and preview clips. An admin uploads LUTs through
`PUT /api/v1/settings/luts/{profile}` and removes them with `DELETE`; `GET /api/v1/settings/luts`
lists them. LUTs are stored under `<dataDir>/luts`.

A profile has one **default** LUT, `<profile>.cube`, and optionally one LUT per **camera**, because
camera makers publish a different LUT for each camera. Pass `?camera=<name>` to `PUT` or `DELETE`
for a camera's LUT (non-empty, at most 128 characters, no control characters); without it the
default is meant. A node is generated with, in this order:

1. the LUT for its camera, if there is one,
2. else the profile's default LUT,
3. else no LUT (the built-in transform).

LUTs are keyed by the camera's **display name**, the `media_nodes.camera_model` value that
[`cameraNames`](#cameranames) produces. Renaming a camera there detaches its LUT: upload it again
under the new name, and remove the old one (it stays listed, with a count of 0, until you do). A camera
LUT is stored as `<dataDir>/luts/<profile>/<sha-256 of the name>.cube`, so no name can address a
path outside that directory; the camera name and the uploaded file name are kept in two `#` comment
lines at the top of the file.

Changing a LUT regenerates only the thumbnails and clips it changes: a camera's LUT requeues the
nodes of that profile and camera; the default requeues the nodes of that profile whose camera has
no LUT of its own. `GET` returns, besides the LUTs (`camera` empty for a default), a `footage`
list per profile with the cameras that have live footage in it (`camera`, `count`, `configured`).

### Thumbnail size

After a restart with a different `maxEdgePx`, the worker regenerates the existing `READY`
thumbnails in the background, after any `PENDING` ones. Each old JPEG is served until its
replacement is written. Thumbnail URLs include the regeneration stamp, so they pick up the
new one; the browser keeps a response only while that stamp names the current thumbnail, and
revalidates every other request. A thumbnail whose regeneration fails (for example, its source is unreachable) keeps the old
JPEG and is retried after 30 seconds, 1, 2 and 4 minutes. After the fifth failure it is left as
it is until the size or the generation rules change again. A file with nothing decodable in it is
not retried.

1024 keeps large tiles sharp on high-density screens, at roughly 3-4x the disk space of the
default 512 under `cacheDir`. Going back to a smaller size regenerates again. See
[Asset list views](asset-list.md#thumbnail-size) for the row height the default 512 stays sharp at.

`thumb_state` is `PENDING` while a thumbnail is queued or waiting for its retry deadline,
`READY` when the cached JPEG exists (a regeneration retry keeps the row `READY` while
`thumb_next_attempt_unix` holds its deadline), `UNSUPPORTED` when generation finds no usable decoder,
embedded preview or video poster, and `FAILED` when generation uses up its attempt budget.
The default five attempts include the initial attempt and four retries, delayed by
30 seconds, 1 minute, 2 minutes and 4 minutes.

On startup the worker requeues `FAILED` and `UNSUPPORTED` thumbnails if their recorded
decoder capability version or availability of `ffmpeg` or `exiftool` differs from the current
installation. Admins can also reset both states through **Settings → Processing & performance →
Retry failed thumbnails**, which queues failed and unsupported preview clips again as well. The action reports
thumbnails eligible for the worker. Other reset rows wait until
they become active or hidden in a server-readable storage tier.

`GET /api/v1/assets/{id}/thumbnail` 404s unless `thumb_state = READY`.

Video files always get their thumbnail from `probe.Prober.ExtractVideoPoster` (a single
representative frame via `ffmpeg -ss ... -frames:v 1`, trying a one-second-in seek first and the
very first frame as a guaranteed-to-exist fallback); the direct-decode and exiftool embedded-preview
paths in `Cache.Generate` are stills-only.
This is why the runtime image ships `ffmpeg` alongside `ffprobe` as of #224 — see the Dockerfile's
ffprobe/ffmpeg stage comment and docs/operations.md's Docker image size note for the size
tradeoff that decision carries (an extra static binary, on the same order as `ffprobe` itself),
and why video thumbnails weren't bundled into the original thumbnail-cache work.
