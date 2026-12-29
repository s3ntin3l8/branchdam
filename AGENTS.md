# AGENTS.md — branchDAM

This file is the single source of truth for this repo's workflow rules and
load-bearing invariants — the ones every agent needs before touching
anything, regardless of which CLI you are. `CLAUDE.md` is a one-line
`@AGENTS.md` import, so every CLI (Claude Code, Codex, opencode, agy) reads
this file, natively or via that import. See [`CONTRIBUTING.md`](CONTRIBUTING.md)
for setup, the demo/screenshot tooling and CI details, and [`docs/`](docs) for deeper architecture detail.

Self-hosted Digital Asset Management server. Models media assets as a version
node graph with confidence-weighted lineage edges. Go backend (Huma v2, SQLite
WAL, sqlc, goose) + React 19 SPA (Vite, @xyflow/react, TanStack Query, Tailwind).

<!-- mullion:briefing:start -->
This repo's non-obvious correctness invariants are in `.claude/skills/branchdam/SKILL.md`. They cover single-writer transactions, `storage.Guard`, `internal/clock` determinism, edge review precedence, prune hash provenance, agent input trust, sqlc traps and hand-synced wire contracts. Read it before changing anything under `internal/`, a migration or query, or a route DTO. For review, delegate to the `branchdam-reviewer` subagent (`.claude/agents/branchdam-reviewer.md`). It reads that skill first and checks your uncommitted diff or branch against it, section by section. Use it for the self-review pass before declaring a change done.

## Workflow Conventions

- Never commit directly to the default branch. Always branch and open a PR.
- Branch off the latest remote default branch, never off your local one: `git fetch origin && git checkout -b <branch> origin/<default>`. A local default branch is routinely stale, which is what makes a PR show up as "out-of-date with the base branch" the moment it's opened.
- Work in a dedicated worktree per branch, under `.wt/<name>` (the branch name with `/` replaced by `-`, so the directory stays flat), off the latest remote default branch: `git fetch origin && git worktree add .wt/<name> -b <branch> origin/<default>`. A fresh worktree does not inherit installed dependencies — reinstall them there before testing or building.
- Commit and PR titles need a Conventional Commits prefix (`feat:`, `fix:`, `chore:`, ...).
- Squash-merge PRs — the PR title becomes the commit message on the default branch.
- Require green CI before merging.
- Run a self-review pass on your own diff before declaring done.

  Request an automated/bot review through the review relay (`mullion review`, or the `request_review` tool) — once after opening the pull request, and again per head commit after pushing fixes for a changes-requested review, then wait for it. A review comment that mentions the review bot is for humans, not agents; if no relay is set up, tell the human instead. One review per pull request at a time: a review that is already running is not re-requested — the request is refused with its run id, and that refusal is the answer, not an error to retry: wait for it, or stop it with stop_review. A review takes 10-30 minutes; check review_status once instead of asking again. After pushing fixes for a changes-requested review, ask again only when no review is in flight. Once the review bot has approved, apply its remaining suggestions and push without requesting another review, even though the head moved: small targeted fixes do not change the verdict, and re-reviewing them only breeds more nits. Never re-trigger a review with an @mention of the review bot: that path is for humans, and it queues another round behind the running one.
