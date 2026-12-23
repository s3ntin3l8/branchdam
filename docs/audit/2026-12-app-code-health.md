# Code-health audit: app (server + SPA)

**Scope.** This audit covers the Go server (`cmd/`, `internal/`) and the React SPA (`web/`) at `591b2b20` (release 0.42.0). It looked at correctness bugs in the core data path (pipeline, graph, prune, agent drainer, storage, migrations and queries), the background workers and process lifecycle, the HTTP API and its hand-synced contracts, the SPA, and maintainability, tests, tooling and operations. The security topic (authentication, authorisation and input handling) has its own report, [2026-12-app-security](2026-12-app-security.md). branchdam-agent and branchdam-mobile are out of scope, apart from the contract follow-ups listed below.

**Status.** No fixes are in this PR: by the owner's decision, every finding is filed as a Task Master issue (`mullion-task`). That means the P1 findings are tracked too, not fixed alongside this report as the audit skill normally asks. The [Deferred backlog](#deferred-backlog) links every issue.

---

## How the audit was run

| Layer | Method |
|---|---|
| Core data path | Read `internal/pipeline`, `graph`, `prune`, `agent`, `sync`, `catalog`, `tags`, `storage` and the queries against the invariants in `.claude/skills/branchdam/SKILL.md`. Reproduction tests were run in place, then removed. Every sqlc statement went through `EXPLAIN QUERY PLAN` on a freshly migrated database. |
| Workers and lifecycle | Traced start, stop, cancellation, retry and backoff for every worker started in `cmd/branchdam/main.go`. Ran `go test -race` over each worker package. |
| HTTP API and contracts | Diffed every Go `json:` struct against `web/src/api/types/*.ts` with a script. Mapped each state-changing route to `hub.Broadcast`. Compared emitted error codes with the `docs/agent-api.md` table. Checked list bounds, enums and idempotency. |
| SPA | Ran `tsc --noEmit`, eslint, vitest and knip. Read query invalidation, SSE refresh, error boundaries, URL state, focus handling and dead exports. |
| Code health and ops | Ran golangci-lint, govulncheck, `npm audit`, `deadcode` and coverage per package. Ranked function lengths. Diffed config and docs against the code, and checked CI gates, health checks, backup and the upgrade path. |

Parallel sub-audits produced the raw findings. Each one was re-checked against the source before it was filed; the P1 findings were confirmed by hand.

### What the code already does well

These were checked and left alone. Changing them would be a regression.

