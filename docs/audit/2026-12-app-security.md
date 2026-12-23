# Security audit: app (server + SPA)

**Scope.** This audit covers authentication, authorisation and input handling in the Go server (`cmd/`, `internal/`) and the React SPA (`web/`) at `591b2b20` (release 0.42.0). The code-health topic has its own report, [2026-12-app-code-health](2026-12-app-code-health.md). branchdam-agent and branchdam-mobile are out of scope, apart from the server side of their contract.

**Status.** The hardening findings below were fixed directly, each in its own PR, by the owner's decision. The two remaining findings, a local-mode access bug and an error-text leak, are filed as Task Master issues. All of them are sub-issues of, or linked from, the audit epic #1554.

---

## How the audit was run

| Layer | Method |
|---|---|
| Authentication and authorisation | Mapped every route in `internal/httpapi` to its auth chain (`BrowserChain`, `AgentChain`, PAT, OAuth MCP bearer, local session) and to the role or scope it requires. Compared the REST and MCP surfaces for the same operation. Overlaid each `auth.mode` (`forward`, `local`, `both`) on the real mux with an `httptest` probe, anonymously and with each principal kind. |
| Input handling | Traced every file-derived byte stream (probe, embedded previews, exiftool output, thumbnails, preview clips) and every device-supplied path (`/agent/*`, the event drainer, tus uploads, the stream route) to where it is decoded, stored or opened. Ran crafted files and paths against the real entry points and measured memory. |
| Supply chain | Ran `govulncheck` and `npm audit`. |

Parallel sub-audits produced the raw findings. Each one was re-checked against the source before it was recorded; the P1 findings were confirmed by hand.

### What the code already does well

These were checked and left alone. Changing them would be a regression.

- **Header isolation.** Only `auth.BrowserChain` reads `X-Authentik-*` headers (`TestNoDirectAuthentikHeaderReads`), and agent routes always strip them. In `both` mode the headers are honoured only from the trusted-proxy list.
- **Agent trust.** `storage_location_id` on agent DTOs is ignored and re-derived from `storage.Guard.Resolve`. Device-asserted hashes never authorise prune.
- **Storage writes.** Every write to a storage location goes through `storage.Guard`, which refuses read-only tiers before the syscall. Server-owned caches and staging under `/data` (thumbnails, clips, face crops, tus staging) are written directly, outside the library.
- **SQL.** All queries are sqlc-generated or use bound parameters. There is no dynamic SQL built from user input.
- **Outbound HTTP.** The Immich, Immich ML, transcription, OCR and LLM clients refuse redirects, and `llm.IsPrivateURL` tells whether the configured LLM endpoint is on a private network.
- **Browser hardening.** Cookie sessions are CSRF-checked (`internal/httpapi/csrf.go`), the server sets a Content-Security-Policy, and every response carries `X-Content-Type-Options: nosniff`.
- **Local accounts.** Passwords are hashed with argon2id (`users.HashPassword`), and login, MFA and password reset are rate-limited (`internal/auth/ratelimit`).
- **Device keys** are looked up by a peppered SHA-256 hash and compared in constant time (`internal/auth/agent.go`).

---

## Severity model

- **P0:** an unauthenticated user can read or change the library, or any user can delete an original. None were found.
- **P1:** an authenticated user can exceed their role in a way that can lead to data loss; or a crafted file or request can take the server down.
- **P2:** an access-control gap without a data-loss path; or a leak of internal detail.
- **P3:** hardening with no demonstrated impact.

---

## Findings