- Fixing the code is not enough to address review feedback — reply to each inline comment via the GitHub API, then resolve the thread via the GraphQL `resolveReviewThread` mutation, rather than pushing a silent fix. Reply with `gh api repos/{owner}/{repo}/pulls/<pr>/comments/<comment_id>/replies -f body="…"`; resolve with `gh api graphql -f query='mutation { resolveReviewThread(input: {threadId: "<thread_id>"}) { thread { isResolved } } }'`, taking the thread id from a `reviewThreads` query on the pull request, not from the REST comment id.
- File a tracked issue for anything a plan defers, blocks, or descopes, and link it from the PR (using the repository's issue template if it has one) — a footnote in a plan doc is not a durable record. Write each one as a spec an agent can implement on its own (scope, acceptance criteria), not as a note. Title it the way this repo titles commits and PRs, reusing its existing scope names rather than coining new ones; attach it as a sub-issue to the matching open epic when one exists; and set GitHub's `blocked_by` dependency where one issue cannot start before another closes.
- After a merge, delete the local and remote branch and remove any associated worktree.
- Before pushing, run the full lint/typecheck/test/format gate.
<!-- mullion:briefing:end -->

## Repo specifics

- **Fresh worktree setup:** `make install-hooks`, then `cd web && npm ci`. The Go binary embeds `web/dist`; `make build`/`test`/`vet`/`golangci-lint` stub it when missing, `make build-embed` builds the real SPA in.
- **Pre-push gate:** `make check` for backend changes, `make check-web` for anything under `web/`. `make lint` rewrites files (pre-commit fixers), so re-check `git status` afterwards. `govulncheck` runs only from the pre-push hook or `make vulncheck`.
- **Build tag:** every Go build, test and vet needs `-tags sqlite_fts5` (FTS5 search). The Makefile, hooks, golangci-lint and CI set it; a bare `go test ./...` fails `TestFTS5CompiledIn`, so pass the tag when running Go commands directly.
- **CI checks `sqlcgen/`.** The `sqlc diff` job (sqlc v1.31.1) fails when `internal/db/sqlcgen/` is stale against the queries or migrations, so run `sqlc generate` and commit the result with the change. Query files must stay ASCII-only and recursive-CTE anchors must alias every column (skill §2, `docs/schema.md`). A new migration takes the next number after the highest on the current `origin/main` and updates `internal/db/migrations/LATEST`; on a conflict in `LATEST`, renumber your own migration, never the one already on `main`.
- **Hand-synced contracts:** browser DTOs (any `json:` struct in `internal/httpapi/*.go` outside `/agent`) → the matching `web/src/api/types/<domain>.ts` module (re-exported by the `web/src/api/types.ts` barrel) + `client.ts`; put new DTO types in the matching module and add a barrel line only for a new module. Agent API DTOs → `make contract-fixtures`; new agent error codes → `docs/agent-api.md`'s table. branchdam-agent and branchdam-mobile copy `docs/contract/fixtures` in with `make contract-sync` and test against it, so an agent DTO, error-code or hashing change also needs a follow-up issue (or PR) in each of those repos.
  The web's transcript formats (`web/src/lib/transcriptFormats.ts`) are checked against `internal/mediatype.TranscribableExtensions()` by `internal/mediatype/transcribable_json_test.go` (writes `web/src/generated/transcribable-extensions.json`; regenerate with `go test -tags sqlite_fts5 ./internal/mediatype -update`) and `web/src/lib/transcriptFormats.test.ts`.
- **File size:** no tracked source file (`.go`, `.ts`, `.tsx`, `.js`, `.sql`, ...; tests included) may exceed 1200 code lines (blank and comment-only lines excluded). the shared [`filelength`](https://github.com/s3ntin3l8/filelength) tool enforces it as a ratchet: files already over are recorded in `scripts/file-length-baseline.json` at their current size and may only shrink, so **new code goes in a sibling file** (for `internal/httpapi/routes.go` a new `routes_<area>.go`; for `web/src/api/types/` the matching `types/<area>.ts` module (re-exported by the `types.ts` barrel, with a barrel line added only for a new module); for a new query a new `internal/db/queries/<area>.sql`). A baseline entry is never raised; after a split run `make file-length-update` to lower or drop it. The check runs in `make lint` (pre-commit hook `file-length`) and as the `file-length` CI job. Generated code, migrations, `docs/contract/` and `.d.ts` files are not measured.
- **Geocoder corrections:** curated rows can set `radius_km` to a value greater than zero and at most 5 km. The radius defaults to 1 km when omitted. Preserve the 250 m stand-down for places of the polygon country. Bump `geo.Version` after changing the embedded data or lookup rules so stored names refresh.
- **Probe version:** Bump `probe.Version` after changing what `internal/probe` extracts, so existing files are re-read in the background (`internal/reprobe`), with no sweep or scan needed.
- **Thumbnail generation version:** Bump `thumbs.GenerationVersion` after changing how a successful thumbnail looks, so existing thumbnails are regenerated in the background.
- **Still decode version:** Bump `thumbs.StillDecodeVersion` after `thumbs.Cache.Frame` learns to decode another still format, so faces, smart search and OCR rescan the files they skipped as undecodable (`db.SyncStillDecoder`).
- **Preview clip version:** Bump `thumbs.PreviewClipVersion` after changing what a preview clip looks like, so existing clips are regenerated in the background.
- **Smart search embed version:** Bump `smartsearch.EmbedVersion` after changing frame sampling or preprocessing for CLIP, so existing vectors are re-embedded.
- **PR titles feed release-please** (squash-merge title → changelog). Existing scopes include `upload`, `uiux` and `ci`. PRs use `.github/pull_request_template.md`, issues `.github/ISSUE_TEMPLATE/issue-blueprint.md`.
- **Review bot:** Hermes (`s3ntin3l8-hermes[bot]`) auto-reviews every non-draft same-repo PR on open, except `mullion/task-*` branches (Task Master runs its own review there, `hermes.yml`); request reviews as the Workflow Conventions describe. `main` has `required_conversation_resolution`: every inline thread blocks merge until replied to and resolved.
- **release-please PRs** never get CI checks reported; the owner merges them past the required checks (CONTRIBUTING.md "Branch protection").

## Commands

```sh
make check       # lint + test + test-demo + build + golangci-lint (not govulncheck)
make check-web   # cd web && lint + typecheck + test + build
make dev-api     # Go API only (:8080)
make dev-web     # Vite dev server (:5173, proxies /api -> :8080)
make dev-all     # both
sqlc generate           # after editing migrations or queries; commit internal/db/sqlcgen/
make contract-fixtures  # after changing an agent API DTO; commit docs/contract/fixtures
make demo                        # throwaway instance on :3975; DEMO_NOW=<ISO date-time> freezes its clock
make visual-check ROUTES=assets  # before/after of the pages a UI change touches (REPEAT=2: determinism)
make screenshots                 # docs/screenshots (README); see CONTRIBUTING.md for the landing/audit sets
```

## UI changes

**Look at every UI change before calling it done.** Run `make visual-check ROUTES=<pages you touched>` (Docker;
routes are scene names or paths from `visual/scenes.json`). It renders the merge base and your working tree against
`make demo` in the pinned visual-kit image and writes `visual/.out/check/report/` (`index.html`, `summary.md`).
Read the changed and new shots and the deltas (axe, console errors, overflow, unnamed controls) and classify each
diff as intended, regression or flake. Fix flake in the demo or `visual/hooks.mjs`, or give that one scene a
`maxDiffPixels` with the reason; never raise the threshold globally. The PR description gets a **Visual check**
section (routes, what changed and why, axe delta) and a `<!-- visual-expect: scene-a, scene-b -->` marker naming
the scenes meant to change, so the CI comment can flag any other change as unexpected (a marker in the closing issue
counts too). A new page or state needs a scene in `visual/scenes.json`.

- **Marker on every PR and issue:** every PR, and every issue, that can change code carries a `visual-expect` marker:
  the scene names that should move, checked against `visual/scenes.json`, or `<!-- visual-expect: none -->` when no
  screen should. A PR's CI check renders only those scenes plus the `smoke-routes` set in
  `.github/workflows/visual.yml` (`none` renders just that set). The first marker in the PR body wins, else the first
  in an issue the PR closes, so don't quote an example marker above the real one. The PR renders **every** scene when
  there is no marker, when a name is not a `check` scene, when it changes the render harness, or when it comes from a
  fork. A narrowed check covers only its own scenes; after the merge, the `main` run renders everything, where
  drift-check flags an undeclared pixel change and `visual / health` a new console error or serious axe finding.

- **Determinism:** after changing the demo or a scene, `make visual-check REPEAT=2` must report no determinism
  failure. It relies on `DEMO_NOW` + `internal/clock` (skill §4) and one hash worker ordering the scan.
- **Review:** the merge base decides every verdict; no rendered image or report is committed under `visual/`.
  Reviewers read the CI comment (its changed shots, and the full report on the repo's GitHub Pages site), not image
  diffs in the PR.
- **README/landing screenshots:** a feature PR does not commit changes to existing files in `docs/screenshots/`, even
  when a screen they show changes; the visual refresh PR (`bot/refresh-visuals`) does. The exception: a PR that adds a
  new image the README references may commit that new file, if `make screenshots` renders it for a `presentation`-tagged
  scene in `visual/scenes.json` (`TMPDIR=/tmp make screenshots`, then commit only the new one); the refresh replaces
  the folder wholesale, so any other file is deleted. CONTRIBUTING.md covers the weekly refresh, `baseHarness` and the
  `storage-health` exclusion.

## Architecture & Package Responsibilities

| Package | Responsibility |
|---|---|
| `internal/config` | Load + expand `config.yaml`; `${VAR}` resolved at load time |
| `internal/db` | SQLite pools (single writer, multi reader), `ConnectHook` pragmas, goose migrations |
| `internal/storage` | `Guard`: strictly resolves tiers from `storage_locations`, refuses writes to read-only tiers before syscall |
| `internal/hashing` | `FastHash` (xxHash64), `FullHash` (BLAKE3-256), `PerceptualHash` (DCT). No I/O |
| `internal/hashbackfill` | Background worker that computes a missing `full_hash` (through `Guard.OpenRead`, size/mtime checked before and after the read) on live nodes the full hash policy covers, recorded as server-computed; paused while a scan runs |
| `internal/probe` | `exiftool`/`ffprobe`/`ffmpeg` subprocess wrappers; graceful `ErrToolUnavailable` fallback |
| `internal/inbox` | Poller for the `inbox: true` location (`docs/curation.md` 5.1): polled, never watched; removes an inbox file only after reading the archived copy that proves it; files a photo or video with exactly one possible original as `<stem>_edit_N` beside it (resolver `edit_inbox`); holds the rest; also files a render that is only in exports ("Move to archive", `docs/curation.md` 5.4) |
| `internal/indexer` | `Walk` (directory scan) and `Watch` (fsnotify), both `Lstat`-only |
| `internal/workers` | Bounded worker pool, per-path dedup, non-blocking `Submit` |
| `internal/pipeline` | Ingestion, collision handling, move detection (`MISSING`/rebase), `TrashAssetQueueRemovals`/`TrashAssetTx`/`Commit` tx |
| `internal/graph` | Edge resolvers (Tier 1 sidecars, Tier 2 stems/XMP, Tier 3 heuristics), cycle checks |
| `internal/auth` | `Principal` + `BrowserChain`/`AgentChain` (sole reader of `X-Authentik-*`) |
| `internal/sync` | `remote_sync_state` machine, Immich library scan trigger worker |
| `internal/prune` | TTL cache pruning engine with strict TOCTOU disk checks; `.trash/` retention purge aged by the recorded `node_trash_times.trashed_at` |
| `internal/httpapi` | Huma v2 routes, middleware chain, SSE handler |
| `internal/agent` | Server side of the agent contract: `event_queue` draining, handshake support, path rebasing |
| `internal/apierr` | The agent API's single error envelope: problem+json plus a stable machine-readable `code` (table in `docs/agent-api.md`) |
| `internal/audit` | `actor_audit` log writes/reads for admin actions (scan, settings, prune, restart, pairing lifecycle) |
| `internal/decodebudget` | Process-wide memory budget for image decodes (`workers.decodeMemoryMB`): shares sized from the image header, foreground before background, and `WithTimeout`, whose clock stops while waiting. Shares are taken only by `probe.DecodeBounded` (skill §12) |
| `internal/djisrt` | Parses a DJI `.srt` flight-telemetry sidecar down to one representative GPS point |
| `internal/email` | Outbound email `Notifier` (`smtp` or `log` provider) for password-reset links |
| `internal/faces` | Opt-in face recognition on originals: frame sampling, Immich ML client, within-clip tracks, cluster matching, background worker; embeddings never leave the server (`docs/people.md`) |
| `internal/immichml` | HTTP client for Immich's machine-learning service (`/predict`, `/ping`, no redirects, `ErrUnavailable`), shared by faces and smart search; CLIP `EncodeImage`/`EncodeText` |
| `internal/immich` | Minimal Immich HTTP client for the external-library scan trigger; no DB access |
| `internal/metadata` | Pure planning of which EXIF/XMP identity tags a child inherits from its parent |
| `internal/mediatype` | Shared filename extension registry for images, still RAW, video, camera-original video, audio, and sidecars |
| `internal/naming` | Filename-stem normalization and the ingest naming template, shared by pipeline and graph |
| `internal/ocr` | Opt-in on-screen text recognition: a PaddleOCR serving (`POST /ocr`) client and the background worker over sampled video frames and still images; lines are FTS-indexed, proxies resolve to their master's lines, and a `Scene`/`Take` slate proposes the video production fields at low precedence (`docs/ocr.md`) |
| `internal/pairing` | Per-device API key mint/rotate/revoke for agent auth; QR credential sealing; rotated-key delivery through the handshake and adoption on first use |
| `internal/projectfile` | Tier-1 project-file parsers (`.dam.json`, `.drp`, `.fcpxml`, `.edl`, `.prproj`) |
| `internal/publish` | Decides which files Immich should show (`Decide`/`LoadGroup`) and the reconciler worker that makes the exports folder match (`published_copies`, `publish_dirty`); the archive file is only read, a copy is removed only while it is still what was written; after a "Move to archive" it also removes the old exports file (`archive_moves`), only once both new copies are verified and the old file is unchanged; idle while `publish.enabled` is false (`docs/curation.md` 3 and 4) |
| `internal/qr` | SVG QR rendering for companion pairing |
| `internal/quality` | Pure culling metrics on a decoded frame (Laplacian-variance sharpness, exposure, clipped share) and the versioned 0-100 quality score; computed by the smart-search worker (`docs/smart-search.md` "Quality scores") |
| `internal/retire` | The review list (`docs/curation.md` 6): lists rejected files and used clips into `retire_candidates` and withdraws them, after each publish pass; a person's actions live in `internal/httpapi/routes_retire.go`. The pass touches files only with `retire.onReject=trash`, trashing a newly listed reject that passes every guard (kept, used, listed before) through `pipeline.TrashAssetTx`; archive bytes stay |
| `internal/reprobe` | Background worker that re-reads unchanged files whose `probe_fingerprint` is stale (through `pipeline.RefreshMetadata`, one file at a time, `Guard` reads only), whatever the location's `sweep`/`watch`; never changes `full_hash`/`fast_hash`/identity; paused while a scan runs |
| `internal/rehash` | Background worker that re-reads agent-asserted `full_hash` values (any non-virtual tier) through `Guard.OpenRead` and marks matches server-computed (`full_hash_provenance`) |
| `internal/secrets` | `BRANCHDAM_SECRET_KEY`-based encryption of secret settings values (`secrets.Box`) |
| `internal/settings` | `app_settings` UI overrides on top of `config.yaml`; field registry and live/restart apply modes |
| `internal/smartsearch` | Opt-in semantic search: background CLIP worker over masters and exports, int8 in-memory index (max over frames, model/dimension guard), text-query cache; vectors never leave the server (`docs/smart-search.md`) |
| `internal/sse` | Server-Sent Events hub ("something changed, re-fetch") |
| `internal/tags` | Projected tag sources: catalog pick/reject flags, embedded file keywords and lineage copied down the graph; refreshed inside the caller's writer transaction (`docs/schema.md` "Tags and annotations") |
| `internal/uploadhold` | In-memory upload activity signal: every upload handler marks its request (`Begin`), and the face, smart-search and OCR workers start no new file while one is in flight or ended under 60 s ago, for at most 30 min per hold |
| `internal/transcribe` | Opt-in spoken-word transcription: an OpenAI-compatible `/v1/audio/transcriptions` client (`verbose_json`, no redirects, `ErrUnavailable`) and the background worker over videos with audio and standalone audio files; segments are FTS-indexed and proxies resolve to their master's transcript (`docs/transcription.md`) |
| `internal/llm` | Opt-in server-side LLM: OpenAI-compatible `/v1/chat/completions` client (per-call timeout, no redirects, `ErrUnavailable`, optional bearer key), health check, private-endpoint check (`docs/llm.md`) |
| `internal/summarize` | Opt-in background worker writing LLM summaries and chapters of `DONE` transcripts; runs only with `llm.enabled` and `llm.summaries.enabled`, sends only segment text, start times and the file name, and validates chapter times against stored segments (`docs/llm.md`) |
| `internal/testutil` | Test-only helpers: `Timeout` scales a test deadline by `BRANCHDAM_TEST_TIMEOUT_SCALE`; use it instead of a fixed deadline |
| `internal/thumbs` | JPEG thumbnail cache and background generation worker (outside `storage.Guard`, on the `/data` volume) |
| `internal/users` | Multi-user attribution: lazy `users` provisioning keyed on `(auth_provider, external_uid)` and the system user; PAT principals resolve to the token owner by id and never provision a row |
| `web/` | React 19 + Vite SPA (`@xyflow/react` graph, TanStack Query, Tailwind) |

## Key Invariants

1. **No Triggers, No CASCADE**: Every FK is `RESTRICT`. `PRAGMA foreign_keys = ON` is set on every connection in `ConnectHook`. Missing files set `lifecycle_state = 'MISSING'`; rows are never deleted.
2. **Single-Connection Writer Pool**: `db.DB` writer has `SetMaxOpenConns(1)` to eliminate race conditions during cycle checks and edge insertions.
3. **Filesystem Write Guarding**: All storage writes route through `storage.Guard`. Tier 3 is writable by default for server-governed ingest; `readOnly: true` in config and the `:ro` mount are opt-in for archive-only deployments.
4. **Header Isolation**: `internal/auth.BrowserChain` is the ONLY code permitted to read `X-Authentik-*` headers (`TestNoDirectAuthentikHeaderReads`). Agent routes unconditionally strip them.
5. **Agent Paths Untrusted**: `storage_location_id` on agent DTOs is ignored and re-derived from `storage.Guard.Resolve(filePath)`.
6. **Audit Priority**: Human `CONFIRMED`/`REJECTED` edge review states permanently outrank automated resolvers.
7. **Pruning TOCTOU Protections**: Tier-1 pruning (and agent `node-status` `verified`) needs a live Tier-3 master whose `full_hash` is server-verified (`full_hash_provenance` = `SERVER`; a device-asserted hash authorises nothing), reached only through `CONFIRMED`/`AUTO_ACCEPTED` `PROXY_OF`/`DERIVED_FROM`/`DUPLICATE_OF` edges over `ACTIVE`/`HIDDEN` nodes. Project files, `.xmp` sidecars, DJI `.srt` sidecars and `.aac` files are never candidates. `prune.Execute` re-checks disk state and re-reads the verified ancestor set on the writer right before `Guard.Remove`, and abandons the purge if it changed (skill §6).
8. **Immich Supervisor**: Immich sync worker joins on graceful shutdown and refuses to start new workers once shutdown begins.
9. **Process Re-exec on Restart**: `POST /api/v1/restart` re-execs the binary (`syscall.Exec`) after graceful HTTP drain, gated to admin groups.