- **Prune authorisation.** Only `CONFIRMED`/`AUTO_ACCEPTED` `PROXY_OF`/`DERIVED_FROM`/`DUPLICATE_OF` edges count, over `ACTIVE`/`HIDDEN` nodes, with a 64-character hash and `SERVER` provenance. `Execute` re-reads the ancestors on the writer and does no filesystem I/O inside a transaction.
- **Edge review precedence.** Every automated `UPDATE media_edges` is guarded, so a human `CONFIRMED` or `REJECTED` is never overwritten. Every edge insert path runs a cycle check, with one exception (#1502).
- **The MISSING sweep** runs only after a clean, non-empty, uninterrupted walk, and every per-file failure adds the path to `uncertain`. The one gap is skipped directories (#1512).
- **Worker pool and shutdown.** `workers.Pool`, SSE, `indexer.Watch` and the exiftool stay-open pool are race-free, bounded and joined before `db.Close`. The settings live-apply subscribers run after commit.
- **Retry limits.** Failed items stop at 3 attempts for faces, OCR, transcription, summaries and smart search. Thumbnails and clips back off exponentially, and a version bump drains in small batches.
- **API bounds.** Pagination bounds, keyset cursors, the multi-value filter caps and the facet self-exclusion are correct. All 28 `internal/apierr` codes are documented, and the contract fixtures cover every agent DTO.
- **SPA.** URL state for the asset list, optimistic updates with rollback, mutation invalidation, the SSE reconnect backoff and the `Dialog` focus trap all hold up. No listener or interval leaks.
- **Tooling.** govulncheck and golangci-lint are clean, the file-length baseline is empty, all 151 config keys are documented, and Dependabot covers all four ecosystems.

---

## Severity model

- **P0:** loss or corruption of an original, or prune deleting a copy that is not safely backed. None were found.
- **P1:** silent lineage or library corruption, or a crash or outage under normal use.
- **P2:** wrong behaviour the user can see, with a workaround; a silent failure; a resource leak; a missing guardrail on a data-loss path; or a maintainability hazard the next change is likely to trip over.
- **P3:** minor bugs, drift, cleanup.

---

## Findings

| # | Finding | Evidence | Where | What changed |
|---|---|---|---|---|
| 1 | **P1** A new file at a path whose latest row is ARCHIVED (left there by a version collision and then a rename) is inserted and immediately archived, for good | Reproduction test | `pipeline/commit.go` `commitNoLiveNode` | #1493 |
| 2 | **P1** The face and smart-search scans hold every full-resolution frame of a clip in memory (several GB for a 4K clip) | Traced, with sizes computed | `smartsearch/worker.go`, `faces/worker.go`, `probe.videoPosterArgs` | #1511 |
| 3 | P2 Nodes under a subdirectory the walk could not read are marked MISSING | Traced | `indexer/walk.go`, `pipeline/scan.go` | #1512 |
| 4 | P2 The drainer stats and resolves the rebase target while holding the writer | Traced | `agent/drainer.go` `resolveRebaseTarget` | #1494 |
| 5 | P2 (unconfirmed) Race between the inherit-metadata write and its refresh | Traced | `pipeline/inherit.go` | #1495 |
| 6 | P2 The smart-search index load reads every vector at once | Traced | `smartsearch.LoadIndex` | #1513 |
| 7 | P2 A per-file engine timeout or 5xx is retried forever | Traced | immichml, ocr and transcribe clients | #1514 |
| 8 | P2 The worker ffmpeg and ffprobe calls have no deadline | Traced | `faces.mediaFrames`, `transcribe` | #1515 |
| 9 | P2 Reprobe failures are retried on every pass and are not surfaced | Traced | `reprobe/worker.go` | #1516 |
| 10 | P2 Geotag re-reads failing telemetry on every pass | Traced | `geotag.go` | #1517 |
| 11 | P2 People and tag lineage are recomputed on every SSE broadcast, inside the writer | Traced | `sync/people.go` | #1518 |
| 12 | P2 No SSE broadcast after trash, restore, inherit-metadata or sync retry | Script and trace | `asset_detail.go`, `asset_sync_inherit.go` | #1486 |
| 13 | P2 The tus `ERR_*` codes are undocumented | grep | `tus_upload.go` | #1488 |
| 14 | P2 Leaving the Ingest page aborts uploads without a prompt | Traced | `ManualUploadZone.tsx` | #1497 |
| 15 | P2 The page error boundary is not reset on navigation | Traced | `App.tsx` | #1499 |
| 16 | P2 Agent events that failed for good are invisible | Traced | `agent/drainer.go` | #1526 |
| 17 | P2 No readiness check (`/healthz` always returns 200) | Traced | `server.go` | #1527 |
| 18 | P2 No JSON logs or access log | Traced | `main.go` | #1528 |
| 19 | P2 No worker backlog metrics | Traced | `main.go` | #1529 |
| 20 | P2 The handshake has no version or capability gate | Traced | `agent_handshake.go` | #1530 |
| 21 | P2 No pre-migration snapshot or online backup | Traced | `db/open.go` | #1531 |
| 22 | P2 CI does not check that sqlcgen is up to date | Config | `.pre-commit-config.yaml`, `ci.yml` | #1532 |
| 23 | P2 Errors discarded on recovery paths | grep | `scan.go`, `inherit.go`, `uploadrefile.go`, … | #1533 |
| 24 | P2 Wall-clock deadlines in tests fail under load | Test run | httpapi, graph, geotag, probe | #1534 |
| 25 | P2 `main()` is 916 lines long and the file is near the length cap | Function-length ranking | `cmd/branchdam/main.go` | #1536 |
| 26 | P3 A watcher move into a node trashed in the meantime reports success | Traced | `pipeline/watcher.go` | #1496 |
| 27 | P3 Prune marks a node that moved during the batch MISSING | Traced | `prune/engine.go` | #1498 |
| 28 | P3 Restore can replace a file that has just appeared at the target | Traced | `pipeline/trash.go` | #1500 |
| 29 | P3 (unconfirmed) The CAMERA_PAIR swap skips the cycle check | Traced | `graph/camera_pair_retype.go` | #1502 |
| 30 | P3 Shutdown budget against Docker's stop grace period | Config | `compose.yaml` | #1519 |
| 31 | P3 Directories the watcher could not watch are not surfaced | Traced | `indexer/watch.go` | #1520 |
| 32 | P3 Leftover transcription WAV files | Traced | `probe_extract.go` | #1521 |
| 33 | P3 Trashed assets stay in the smart-search index | Traced | `smartsearch`, `tag_rules.go` | #1522 |
| 34 | P3 False thumbnail failures logged at shutdown | Traced | `thumbs/worker.go` | #1523 |
| 35 | P3 Failed preview clips are not shown | Traced | `clip_worker.go` | #1524 |
| 36 | P3 Immich people-import failures are only logged, and there is no sync button | Traced | `sync/people.go`, `client.ts` | #1525 |
| 37 | P3 `phash` is rounded in JavaScript | DTO diff | `audit_queue.go`, `graph.ts` | #1489 |
| 38 | P3 An eventUuid used by another device returns a retryable 500 | Traced | `agent_handshake.go` | #1490 |
| 39 | P3 Lifecycle and graph-status filters accept any value | Traced | `asset_list.go` | #1491 |
| 40 | P3 No cap on saved filters | Traced | `saved_filters.go` | #1492 |
| 41 | P3 Status routes ping their upstream service on every SSE nudge | Traced | `useEventStream.ts`, status handlers | #1501 |
| 42 | P3 Audit log and users filters are not kept in the URL | Traced | `AuditLogPage.tsx` | #1503 |
| 43 | P3 Error messages show an "ApiError:" prefix | grep | `ConfirmDialog.tsx` and others | #1504 |
| 44 | P3 An empty last page in the table view | Traced | `useAssetListFilters.ts` | #1505 |
| 45 | P3 The phone drawer has no focus trap | Traced | `App.tsx` | #1506 |
| 46 | P3 Collection dates hardcoded to en-GB | grep | `CollectionsPage.tsx` | #1507 |
| 47 | P3 SSE invalidate keys missing, and the debounce has no max wait | Traced | `useEventStream.ts` | #1508 |
| 48 | P3 Dead web hooks and exports | knip | `web/src` | #1509 |
| 49 | P3 `AssetDetailPage` holds eight components | Line count | `AssetDetailPage.tsx` | #1510 |
| 50 | P3 Watch tests sleep instead of waiting for readiness | grep | `watch_test.go` | #1535 |
| 51 | P3 `runScan` is 588 lines long | Function-length ranking | `pipeline/scan.go` | #1537 |
| 52 | P3 Dead and test-only production code | deadcode | various | #1538 |
| 53 | P3 Docs that contradict the code | Docs diff | `workflow-coverage.md`, `configuration.md`, … | #1539 |
| 54 | P3 No single-host quickstart | Traced | `compose.yaml` | #1540 |
| 55 | P3 Dev-only npm audit hits; archived yaml module | npm audit | `web/package-lock.json`, `go.mod` | #1541 |
| 56 | P3 golangci-lint runs only the default linters | Config | `.golangci.yml` | #1542 |
| 57 | P3 Nothing checks the web transcript list against Go's | Traced | `AssetMediaPreview.tsx` | #1543 |

---

## Guardrails

Each issue names the regression test that keeps its fix in place. These are the permanent checks the audit adds:

- **CI:** `sqlc diff` against pinned sqlc (#1532), and the wider golangci-lint set (`errorlint`, `bodyclose`, `noctx`, `sqlclosecheck`, `rowserrcheck`, `nilerr`, `contextcheck`) (#1542).
- **Web:** knip in `make check-web` (#1509), and a vitest check that the transcript format list matches Go (#1543).
- **Docs:** a test that every tus `ERR_*` literal appears in `docs/agent-api.md` (#1488).
- **Runtime:** `/readyz` behind the container healthcheck (#1527), and a pre-migration snapshot (#1531).

---

## Evidence

Evidence stays local. To regenerate it from a checkout of `591b2b20`:

```bash
make vulncheck                                   # govulncheck: no vulnerabilities
(cd web && npm audit)                            # zod, semver (dev only)
go run golang.org/x/tools/cmd/deadcode@latest -tags sqlite_fts5 ./cmd/...
golangci-lint run --build-tags sqlite_fts5
go test -tags sqlite_fts5 -race ./internal/...   # the race run over the worker packages
go test -tags sqlite_fts5 -cover ./internal/...
(cd web && npx tsc --noEmit && npx eslint . && npx vitest run && npx knip)
```

---

## Deferred backlog

All of these issues, plus the client follow-ups, are sub-issues of the audit epic #1554. Every finding in the table above is an open issue labelled `mullion-task`: the numbers in the Findings table, from #1486 to #1543. #1485 and #1487 are covered in the security report. Severity and links are in the Findings table.

Contract follow-ups in the client repos:

- s3ntin3l8/branchdam-agent#569 covers the handshake fields, the tus codes and `EVENT_UUID_CONFLICT`.
- s3ntin3l8/branchdam-mobile#573 (Android and shared core) and #574 (iOS) cover the same changes for the mobile app.