| # | Sev | Finding | Where | What changed |
|---|---|---|---|---|
| A1 | P1 | A non-admin could mint a personal access token with the `mcp:review` scope and use the MCP review tools (trash, restore, confirm edges, create confirmed manual edges), which the REST API reserves for admins. Confirmed manual edges feed prune eligibility. | `internal/httpapi/pat.go`, `mcp.go` (`requireReview`), `mcp_backend.go` | #1564. Only admins can mint `mcp:review`, and the review tools check the caller's current admin status on every call, so an existing token stops working once its owner is not an admin. The PR also refuses disabled users on OAuth `/mcp` logins. This reverses the earlier design choice that non-admins could review over MCP. |
| C2 | P1 | When a device reported a node moved to a new path, the node kept its server-verified hash provenance, so prune could trust bytes the server had never read at the new path. | `internal/agent` (`applyPathRebased`, `applyNodeMoved`), `internal/httpapi/agent_rebase.go` | #1562. A move the server did not verify (device moves, and server moves matched only by the fast hash) drops the provenance to device-asserted until `internal/rehash` re-reads the file. A hash read that races a move is discarded, and migration 00117 keeps a later byte change versioned. |
| I1 | P1 | Embedded RAW and EXIF previews (and frames in four other decoders) were decoded without the 150 MP pixel cap, and exiftool binary output was read without a size limit. A 4.7 MB crafted file used about 414 MB of memory, growing with the dimensions the file declares. | `internal/probe/probe_extract.go`, `internal/thumbs/cache.go`, `internal/probe` (exiftool readers) | #1560. Every decode of file-derived bytes goes through the bounded decoder. exiftool and ffmpeg output is capped at 64 MiB (256 MiB for DJI telemetry). |
| I2 | P2 | Device-supplied paths were stored as sent. A paired device could register files inside `.trash/` or partial uploads, or a dot-segment variant of a live path, and then download them. | `internal/httpapi/agent_rebase.go`, `internal/agent/drainer.go`, `internal/httpapi/stream.go` | #1559. `Guard.ResolveUntrusted` cleans and validates every device path (rebase, Resolve snapshots, drainer events, uploads), with new codes `PATH_RESERVED` and `PATH_CONFLICT`. Streams, downloads, MCP frames, thumbnails and clips refuse reserved paths, even for older rows. |
| A2 | P2 | Disabling a forward-auth user stopped their tokens but not their browser session or their OAuth MCP access. | `internal/users`, `internal/httpapi/oauth_mcp.go`, `local_auth.go` | #1561. The disabled flag is enforced for every auth source after the principal is resolved. A forward-auth user who loses the IdP admin group also loses token admin power on their next browser request. |
| A3 | P2 | In `local` and `both` mode, logged-out visitors get 403 on `/`, `/login` and `/healthz`, so the login page can't load and the container healthcheck fails. Production uses `forward` mode, which is why it went unnoticed. | `internal/httpapi/route.go`, `authz.go`, `server.go` | Filed as #1485. |
| API-F2 | P3 | Some 5xx responses include internal error text, such as SQL or file-system errors. | `internal/httpapi` error mapping | Filed as #1487. |

---

## Guardrails

- **A1:** route and MCP tests assert that a non-admin cannot mint `mcp:review`, and that a review tool called with a token whose owner is no longer an admin gets 403.
- **C2:** a drainer test asserts the provenance drops on an unverified move, and a prune test asserts that the moved master authorises nothing until rehash verifies it.
- **I1:** tests feed a small file that declares huge dimensions to each decode entry point and assert that it is refused without the allocation; an oversized exiftool output is refused.
- **I2:** route and drainer tests cover `.trash`, partial-upload and dot-segment paths.
- **A2:** middleware tests cover a disabled user on each auth source.
- **Existing:** `TestNoDirectAuthentikHeaderReads` and the contract fixtures (`make contract-fixtures`) keep header isolation and the agent wire contract fixed.

---

## Evidence

Regenerate the scanner output with:

```sh
make vulncheck                  # govulncheck: no vulnerabilities at 591b2b20
cd web && npm audit --omit=dev  # runtime dependencies; dev-only advisories are tracked in #1541
```

Run the route and auth overlay with `go test -tags sqlite_fts5 ./internal/httpapi/ -run 'Auth|MCP|PAT'`. The reproduction tests for each finding live in its PR.

---

## Deferred backlog

- #1485: local-mode 403 for logged-out visitors.
- #1487: internal error text in 5xx responses.
- s3ntin3l8/branchdam-agent#571 and s3ntin3l8/branchdam-mobile#577: handle the new `PATH_RESERVED` and `PATH_CONFLICT` agent error codes from #1559.

Residual hardening the fix PRs left open, all sub-issues of #1554:

- **Accounts and admin status:**
  - #1565: forward-auth admin status as used by tokens expires without a recent browser confirmation.
  - #1566: disable and enable users in `forward` mode.
  - #1567: forward-auth users who share a local account's username.
  - #1568: effective admin status on the Users page.
  - #1569: refuse device keys while their owner is disabled. Client follow-ups: s3ntin3l8/branchdam-agent#572 and s3ntin3l8/branchdam-mobile#578.
- **Hash provenance:**
  - #1570: withdraw server provenance on a fast-hash-only match at the same path.
  - #1571: re-verify moved nodes outside Tier 3, or document that verification is Tier-3-only.
- **Paths:**
  - #1572: stop serving cached thumbnails and clips for reserved paths.
  - #1573: canonicalise stored paths written before validation.
- **Limits and CI:**
  - #1574: stop re-reading DJI telemetry that exceeds the output cap.
  - #1575: bound the network steps in the Go CI job.
