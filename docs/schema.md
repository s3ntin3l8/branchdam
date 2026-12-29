# Schema: corrections, deviation ledger, and the sqlc risk finding

This document is the bridge between [`docs/spec/original-spec.md`](spec/original-spec.md)
(the design spec as received, committed verbatim) and
[`internal/db/migrations/00001_init.sql`](../internal/db/migrations/00001_init.sql) (what
actually shipped). Where they disagree, the migration is right.

## The nine corrections

The spec's §6 DDL and §8 compose have defects that would be expensive to discover after data
exists. Each is numbered here and cross-referenced by comment (`fix #N`) at its point of use in
the migration.

1. **Tier vocabulary is incoherent and incomplete.** §2 defines four tiers (Tier 0 local
   staging, Tier 1 local scratch, Tier 2 exports, Tier 3 master archive) plus a `PROJECTS`
   location, but `storage_locations.tier` omits Tier 1 entirely — while Pillar 2's Cache Pruning
   Engine operates on exactly that tier. Separately, `media_nodes.location_type` is a *second,
   differently-spelled* enum for the same concept (`CENTRAL_TIER3` vs `TIER3_MASTER_ARCHIVE`).
   **Fix:** one vocabulary covering all five —
   `TIER0_LOCAL_STAGING, TIER1_LOCAL_SCRATCH, TIER2_EXPORTS, TIER3_MASTER_ARCHIVE, PROJECTS` —
   and `location_type` is deleted; tier is always derived by joining `storage_location_id`.
2. **The lifecycle state machine doesn't exist in the schema.** Pillar 3 specifies
   `CREATED → INDEXED → GRAPH_LINKED → PENDING_CLOUD_PUSH → PUSHED`; the spec's single `status`
   column permits none of those names. **Fix:** three orthogonal axes —
   `indexing_status` (how much we know about the bytes), `graph_status` (how much we know about
   lineage), and `lifecycle_state` (does the row currently exist / is it current) — with the
   sync axis living only in `remote_sync_state`, where the spec already had it.
   `lifecycle_state` values: `ACTIVE`, `MISSING` (scan-detected disappearance), `ARCHIVED`
   (superseded version), `HIDDEN`, `TRASHED` (user-initiated soft delete, added in `00032`).
   An `ARCHIVED` row never keeps a file at its path out of the index: with no live node there,
   the file goes through move detection or is inserted as a new `ACTIVE` node, which supersedes
   the archived row if that had no successor. No repair pass is needed for files an earlier
   release left only as `ARCHIVED`; the next scan that reads them indexes them this way.
3. **`file_path UNIQUE` makes the spec's own version-collision rule impossible.** §5 says
   re-exporting over a filename creates a *new* node and archives the old; both rows would then
   share a `file_path`, which `UNIQUE` forbids. **Fix:** partial unique index
   `ux_media_nodes_live_path ON media_nodes(file_path) WHERE lifecycle_state <> 'ARCHIVED'` plus
   a `superseded_by` column. Verified working on SQLite 3.45.1 before the migration was written.
4. **`DERIVED_FROM_MISSING_PARENT` is a state encoded as a relationship type.** The spec's own
   triggers prove it: `trg_media_nodes_missing_parent` only rewrites `DERIVED_FROM` edges, so
   children linked by `FINAL_EXPORT`/`PROXY_OF`/`PROJECT_SIDECAR` never get the unlinked badge
   Pillar 5 promises; the restore trigger is lossy; and rewriting the type can violate
   `UNIQUE(source, target, relationship_type)` and abort the transaction. **Fix:** drop both
   triggers, remove the value from the `relationship_type` enum, and derive parent/child
   liveness in `v_media_edges_resolved` — a join, computed on every read, so there is nothing to
   restore lossily and it works uniformly across every relationship type. The audit queue
   (and its resolver filter and total) hides edges with a trashed or archived end, a read-side
   filter on that view, so restoring the asset brings them back unchanged.
5. **`trg_media_nodes_updated_at` is unguarded self-recursion.** It only works because
   `PRAGMA recursive_triggers` defaults off. **Fix:** no trigger; every query in
   `internal/db/queries` that updates a row sets `updated_at = unixepoch()` explicitly.
6. **`ON DELETE CASCADE` on both edge FKs destroys the lineage the product exists to preserve.**
   **Fix:** every FK is `RESTRICT`. A file that disappears sets `lifecycle_state = 'MISSING'`;
   rows are never deleted. This fix is **inert without `PRAGMA foreign_keys = ON`**, which
   defaults off and is connection-scoped — it must be (and is) set in `internal/db`'s
   `ConnectHook` for both pools, not just once at startup. See `TestForeignKeysEnforced`.
7. **Nothing enforces a DAG.** No `CHECK (source_node_id <> target_node_id)`, no cycle
   prevention, yet the UI walks the graph recursively. **Fix:** `CHECK (source_node_id <>
   target_node_id)` blocks self-loops in the engine (verified: it fires). Longer cycles can't be
   caught by a `CHECK` — SQLite constraints can't see other rows — so `internal/graph` (PR 7)
   runs a recursive-CTE descendant walk (`WouldCreateCycle`) inside the same write transaction
   as the edge insert, which `DB.InTx`'s single writer connection makes sound without extra
   application-level locking.
8. **`full_hash` is called "cryptographic" but specified as xxHash64.** It is not, and §4's
   "bit-for-bit verification before safe ejection" is not met by a 64-bit non-cryptographic
   digest. **Fix:** `full_hash` is BLAKE3-256 (64 hex, length-CHECKed); `fast_hash` stays
   xxHash64 (16 hex), which only needs to be a cheap remap key. A `CHECK` on both columns'
   `length()` makes it structurally impossible to write a 64-bit value into the "cryptographic"
   column.
9. **Node identity needs to be both an integer and a UUID.** The spec has
   `media_nodes.id TEXT PRIMARY KEY -- UUIDv7`. `INTEGER PRIMARY KEY` is materially better inside
   SQLite (rowid alias, smaller indexes, cheaper joins), but it can't be the *only* ID: Pillar 3
   requires the offline workstation agent to mint node IDs in its own `queue.db` **before the
   server has seen the file**, so lineage survives path rebasing `LOCAL_STAGING → CENTRAL_TIER3`;
   and Pillar 4 writes `node_id` into `XMP-dc:Identifier`/`XMP-xmpMM:DerivedFromDocumentID` on assets
   pushed to Immich and Google Photos, where an autoincrement integer is a globally meaningless
   value baked into third-party services. **Fix:** `id INTEGER PRIMARY KEY` for internal joins,
   plus `node_uuid TEXT NOT NULL UNIQUE` (UUIDv7) as the external identity used by the API
   surface, XMP tags, and agent-minted rows.

## Deviation ledger

| Spec | Becomes | Why |
| --- | --- | --- |
| `id TEXT PRIMARY KEY` (UUIDv7) | `id INTEGER PRIMARY KEY` + `node_uuid TEXT UNIQUE` | Fix #9 — internal join performance without losing externally-mintable identity |
| `location_type` enum | *deleted*, derived via `storage_location_id` | Fix #1 — two spellings of one concept |
| `status` enum | `indexing_status` × `graph_status` × `lifecycle_state` | Fix #2 — three orthogonal axes |
| `matching_mechanism` CHECK enum | free-text `resolver` + integer `tier` | A closed enum means a schema migration per new resolver; `tier` preserves the queryable grouping |
| `manual_override BOOLEAN` | folded into `review_state` + `reviewed_by`/`reviewed_at` | A boolean can't distinguish "human confirmed" from "human rejected", and loses who and when |
| `confidence_score` | `confidence` | Naming only |
| `DERIVED_FROM_MISSING_PARENT` relationship type | removed; `v_media_edges_resolved.parent_missing` (derived) | Fix #4 |
| Two triggers (`updated_at`, missing-parent propagation) | no triggers; set explicitly in queries / derived in the view | Fixes #4, #5 |
| `ON DELETE CASCADE` (both edge FKs) | `ON DELETE RESTRICT` (all FKs) | Fix #6 |
| `DATETIME`/`CURRENT_TIMESTAMP` columns | `INTEGER` unix-epoch columns (`unixepoch()`) | Consistent, comparable, no timezone-string parsing in Go |

## sqlc risk: resolved

The build plan flagged [sqlc#3286](https://github.com/sqlc-dev/sqlc/issues/3286) (`RECURSIVE cte
failed with star expansion failed for query`, open since March 2024) as a risk to recursive
lineage traversal, sqlc/SQLite's weakest area with ~65 open engine issues at the time of writing.

**What actually happened when spiked:** the failure wasn't star-expansion — it was a *bare
parameter* as a CTE anchor's select target (`SELECT ?1`), which sqlc's SQLite parser can't infer
a column name for (`*ast.ResTarget has nil name`). The fix is a one-line house rule, not a
fallback:

> **Always name or alias every column in a recursive CTE's anchor `SELECT`.** `SELECT
> sqlc.arg(child_node_id) AS id` works; `SELECT ?1` does not.

See `WouldCreateCycle` in [`internal/db/queries/media_edges.sql`](../internal/db/queries/media_edges.sql)
for the working pattern. `sqlc.arg(...)` is also strictly nicer than positional `?N` — it
generates a named Go struct field (`ParentNodeID`) instead of `Column1`.

**Correction (issue #413):** an earlier version of this note claimed `sqlc.arg(name)` fails to
parse when the same `.sql` file already has an earlier query using plain positional `?N`
placeholders, and told new queries to prefer bare `?N` for that reason. That claim was wrong — it
was a misattribution of the non-ASCII rune/byte-offset bug documented below (issue #413), which
was corrupting nearby queries regardless of whether they used `sqlc.arg` or `?N`. `sqlc.arg` and
bare `?N` mix freely in the same file; see `ListAncestors`/`ListDescendants`'s `sqlc.arg(root_id)`
alongside `ListTier3Candidates`'s `?N` in the same files. `GLOB` is still unsupported outright
("no viable alternative at input 'GLOB'") — use `length(x)`/other operators.

Partial indexes (`WHERE lifecycle_state <> 'ARCHIVED'`) and `CREATE VIEW` both parsed without
issue. sqlc's `emit_interface: true` generates a `Querier` interface so `internal/pipeline` and
`internal/graph` can take a fake for testing rather than a real `*sql.DB`.

One follow-up, not blocking: `v_media_edges_resolved.parent_alive`/`parent_missing` — computed
boolean expressions in a view — generate as Go `interface{}` rather than `bool`, because sqlc
can't infer a type for a boolean predicate over a view. Add an `overrides:` entry in `sqlc.yaml`
mapping those two columns to `bool` when `internal/graph` (PR 7) starts consuming them.

## sqlc risk: non-ASCII in query comments (resolved, issue #413)

Issue #413 catalogued 13 apparently-unrelated `sqlc generate` corruption patterns against this
schema — dropped placeholder digits, truncated `RETURNING` lists, stray `1;`/`L;`/`);` lines,
phantom `"sql"` imports, and more. All 13 turned out to be one bug: sqlc v1.31.1's SQLite engine
gets statement spans from its ANTLR parser in **rune** offsets and slices the source with them as
**byte** offsets. Every statement following a multi-byte UTF-8 character anywhere earlier in the
file is sliced with both ends shifted left by `bytes − runes` of that character, producing a
garbage prefix (the tail of the previous statement) and a truncated suffix — exactly the symptoms
catalogued, at exactly the observed magnitudes.

The fix is a house rule, not a workaround: **`internal/db/queries/*.sql` files must be
ASCII-only.** Comment prose that needs an em dash, section sign, or similar should spell it out
(`--`, `sec.`, `+/-`) instead. `internal/db/queries_ascii_test.go`'s `TestQueryFilesAreASCII`
enforces this under `make check`. Non-ASCII in `internal/db/migrations/*.sql` is unaffected —
sqlc only parses schema files for column/type info, not statement spans — so the rule is scoped to
`queries/` only.

Upstream: [sqlc#4372](https://github.com/sqlc-dev/sqlc/issues/4372) and
[sqlc#4523](https://github.com/sqlc-dev/sqlc/issues/4523) (both closed-completed) name this exact
bug; [sqlc#4535](https://github.com/sqlc-dev/sqlc/pull/4535) replaced the SQLite engine's ANTLR
parser on `main` in August 2026, after v1.31.1 (April 2026) shipped — there is no released
version past v1.31.1 to upgrade to yet. Revisit this rule once one ships.

## Byte-identical copies

`duplicate_copies` records a skipped file's location, path, size, Unix-second mtime and
BLAKE3 hash, along with its holder node and Unix-second first/last observation times.
Full and differential scans reuse an unchanged copy's size and mtime while its holder
still has the same live hash. An existing shallow node still gets its usual metadata
and liveness updates. `scan_jobs.files_duplicate` counts newly detected and unchanged copies observed in a pass.

A clean walk that sees at least one file marks unseen copy rows with `missing = 1`.
A zero-file walk preserves the copy inventory because a storage mount may be unavailable
(#225). An observation revision prevents an overlapping scan from marking a copy missing
after another scan has seen it again.

A walk that could not read a subdirectory (or stat a single entry) still completes and
sweeps the rest of the location. Nothing at or under a skipped path is marked missing,
neither nodes nor copies; the match is on whole path components, so a skipped `a/b` does
not cover `a/bc`. The scan job's `last_error` says how many directories and files
could not be read (a path that merely vanished mid-walk is not counted), and the server log
names each one. A later pass that can read it sweeps it as usual.
Rechecking a file whose content
changed also clears the old copy from the present inventory. If a copy returns, a new hash
match can reactivate the same row. The asset detail API returns present copies for the holder's
current hash. Copy records describe storage observations. Lineage and pruning use the node
and edge tables.

## Post-Increment-1 Additions

Every migration after `00001_init.sql`, in order:

| Migration | Adds | Why |
|---|---|---|
| `00002_tier3_camera_fields.sql` | `media_nodes.camera_serial`, `.lens_model`; partial index `ix_media_nodes_camera_time` | Phase 3/issue #39 — see below |
| `00003_event_queue_retry_count.sql` | `event_queue.retry_count` | Phase 8's agent drainer bounds retries the same way `remote_sync_state` does (below), rather than retrying a poison event forever |
| `00004_remote_sync_state_index.sql` | `ix_remote_sync_state_remote_status ON remote_sync_state(remote, sync_status, last_attempt_at, node_id)` | Issue #165 — every hot query against this table (the sync worker's claim query, both crash-recovery re-claim queries) filters on `remote` + `sync_status`, but the only existing index was the `(node_id, remote)` PK; every one of those queries was a full table scan plus a filesort. `node_id` trails the index specifically to also satisfy the claim query's tiebreaker without an extra in-memory sort |
| `00005_remote_sync_state_retry_count.sql` | `remote_sync_state.retry_count` | #182/#207 — bounds Immich push retries so a permanently-failing row (e.g. a stale `libraryId`) surfaces as exhausted rather than retrying forever |
| `00006_downgrade_index_suffix_stem_edges.sql` | one-time `UPDATE` (not a schema change) | Issue #132's data-correction migration — see below |
| `00007_media_nodes_thumb_state.sql` | `media_nodes.thumb_state` (`PENDING`/`READY`/`UNSUPPORTED`/`FAILED`, default `PENDING`), `.thumb_attempts`; partial index `idx_media_nodes_thumb_pending ON media_nodes(id) WHERE thumb_state = 'PENDING'` | Thumbnail cache work — every existing row defaults to `PENDING`, so `internal/thumbs.Worker` backfills the whole library on first start after the upgrade; no data-correction migration needed, unlike `00006` |
| `00008_storage_locations_cache_ttl.sql` | `storage_locations.cache_ttl_hours` | Persists TTL on the database row instead of relying solely on config joins |
| `00009_storage_locations_drop_name_unique.sql` | Drops UNIQUE constraint on `storage_locations.name` | Permits changing root paths across runs without crashing on unchanged display names |
| `00010_app_settings.sql` | `app_settings` table (`key`, `value`, `is_secret` 0/1, `updated_at`, `updated_by`) | Backs UI-configurable runtime overrides on top of `config.yaml` / `.env` without restart. `is_secret = 1` rows hold the value sealed by `secrets.Box` (`v1:<base64>`), never plaintext |
| `00011_agent_scratch_telemetry.sql` | `agent_scratch_telemetry` table | Stores workstation scratch capacity breakdowns and prune stats for dashboard cards |
| `00012_storage_locations_allow_writable_archive.sql` | Removes `read_only = 1` CHECK constraint on `TIER3_MASTER_ARCHIVE` | Allows Tier 3 archive storage locations to be writable for server-governed ingest |
| `00013_dedup_existing_hashes.sql` | Data cleanup migration | Archives duplicate `full_hash` rows prior to applying unique partial index |
| `00014_full_hash_unique_index.sql` | Unique partial index `ux_media_nodes_live_full_hash` | Enforces full hash uniqueness across active media nodes (`lifecycle_state IN ('ACTIVE', 'HIDDEN')`) |
| `00015_source_path_hash.sql` | `media_nodes.source_path_hash` column and `ix_media_nodes_source_path_hash` index | Pre-flight content tracking by original source path hash |
| `00016_source_path_hash_id_idx.sql` | Compound index `idx_media_nodes_source_path_hash_id` on `(source_path_hash, id DESC)` | Accelerates `GetMediaNodeBySourcePathHash` queries during agent duplicate detection |
| `00017_companion_pairing.sql` | `device_pairings`, `device_pairing_keys`, `companion_pairing_audit` | Per-device API keys and QR onboarding for mobile/companion apps |
| `00018_local_auth.sql` | `users`, `sessions`, `login_audit` | Local password authentication (argon2id) and session cookie management |
| `00019_password_reset.sql` | `password_reset_tokens` table | Single-use password reset tokens with SHA-256 token hashing and rate limiting |
| `00020_users_and_audit.sql` | `actor_audit` table; attribution FKs on nodes (`uploaded_by_user_id`), scan jobs (`started_by_user_id`), and pairings (`user_id`) | First-class multi-user attribution and administrative audit trail |
| `00021_login_audit_password_reset_source.sql` | Extends `login_audit.source` CHECK constraint | Integrates password-reset events into the unified login audit log |
| `00022_storage_locations_is_virtual.sql` | `storage_locations.is_virtual` column | Virtual storage namespaces for agent offline staging locations |
| `00023_media_nodes_file_path_idx.sql` | `idx_media_nodes_file_path ON media_nodes(file_path, id DESC)` index | Efficient file path lookups for `Guard.Resolve` and `RebaseNodePathByUUID` |
| `00024_virtual_node_and_event.sql` | `event_queue` CHECK expansion (+`EVENT_VIRTUAL_NODE_CREATED`) | Agent integration events for virtual project nodes (Resolve timelines, Premiere sequences). Virtual storage location is config-driven (`resolve-virtual`), not migration-seeded |
| `00025_expand_node_metadata_source.sql` | `node_metadata.source` CHECK expansion (allows `LIKE '%_evidence'`) | Persist per-integration virtual-node evidence (e.g. `resolve_project_evidence`, `premiere_project_evidence`) without enumerating each |
| `00026_resolve_snapshot.sql` | `media_edges.is_active` (inactive edges are retained for audit and excluded from `v_media_edges_resolved`), `resolve_timeline_scopes` + `ix_resolve_timeline_scopes_node` | Resolve snapshot reconciliation (`POST /api/v1/agent/resolve-snapshot`); the down migration refuses to run while any inactive edge exists |
| `00027_backfill_device_pairing_user_id.sql` | Backfills `device_pairings.user_id` for existing pairings | Attribution for pre-migration rows |
| `00028_fix_local_auth_provider.sql` | Backfills `users.auth_provider='local'` and `external_uid=username` for pre-00020 local users that got the `authentik` default | Keeps `ix_users_auth_provider_external_uid` keys correct for local accounts |
| `00029_mfa.sql` | `mfa_credentials`, `mfa_recovery_codes` (+ unique-unused and per-user indexes); `login_audit` rebuilt for MFA sources | TOTP MFA (secret sealed via `secrets.Box`, `last_used_step` blocks replay) -- see [`local-auth.md`](local-auth.md) sec. 10 |
| `00030_mfa_pending_and_session.sql` | `sessions.mfa_verified_at`, `users.mfa_pending_secret` | Half-authenticated sessions and the pending enrollment secret |
| `00031_mfa_hardening.sql` | `users.mfa_pending_secret_created_at`, `mfa_credentials.recovery_code_salt` | Pending-secret TTL enforcement; salted recovery-code hashes |
| `00032_add_trashed_lifecycle_state.sql` | `media_nodes` rebuilt to widen the `lifecycle_state` CHECK to `ACTIVE`/`MISSING`/`ARCHIVED`/`HIDDEN`/`TRASHED` | Soft-delete trash buffer: `TRASHED` is user-initiated deletion (file moved to `.trash/`); `MISSING` stays reserved for scan-detected disappearance. The rebuild silently dropped two indexes, restored by `00036` |
| `00033_user_pats.sql` | `user_pats` (HMAC-SHA256 token hashes, `scopes_json`) | Admin PATs for unattended tooling -- see [`admin-pats.md`](admin-pats.md) |
| `00034_pairing_url_sealed.sql` | `device_pairings.pairing_url TEXT` | Lets an operator re-open the full pairing credentials dialogue (QR + agent ID + API key + pairing URL + deep link) for an existing pairing without minting a new key. The column NEVER holds plaintext key material: sealed via `secrets.Box` when `BRANCHDAM_SECRET_KEY` is set, otherwise left NULL (never plaintext). `qr_svg` is sealed the same way by `pairing.Service`; boot-time `BackfillSealedCredentials` seals any legacy plaintext SVG rows |
| `00035_node_creators.sql` | `node_creators(node_uuid PK -> media_nodes, agent_id, created_at)` | Records which paired device created a node through the agent API; the device-authenticated rebase / move / delete paths refuse nodes a device did not create. No row = not device-created (scan, web upload, or legacy). Backfilled from processed creation events |
| `00036_restore_dropped_indexes.sql` | Re-creates `ix_media_nodes_camera_time` (from `00002`) and `ix_media_nodes_uploader ON media_nodes(uploaded_by_user_id) WHERE uploaded_by_user_id IS NOT NULL` (from `00020`) with `IF NOT EXISTS` | `00032`'s table rebuild re-created only some indexes; camera-serial lookups and per-uploader filters had degraded to full table scans |
| `00037_trash_cascades.sql` | `trash_cascades(id, parent_node_id -> media_nodes, export_node_id -> media_nodes, trashed_at, restored_at)`, both FKs `RESTRICT` | Records which exports a master's `keepExports=false` trash moved into `.trash/`, so restoring the master brings back exactly those and never an export trashed on its own. `restored_at` closes a row once its export is back; rows are never deleted. No backfill: exports cascaded before this migration stay trashed when their master is restored and are restored individually |
| `00038_event_backoff_and_node_aliases.sql` | `event_queue.next_attempt_at` (unix seconds, default 0 = due now); `node_uuid_aliases(alias_uuid PK, node_uuid -> media_nodes RESTRICT, agent_id, created_at)` + `ix_node_uuid_aliases_node` | Retryable agent events back off exponentially (5s doubling, 1h cap, 20 attempts) instead of failing within seconds; the drainer only claims rows whose `next_attempt_at` has passed. A content-deduplicated agent `EVENT_NODE_CREATED` records the device's UUID as an alias of the existing node so its rebase / node-status / follow-up events resolve (previously `/agent/rebase` 500'd on `ux_media_nodes_live_full_hash`). Rows are never deleted. |
| `00039_repair_pat_phantom_users.sql` | Data-only: re-points `media_nodes.uploaded_by_user_id`, `scan_jobs.started_by_user_id`, `device_pairings.user_id` and `actor_audit.actor_user_id` from phantom PAT users to the token owner; demotes and disables the phantoms (never deleted). No-op Down | Before this, a PAT request lazily provisioned a `('authentik', 'pat:<hash prefix>')` users row (username `pat:<owner id>`) and attributed its writes to it. A row is a phantom only if its username names an existing user who owns a PAT whose `hashed_key` starts with the prefix. |
| `00040_node_trash_times_and_upload_indexing.sql` | `node_trash_times(node_id PK -> media_nodes RESTRICT, trashed_at)`; data fix of `media_nodes.indexing_status` | The trash purge ages a `.trash/` copy by its node's recorded `trashed_at` (set when the node is trashed, cleared on restore; rows never deleted) instead of the file's mtime, which a failed `Chtimes` left at the original file's age so the copy was purged on the next pass. Backfilled from `updated_at` for nodes already `TRASHED` (never earlier than the real trash time). Also flips `INDEXED_SHALLOW` rows that have a `full_hash` (uploads stored before the upload engine used the scanner's rule) to `INDEXED_FULL`. Down drops the table only |
| `00041_full_hash_provenance.sql` | `full_hash_provenance(node_id PK -> media_nodes RESTRICT, full_hash, source SERVER/AGENT, recorded_at, rehash_state MISMATCH/ERROR, rehash_checked_at, rehash_attempts, rehash_computed)` + partial index on `AGENT` rows | Records who computed each `full_hash` (#505). A hash counts as verified -- for `ListPrunableNodes`, `ListVerifiedTier3Ancestors` and agent `node-status` -- only while a `SERVER` row vouches for the node's *current* value, so a later hash change needs no invalidation. Every write path records it: scan and upload as `SERVER`, agent `NODE_CREATED`/`PATH_REBASED` events and `POST /agent/rebase` as `AGENT` (never downgrading a `SERVER` row for the same value, except when the node is re-pointed at a file the server has not read, see `00117`). `internal/rehash` re-reads live `AGENT` hashes on every active, non-virtual location through `Guard.OpenRead` (only a Tier-3 `SERVER` hash authorises a purge): a match flips the row to `SERVER`, a mismatch is logged and kept as `MISMATCH` (still authorising nothing; the stored value is never replaced by what was read, and the file is re-read after a day, then with the wait doubling up to 30 days -- see `00042` -- so restoring a good copy verifies it), a read failure, or a file that changes while it is read, is `ERROR` and retried hourly. Backfill: `AGENT` for every node on a `TIER3_MASTER_ARCHIVE` location and every node with a `node_creators` row, else `SERVER` -- a device could assert a Tier-3 hash before `00035` recorded creators, so archive hashes cannot be told apart. Cache pruning therefore pauses after the upgrade until the worker has re-read the whole archive once (see [`operations.md`](operations.md)). Lands after `00038`-`00040` |
| `00042_rehash_mismatch_backoff.sql` | `full_hash_provenance.rehash_mismatches INTEGER NOT NULL DEFAULT 0`, `rehash_retry_at INTEGER` | `internal/rehash` re-reads a `MISMATCH` row on a doubling backoff (1, 2, 4 ... days, capped at 30). `rehash_attempts` counts every attempt, including hourly `ERROR` retries while a share is unmounted, so it can't drive that; `rehash_mismatches` counts only mismatches for the current asserted value and `rehash_retry_at` (set by the worker) is when the row may be read again, which the claim query filters on. Both reset with the rest of the bookkeeping. Backfill: an existing `MISMATCH` counts as the first and is due a day after it was checked |
| `00043_pairing_key_rotation_delivery.sql` | `device_pairing_keys` gains `rotation_sealed_key TEXT`, `awaiting_adoption INTEGER NOT NULL DEFAULT 0` (0/1), `adopted_at INTEGER` | Delivers a rotated key through the handshake. A rotation-minted key's plaintext is kept sealed with `secrets.Box` (only with `BRANCHDAM_SECRET_KEY`; NULL otherwise) until it is adopted, superseded by a later rotation, or revoked with its pairing; the handshake re-seals it under a key derived from the device's current key. The first request authenticated with a key `awaiting_adoption` stamps `adopted_at` and revokes the pairing's older active keys, audited as `KEY_ADOPTED` -- the one `companion_pairing_audit` row whose `actor` is the device's `agent_id` rather than an admin username, because the device performed it. Rows are updated, never deleted. Lands after `00038`-`00042` |
| `00044_live_node_lookup_indexes.sql` | `idx_media_nodes_file_name ON media_nodes(file_name)`, `idx_media_nodes_document_id ON media_nodes(document_id)` | Two live-node lookups had no supporting index and did a full table scan on `media_nodes` on every lineage resolution: `ListLiveNodesByFileName` (`file_name = ?1`) and `ListLiveNodesByDocumentID` (`document_id = ?1`). `document_id` sat next to `ix_media_nodes_origdocid`, but that index is on `original_document_id` -- a different column. Both queries are also now row-capped (500) like the filename-stem lookup; the cap keeps the project-sidecar resolver's "exactly one node" filename match intact, because a truncated group is still "more than one" and is still skipped as ambiguous. Plain (not partial) indexes: the live-state predicate leaves nearly every row live, so a partial index would not be meaningfully smaller. Index-only, no data change |
| `00046_actor_audit_auth_provider.sql` | `actor_audit.auth_provider` (nullable, CHECK `authentik`/`local`/`pat`/`oauth`), `actor_audit.pat_id` (nullable FK to `user_pats`, ON DELETE RESTRICT) | A PAT request and the owner's own click used to look identical. `auth_provider` is NULL for machine/system/anonymous actors and for rows written before this migration; an empty forward-auth provider is stored as `authentik`. `pat_id` names the token. `oauth` is reserved and unused |
| `00047_media_edges_review_source.sql` | `media_edges.review_source` (nullable, CHECK `human`/`assistant`); `v_media_edges_resolved` recreated to expose it | An assistant confirm stays `CONFIRMED`. The column records who decided: `human` from the REST confirm, reject and manual-create routes, `assistant` from the MCP review tools. NULL is a resolver row or a reset decision. Down drops the column and restores the previous view |
| `00049_node_locations.sql` | `node_locations` (one row per node), `places`, `node_places`; `v_media_nodes_search` and every FTS trigger recreated, plus triggers on the three new tables | Where an asset was shot, resolved offline by `internal/geotag`. See "Locations" below. `node_locations` and `node_places` are auxiliary (rows are deleted when evidence goes away); FKs stay `RESTRICT`. Down drops the tables and restores the 00048 view and triggers |
| `00050_node_people.sql` | `node_people`, `node_people_hidden`; search view and every FTS trigger rebuilt | Recognised people from Immich, single-source lineage and human removal tombstones. Auxiliary rows may be deleted; all FKs are RESTRICT. Down restores the 00049 view/triggers and rebuilds the index |
| `00051_node_location_suggestions.sql` | `node_location_suggestions` (one row per proposed location), plus `idx_media_nodes_captured_at` on `media_nodes(captured_at_unix)` | A location proposed for an asset that has none of its own, matched by capture time against the clips shot alongside it. See "Location suggestions" below. A proposal is never a location: only a person's confirm writes `node_locations`, so the rows are kept (a rejected `(node, point)` is the memory that keeps it from being proposed again) and the FKs stay `RESTRICT`. The index on `captured_at_unix` backs the time-window match. Down drops the index and the table |
| `00052_node_location_suggestions_stamped_at.sql` | `node_location_suggestions.stamped_at INTEGER`, plus partial index `idx_node_location_suggestions_unstamped` on `(id) WHERE state = 'CONFIRMED' AND stamped_at IS NULL` | Exact record of whether a confirmed suggestion's asset file has been stamped (`pipeline.InheritMetadata`). `NULL` means the file still has to be stamped (or the stamp was skipped). Replaces the 24-hour startup lookback. Down drops the index and column |
| `00053_camera_clock_offsets.sql` | `camera_clock_offsets` (`camera` PK, `offset_seconds`) | Per-camera clock offsets synced from `cameraClockOffsets` (`config.yaml` + `app_settings` override). Since 00071 the settings store maintains this table and queues projection work when a key changes. Down drops the table |
| `00054_faces.sql` | `face_clusters`, `face_appearances` (both `AUTOINCREMENT`), `face_rejections`, `face_scan_state` | Face recognition on originals ([people.md](people.md)). Auxiliary tables: rows are deleted to forget a person, rescan or wipe. All FKs are RESTRICT. Down drops them |
| `00055_node_people_face_sources.sql` | `node_people` rebuilt (00032 recipe, `NO TRANSACTION`) to allow `source` `faces` and `faces_proxy`; search view and every FTS trigger recreated verbatim from 00050; FTS rebuilt | Face-derived names sit beside Immich names. They are kept off `lineage`, because `DeleteStalePeopleLineage` deletes lineage rows its own rule does not explain. Down deletes face rows first |
| `00056_smart_search.sql` | `node_clip_frames` (`WITHOUT ROWID`, PK `(node_id, frame_ms)`), `clip_scan_state` | Smart (CLIP) search ([smart-search.md](smart-search.md)). Auxiliary tables: a rescan deletes a node's frames. All FKs are RESTRICT. Down drops them |
| `00057_asset_tag_sources.sql` | `asset_tags` rebuilt (00055 recipe, `NO TRANSACTION`) to allow `source` `embedded`, `lineage` and `auto`, with nullable `confidence`, `model` and `source_node_id` (FK RESTRICT); new `asset_tags_hidden (node_id, tag)` `WITHOUT ROWID`; search view and every FTS trigger recreated verbatim from 00055; FTS rebuilt | File keywords, lineage copies and machine tags become tags (see "Tags and annotations"). Projected rows use the system user, so `created_by_user_id` stays NOT NULL. Down deletes rows with the new sources first and drops `asset_tags_hidden` |
| `00058_tag_rules.sql` | `tag_rules` (`tag` with the `asset_tags` tag CHECK, `prompt` 1–256 characters, `threshold REAL` 0–1, `enabled` 0/1, `created_by_user_id` FK RESTRICT, `created_at`, `updated_at`) | Auto tags from text prompts (see "Smart search"). Auxiliary table: `DELETE /api/v1/tag-rules/{id}` deletes the row. Down deletes every `auto` tag row (nothing maintains them without rules) and drops the table |
| `00059_keyword_search.sql` | Search view and the three `node_metadata_fts_*` triggers recreated with `XMP:Subject`, `XMP:HierarchicalSubject` and `IPTC:Keywords` in their key lists; FTS rebuilt | Keywords embedded in files (Lightroom, Bridge, Photo Mechanic) become searchable through `q`. Down restores the 00057 view and triggers |
| `00060_saved_searches.sql` | `saved_searches` (`user_id` RESTRICT, `name` unique per owner case-insensitively, `query_json` CHECK `json_valid`, `shared` 0/1, `created_at`/`updated_at`), plus partial index `saved_searches_shared` | Smart collections: a saved asset-list search, see "Collections" below. Auxiliary table: deleting a collection deletes its row. Down drops the index and table |
| `00061_tag_rule_suggestions.sql` | `scan_jobs` rebuilt (00032 recipe, `NO TRANSACTION`) to allow `kind` `TAG_SUGGESTIONS`, `ix_scan_jobs_active` recreated; new `tag_rule_suggestions` (`prompt` PK, `tag` with the `asset_tags` tag CHECK, `threshold REAL` 0–1, `match_count`, `sample_node_ids` JSON array, `model`, `created_at`) | Tag-rule suggestions ([smart-search.md](smart-search.md) "Tag rule suggestions"): the job is recorded in the jobs list, its proposals in the new table. Auxiliary table: each completed job replaces every row, accepting one deletes it. Down drops the table and the `TAG_SUGGESTIONS` job rows before restoring the narrower CHECK |
| `00062_duplicate_copies.sql` | `duplicate_copies` with RESTRICT foreign keys to the storage location and holder node, a unique (location, path) key, and a partial index on the holder for present copies. Adds `scan_jobs.files_duplicate` (defaults to zero for existing jobs). | Scans record byte-identical copies at additional paths when a live node already owns their BLAKE3 hash. The migration starts with an empty copy table and preserves existing nodes and jobs. |
| `00063_thumbnail_retries.sql` | `media_nodes.thumb_next_attempt_unix INTEGER NOT NULL DEFAULT 0`, `thumb_capability TEXT NOT NULL DEFAULT ''`, and partial index `idx_media_nodes_thumb_terminal` on `(id)` for `FAILED` and `UNSUPPORTED` | Persists retry deadlines and the capabilities that produced terminal failures. On a `READY` row backing off from a failed regeneration, `thumb_capability` instead holds the target generation version; clearing it there re-arms the retries. An empty fingerprint makes pre-migration failures eligible for a retry at startup. Down drops the index and both columns |
| `00064_hash_backfill.sql` | `hash_backfill_attempts` (`node_id` PK -> `media_nodes` RESTRICT, `state` CHANGED/ERROR/DUPLICATE, `size_bytes`, `mtime_unix`, `retry_at`, `checked_at`, `attempts`) + partial index `ix_media_nodes_missing_full_hash` on live nodes with a NULL `full_hash` | `internal/hashbackfill` (#740) computes a missing `full_hash` on live nodes the full hash policy covers and records it with `full_hash_provenance` `SERVER`. A read that stores nothing is recorded here: `CHANGED` (size/mtime differed from the row before or after the read, or the path was replaced) retries after an hour, doubling with every further `CHANGED` on the same bytes (`attempts`) up to a week; `ERROR` (unreadable, e.g. an unmounted share) always retries after an hour, so a share that comes back is read on the next pass; `DUPLICATE` (another live node holds the hash, so `ux_media_nodes_live_full_hash` forbids it) after a week. An attempt only counts while the node's `size_bytes`/`mtime_unix` equal the recorded ones, so a scan that sees new bytes makes the node a candidate again at once and restarts `attempts`, as does a different outcome. A `DUPLICATE` node can never store its hash while the other copy stays live, so it stays in Storage Health's `hashBackfillBacklog` and its proxies stay unprunable: that count need not drain to zero. Auxiliary table: the row is deleted once the hash is stored. Down drops the index and table |
| `00065_node_references.sql` | `node_references` (`node_id` FK `media_nodes(id)` `ON DELETE RESTRICT`, `ref_base_name`, `raw_reference`, `role`, PK `(node_id, ref_base_name, raw_reference)`), plus `ix_node_references_base_name (ref_base_name, node_id)` | Reverse-lookup index of project-file references and agent `evidence_json` base names so `graph.Engine.ResolveDependents` can find live `UNLINKED` dependents when a late-arriving master is inserted. Down drops the index then the table |
| `00066_searchable_metadata_keys.sql` | `searchable_metadata_keys` (`key` TEXT PK), read by the search view and the three metadata FTS triggers. Rebuilds the FTS index | Preserves the 00059 keyword list and adds EXIF image descriptions, artist and copyright. Down restores the 00059 definitions and rebuilds the index |
| `00067_asset_fields.sql` | `asset_fields` (`node_id` FK RESTRICT, `field` CHECK rating/label/title/caption/creator/copyright, `value` 1-2000 characters, `source` CHECK user/assistant/embedded, `user_id` FK RESTRICT, NULL only for `embedded`, `updated_at`, UNIQUE `(node_id, field, source)`), index `(field, node_id)`, view `v_asset_fields_effective`, three `asset_fields_fts_*` triggers; search view recreated; `EXIF:ImageDescription`, `EXIF:Artist`, `EXIF:Copyright` removed from `searchable_metadata_keys`; FTS rebuilt | Editable descriptive fields, see "Asset fields" below. Backfills one `embedded` row per field from the stored `exiftool` `node_metadata` (first present key wins, value trimmed and cut to 2000 characters, blanks skipped; no range check, so a file rating of `-1` is kept). Auxiliary table: clearing a user value deletes its row. Down restores the 00066 view and keys, drops the view and table, and rebuilds the index |
| `00068_node_purges.sql` | `node_purges(node_id PK -> media_nodes RESTRICT, purged_at, purged_by_user_id -> users RESTRICT, NULL = system)` | Marks a `TRASHED` node permanently deleted: its bytes were unlinked by `POST /api/v1/trash/purge` (the uploader or an admin; a Tier-3 master's logical-only trash unlinks the original, only if no live node owns the path and its size and mtime still match) or by the retention purge, whose reconcile pass marks expired trashed nodes whose bytes are verifiably gone (never on a read-only, virtual, missing or empty location root). A purged node stays `TRASHED`, is hidden from every asset list including the `TRASHED` filter, and restore refuses it. Rows are never deleted. Down drops the table |
| `00069_node_tracks.sql` | `node_tracks` (`node_id` FK `media_nodes(id)` `ON DELETE RESTRICT`, `t_ms`, `lat`, `lon`, `alt_rel`, `alt_abs`, PK `(node_id, t_ms)`) | Downsampled DJI flight track (at most one point per second) written by `internal/geotag` for the video node a `.srt` pairs with. Summary metadata (`DJISRT:MaxAltRel`, `DJISRT:MaxAltAbs`, `DJISRT:DistanceM`, `DJISRT:BBox`, `DJISRT:ISO`, `DJISRT:Shutter`, `DJISRT:FNum`) is stored on the paired video node in `node_metadata` (source `internal`). Down drops the table |
| `00070_capture_tz_backfill_job.sql` | `scan_jobs` rebuilt (00032 recipe, `NO TRANSACTION`, `files_duplicate` kept) to allow `kind` `CAPTURE_TZ_BACKFILL`, `ix_scan_jobs_active` recreated | The capture-time zone backfill is recorded in the jobs list ([configuration.md](configuration.md) "Capture-time zones"). Down drops the `CAPTURE_TZ_BACKFILL` job rows before restoring the narrower CHECK |
| `00071_corrected_capture_time.sql` | Indexed `media_nodes.captured_at_corrected_unix`, per-node applied offset, and durable camera backfill and lineage queues | The corrected time is generated from the recorded time and the applied offset. Settings changes enqueue the affected camera keys. Down removes the indexes, queues and correction columns |
| `00072_face_name_suggestions.sql` | Auxiliary `face_name_suggestions` (RESTRICT FKs on `appearance_id`, `source_user_id` and optional `source_pat_id`, `cluster_id` snapshot without an FK, case-insensitive UNIQUE `(appearance_id, cluster_id, name)`, `state` CHECK for `NEEDS_REVIEW`/`ACCEPTED`/`DISMISSED`) and `v_face_name_suggestion_targets` | Queues assistant names for human review and preserves dismissals across case variants. The view selects `UNNAMED` appearances in visible, unnamed clusters on nodes that are neither archived, trashed nor superseded. Down drops the view and table |
| `00073_transcription.sql` | `transcripts` (`node_id` PK FK RESTRICT, detected `language`, `model`, `stamp`, `state` CHECK DONE/FAILED/SKIPPED, `error`, `attempts`, `max_duration_min`), `transcript_segments` (`node_id` FK RESTRICT, `start_ms`/`end_ms`, `text`), and `transcript_fts` (FTS5, one row per node rebuilt from its segments once per transcript write) with its transcripts-upsert and segment-delete/update triggers | Spoken-word search ([transcription.md](transcription.md)). Auxiliary tables: a retranscription deletes and replaces a node's segments, and a proxy has no rows of its own but resolves to its master's transcript. Down drops the triggers, index and tables |
| `00074_transcript_summaries.sql` | Auxiliary `transcript_summaries` (`node_id` PK FK RESTRICT, `summary`, `chapters` JSON, LLM `model`, `stamp` = the transcript version (its `stamp`, `model` and `updated_at`) it was made from, `state` CHECK DONE/FAILED/DELETED, `error`, `attempts`, `created_at`) | Opt-in LLM summaries and chapters of transcripts ([llm.md](llm.md)). `DELETED` is the tombstone a user removal leaves so the worker does not regenerate it for the same transcript; a re-queue deletes the row. Down drops the index and table |
| `00075_ocr.sql` | `ocr_scans` (`node_id` PK FK RESTRICT, `stamp`, `state` CHECK DONE/FAILED/SKIPPED, `error`, `attempts`, `max_frames`, `min_confidence`), `ocr_lines` (`node_id` FK RESTRICT, `frame_ms`, `text`, `confidence`), and `ocr_fts` (FTS5, one row per node rebuilt from its lines once per scan write) with its scan-upsert and line-delete/update triggers | On-screen text search ([ocr.md](ocr.md)). Auxiliary tables: a re-scan deletes and replaces a node's lines, and a proxy resolves to its master's lines. `max_frames`/`min_confidence` record the settings that made a SKIPPED scan, so changing either re-queues it. Down drops the triggers, index and tables |
| `00076_worker_fingerprints.sql` | Auxiliary `worker_fingerprints` (`worker` TEXT PK, `fingerprint` TEXT NOT NULL, `updated_at` INTEGER NOT NULL DEFAULT (unixepoch())) | One digest per enrichment worker of the last-seen usable engine/tool config; Down drops the table |
| `00077_camera_make.sql` | `media_nodes.camera_make` (`TEXT`), partial index `ix_media_nodes_camera_make` | Promoted from `node_metadata` (`EXIF:Make`, preferring `exiftool` over `ffprobe`/`internal`, skipping empty/whitespace rows) for filtering, facets and `{camera_make}` template; Down drops index and column |
| `00079_upload_naming_metadata.sql` | `media_nodes.upload_camera_model` (`TEXT`), `media_nodes.upload_captured_at_unix` (`INTEGER`) | Preserves the effective camera model and capture timestamp used by `ingest.namingTemplate` during upload without overwriting probed `camera_model`/`captured_at_unix`. `repath.Plan` prefers these when present and falls back to probed columns for pre-existing or scanned nodes; explicit corrections to `camera_model` or `captured_at_unix` clear the corresponding `upload_*` column. Down drops both columns |
| `00080_probe_fingerprint.sql` | `media_nodes.probe_fingerprint` (`TEXT NOT NULL DEFAULT ''`) | Records `probe.Prober.Fingerprint()` (`Version` + `exiftool`/`ffprobe` availability) for each probed node so the background probe re-read worker (`internal/reprobe`) and the differential sweep re-probe unchanged files once after a probe change or tool installation without a full scan. Down drops the column |
| `00081_thumb_version.sql` | `media_nodes.thumb_version` (`TEXT NOT NULL DEFAULT ''`), partial index `idx_media_nodes_thumb_ready` on `(id, thumb_version)` for `READY` | Stamps each `READY` thumbnail with the generation version (`thumbs.GenerationVersion`, plus `;edge=N` when `thumbnails.maxEdgePx` is not 512) so bumping it or changing the size regenerates stale `READY` thumbnails in the background without flipping them back to `PENDING`. Backfills `'1'` on existing `READY` rows so deploying the migration does not regenerate the library. Down drops the index and column |
| `00082_clip_scan_version.sql` | `clip_scan_state.version` (`TEXT NOT NULL DEFAULT ''`) | Stamps each `clip_scan_state` row with `smartsearch.EmbedVersion` so bumping it re-embeds stale nodes in the background while keeping existing vectors searchable until replaced. Backfills `'1'` on existing rows so deploying the migration does not re-embed the library. Down drops the column |
| `00083_ingest_full_hash.sql` | `media_nodes.ingest_full_hash` (`TEXT`, NULL or 64 characters), partial index `ix_media_nodes_ingest_full_hash` | Keeps the BLAKE3 of the bytes as they arrived once the server rewrites a file in place (metadata inheritance clears `full_hash`; the first rewrite wins; a hash `internal/rehash` disproved is not kept). Upload, check-content and agent-event dedup also match it, so a re-import of the untouched original is recognised. It is only a dedup hint: prune, `node-status` `verified`, scans and the hash backfill never read it. No backfill at this migration; `00097` later recovers some earlier rewrites from collision-renamed copies. Down drops the index and column |
| `00084_ingest_fast_hash.sql` | `media_nodes.ingest_fast_hash` (`TEXT`, NULL or 16 characters), `media_nodes.ingest_size_bytes` (`INTEGER`), partial index `ix_media_nodes_ingest_fast_hash` | Keeps the xxHash64 `fast_hash` and `size_bytes` of the bytes as they arrived on the same first in-place rewrite that sets `ingest_full_hash` (all three `ingest_*` columns are set together while `ingest_full_hash` is NULL and `full_hash` is non-NULL and not a `MISMATCH`). `HasLiveNodeByFastHash` (`check-content` fast pre-screen) also matches it, so an untouched original answers `possibleMatch: true` and reaches `fullHash` confirmation instead of uploading blindly. Like `ingest_full_hash`, it is only a dedup hint: prune, `node-status` `verified` and scans never read it. No backfill, so files rewritten earlier stay NULL. Down drops the index and both columns |
| `00085_saved_search_items.sql` | `saved_search_items` (`saved_search_id`, `node_id`, `added_by_user_id` all RESTRICT, `mode` CHECK `INCLUDE`/`EXCLUDE`, `created_at`, primary key `(saved_search_id, node_id)`), plus index `saved_search_items_node` | Hand-picked include and exclude lists on collections, see "Collections" below. Auxiliary table: deleting a collection deletes its items in the same transaction. Down drops the index and table |
| `00086_companion_views.sql` | Views `companion_edges` and `companion_nodes` | The one definition of a companion file, see "Companion files" below. A migration that rebuilds `media_edges` or `media_nodes` must drop both views and recreate them. Down drops both views |
| `00087_asset_group_views.sql` | Views `v_node_date_groups`, `v_node_place_groups` and `v_node_camera_groups` | The group keys of the asset list, see [asset-list.md](asset-list.md). A migration that rebuilds `media_nodes` or `node_locations` must drop the views that read it and recreate them. Down drops all three |
| `00088_frame_of_edge.sql` | Rebuilds `media_edges` to add `FRAME_OF` to the `relationship_type` CHECK | Recreates its indexes, `v_media_edges_resolved` and the companion views unchanged. Down refuses while any `FRAME_OF` row exists, because lineage rows are never deleted |
| `00089_companion_frames.sql` | Replaces `companion_edges` (and `companion_nodes` on top of it) | Adds the targets of accepted or human-decided `FRAME_OF` edges, see "Companion files". Down restores the 00086 rule |
| `00091_node_path_history.sql` | `node_path_history` (`id`, `node_id` FK `media_nodes(id)` `ON DELETE RESTRICT`, `file_path`, `replaced_at`, `UNIQUE(file_path, node_id)`), plus `idx_node_path_history_file_path (file_path)` | Records a node's previous `file_path` whenever its path changes (repath, move detection, agent node-moved/rebase) so project-file and render-manifest references to the old path can still resolve to the moved node. Down drops the index then the table |
| `00092_version_edges_view.sql` | View `version_edges` | The one definition of a version edge, see "Version stacks" below. A migration that rebuilds `media_edges` or `media_nodes` must drop it before the companion views it reads and recreate it; since 00102 that means all three version views (see 00102 and "Version stacks"). Down drops the view |
| `00093_media_nodes_location_size_idx.sql` | Partial covering index `ix_media_nodes_location_size` on `media_nodes(storage_location_id, lifecycle_state, size_bytes)` `WHERE lifecycle_state <> 'ARCHIVED'` | Lets `ListNodeCountsByLocation` sum live and trashed bytes without table lookups. Uses `<> 'ARCHIVED'` instead of `ix_media_nodes_file_path`'s `NOT IN ('ARCHIVED','TRASHED')` because `ListNodeCountsByLocation` also sums `TRASHED` bytes; the query's `WHERE lifecycle_state <> 'ARCHIVED'` must keep matching this predicate for the index to stay covering. Down drops the index |
| `00094_node_tracks_angles.sql` | Nullable `REAL` columns `roll`, `pitch`, `yaw`, `gimbal_pitch`, `gimbal_yaw`, `gimbal_roll` on `node_tracks` | Stores per-frame drone and gimbal attitude angles extracted from a DJI video's embedded `djmd` stream (`exiftool -ee3`) alongside merged flight-track points. Additive only; existing rows keep `NULL` angles. Down drops the six columns |
| `00095_camera_model_raw_clock.sql` | View `v_node_clock_offsets` recreated; partial index `ix_node_metadata_camera_model_raw` on `node_metadata(value)` for `internal:camera_model_raw`; table `pending_camera_name_reapply` | A serial-less node takes the clock offset keyed by its raw model (`internal:camera_model_raw`), else by its stored model, so renaming a camera never moves a capture time. The table is the camera-name worker's resumable queue: one row `(id = 1, after_id)`. Down restores the old view and drops the index and table |
| `00096_expire_frame_location_suggestions.sql` | Data only | Expires (`expired_at`) pending location suggestions of nodes with an accepted `FRAME_OF` parent, since the set's first frame is reviewed once. Down is a no-op. The suggestion pass keeps expiring such rows |
| `00097_backfill_ingest_hash_from_collision_copies.sql` | Data only: records `ingest_full_hash`, `ingest_fast_hash` and `ingest_size_bytes` on a rewritten node from a live collision-renamed copy (`<stem>_<N><ext>`, `N` one or two digits) in the same directory and location, uploaded by the same device (`node_creators.agent_id`). The sibling must be live, rewritten (`mtime_unix > created_at`) and have no ingest hash yet; the lowest copy id wins. Trashes nothing; a dedup hint only, like the columns it fills. SQL cannot log, so `db.Open` logs the count of nodes it recovered (`nodes_recovered`) once, on the startup that upgrades an existing database across it. Down is a no-op |
| `00098_capture_utc_offset.sql` | `media_nodes.capture_utc_offset_min` (`INTEGER`, nullable); view `v_node_first_hand_position`; view `v_node_date_groups` recreated with `offset_seconds`; table `pending_capture_offset` | The UTC offset, in minutes, of the local time at the place and moment of capture ("Local capture offset" below). A plain `ADD COLUMN`, so no partial index is touched. `v_node_first_hand_position` is a node's own EXIF GPS and DJI `.srt` fix (never an inherited, suggested or user-set location; a `0, 0` fix is left out). `v_node_date_groups` carries the offset so day, month and year groups bucket on it. `pending_capture_offset` is the background pass's queue (FK `RESTRICT`), seeded with every dated node. Down drops them in that order and the column |
| `00099_phone_telemetry.sql` | `agent_mobile_telemetry`, `device_pairing_seen`, `device_pairing_kind`, index `node_creators_agent_created_idx` | Latest `mobile` telemetry block per paired phone, a last-seen time per pairing (handshake and telemetry), a PHONE/WORKSTATION marker per pairing (survives dismissing a workstation), and an agent_id index for the Phones card's upload count and last upload on Storage health |
| `00100_clip_scan_sampling.sql` | `clip_scan_state.sampling` (`TEXT NOT NULL DEFAULT ''`) | The frame sampling (`<interval>:<cap>`) a scan stored. A video whose recorded sampling differs from `smartSearch.frameIntervalSec`/`maxFramesPerClip` is a scan candidate again; its frames are replaced in one writer transaction and the old vectors serve search until then. Still images ignore it. Existing rows get `''`, so existing videos are re-embedded once in the background. Down drops the column |
| `00101_transcript_words.sql` | `transcripts.words_requested` and `words_returned` (`INTEGER NOT NULL DEFAULT 0`, CHECK 0/1); table `transcript_words` (`node_id` FK RESTRICT, `start_ms`/`end_ms`, `word`) with index `idx_transcript_words_node` | Word-level transcript timestamps ([transcription.md](transcription.md#word-timestamps)). No triggers, and the words are not in `transcript_fts`. Existing transcript rows keep every value (both flags 0). The worker deletes and rewrites a node's words in the writer transaction that replaces its segments; with `transcribe.wordTimestamps` on, a `DONE` transcript with `words_requested = 0` is re-run once. Down drops the index, table and both columns |
| `00102_version_edges_raw_jpeg_cover.sql` | Views `version_edges_cover`, `version_edges_rest`; `version_edges` recreated | An in-camera RAW+JPEG pair edge is emitted reversed, so the JPEG is the stack cover, see "Version stacks". Down restores the 00092 definition |
| `00103_device_pairings_delete_default.sql` | `device_pairings.delete_default` (`TEXT`, nullable, `CHECK IN ('ignore','trash','ask')`) | Per-device default for a device delete that carries no scope; replaces the global `agent.trashOnDeviceDeletion`. New pairings get `ask`. NULL means not set yet: the server fills each NULL row once at startup from the old switch (`trash` if on, `ask` if off) and never overwrites a set value. |
| `00104_node_trash_times_trashed_by_agent.sql` | `node_trash_times.trashed_by_agent_id` (`TEXT`, nullable) | The device whose `EVENT_NODE_DELETED` trashed the node. `NULL` for web, MCP and API trashes; cleared by a new trash and by a restore. |
| `00105_device_removals.sql` | `device_removals(id, agent_id, node_id -> media_nodes, device_node_uuid, created_at, state, resolved_at)`, FK `RESTRICT`; partial unique index on `(agent_id, node_id) WHERE state = 'pending'` | Removals queued to devices when a server trash applies everywhere (#1261). One `pending` row per active pairing that created the node or holds an alias for it, written in the trash's own transaction; `device_node_uuid` is the uuid that device knows the node by. `state` is `pending`, then one of `removed`, `declined`, `not_found`, `kept_modified` (the device's report) or `cancelled` (a server restore). Rows are never deleted. |
| `00106_event_queue_node_restored.sql` | `event_queue.event_type` CHECK expanded (+`EVENT_NODE_RESTORED`) | A device restore event; the table is rebuilt as in 00024. Down drops queued restore events. |
| `00107_node_location_suggestions_basis_after.sql` | `node_location_suggestions.basis_after_node_id INTEGER REFERENCES media_nodes(id)` | The clip shot after the asset, for a proposal interpolated between two clips (`basis_node_id` stays the clip before it); NULL for a nearest-clip proposal. Down drops the column |
| `00108_catalog_annotations.sql` | `catalog_annotations` (`app`, `catalog_key` 1-128 characters, `node_id` FK RESTRICT, `rating` 1-5 or NULL, `pick` `pick`/`reject` or NULL, `color_label`, `edited_at`, `edit_tools_json` valid JSON, `updated_at`, `revision` (table-wide, bumped on every content change: the recency order between catalogs), UNIQUE `(app, catalog_key, node_id)`, indexes on `node_id` and `revision`); `asset_tags` (source gains `catalog`) and `asset_fields` (source gains `catalog`, `user_id` NULL for `embedded` and `catalog`) rebuilt (00057 recipe, `NO TRANSACTION`, `legacy_alter_table` on during the renames); `v_asset_fields_effective` and the `asset_tags_fts_*`/`asset_fields_fts_*` triggers recreated | Catalog snapshots (`POST /api/v1/agent/catalog-snapshot`, see "Tags and annotations" and "Asset fields"). The effective view ranks user > catalog > assistant > embedded; nodes with no catalog row keep their old effective value. Auxiliary table: a complete snapshot deletes the rows of nodes it no longer names. Down deletes the `catalog` rows, drops the table and restores the narrower CHECKs |
| `00109_face_scan_sampling.sql` | `face_scan_state.sampling` (`TEXT NOT NULL DEFAULT ''`) | The scan version and frame sampling (`<scan version>:<interval>:<cap>`, e.g. `1:3:200`, see `faces.Sampling`) a scan stored. A video whose recorded signature differs from `faces.frameIntervalSec`/`maxFramesPerClip` is a scan candidate again; its faces are replaced in one writer transaction (faces a person assigned are kept while the rescan still finds them) and the old ones stay until then. Still images ignore it. Existing rows get `''`, so existing videos are rescanned once in the background. Down drops the column |
| `00110_face_appearance_frames.sql` | `face_appearance_frames` (`appearance_id`, `frame_ms`, `x1`..`y2`, `score`; PK `(appearance_id, frame_ms)`, `WITHOUT ROWID`), `face_scan_state.sample_step_ms` (`INTEGER NOT NULL DEFAULT 0`) | One row per sampled frame a face track was found in (box as fractions of the frame, detection score), so `seenMs` can say when a person is visible and not only the span. A still image has one row at 0 ms. The FK to `face_appearances` is RESTRICT: every path that deletes an appearance (rescan, forget, wipe, frame-set cleanup) deletes its frame rows first, in the same transaction. `sample_step_ms` is the spacing between the scan's sampled frames (0 for a still or a single sample). `faces.ScanVersion` is bumped to 2, so existing videos are rescanned once in the background and gain their rows. Down drops both |
| `00111_transcript_filter_version.sql` | `transcripts.filter_version` (`INTEGER NOT NULL DEFAULT 0`) | The worker records the current speech filter version on every outcome. Candidate queries re-run `DONE` transcripts with an older version once. Down drops the column |
| `00112_transcript_summary_speech.sql` | `transcript_summaries` rebuilt (00032 recipe, `NO TRANSACTION`) to allow `SKIPPED` and add `speech_checked` (0 or 1, default 0). The model/state index and RESTRICT FK are recreated | Existing `DONE` summaries are checked once against the speech rule. A `SKIPPED` outcome has empty summary text, empty chapters and a reason, and stays current for its transcript stamp across LLM model changes. Down drops skipped rows and the marker, and restores the narrower CHECK |
| `00114_camera_pair_edge.sql` | Rebuilds `media_edges` to add `CAMERA_PAIR` to the `relationship_type` CHECK | Drops and recreates every view that reads `media_edges` (`v_media_edges_resolved`, the companion views, `preview_clip_candidates` and the version-stack views) and its indexes; the version views list `CAMERA_PAIR` beside `DERIVED_FROM` and `FINAL_EXPORT`. Down converts remaining `CAMERA_PAIR` rows to `DERIVED_FROM`, and drops one that would collide with an existing `DERIVED_FROM` row for the same pair. See "In-camera RAW+JPEG pairs" |
| `00115_companion_camera_pair.sql` | Replaces `companion_edges` (and `companion_nodes` on top of it) | Adds accepted or human-decided `CAMERA_PAIR` edges from a still RAW to a `jpg`/`jpeg`/`heic`/`heif` target, folding the camera JPEG/HEIC under its RAW instead of forming a JPEG-cover version stack. See "Companion files" and "In-camera RAW+JPEG pairs". Down restores the 00089/00114 rule |
| `00116_saved_asset_filters.sql` | `saved_asset_filters` (`id`, `user_id` FK RESTRICT to `users`, `name` CHECK trimmed length 1–80, `query` CHECK byte length <= 2048, `created_at`/`updated_at`), plus index `saved_asset_filters_user_idx` on `user_id` | Saved filters on the Assets page (issue #1421): a named URL filter query string belonging to one signed-in user (view settings — sort, sections, view, row height, stack — omitted client-side). Auxiliary table: deleting a saved filter deletes its row. A user can have at most 100, and names are unique per user ignoring ASCII case: create and rename answer 409 otherwise. Both rules are checked by the API inside the writer transaction, not by the schema, so duplicates saved before the check remain. Down drops the index and table |
| `00117_full_hash_provenance_was_server.sql` | `full_hash_provenance.was_server INTEGER NOT NULL DEFAULT 0` (0/1) | Set when a `SERVER` row goes back to `AGENT` because its node was re-pointed at a file the server has not read: a device move or rebase that changes path, mtime or size, a move detected by fast hash alone, or a same-path match by fast hash alone on a pass that computed no full hash, when the node was `MISSING`, its size or mtime changed, or `workers.fullHashPolicy` is `never` (`MarkFullHashUnverified`). Under `never` this also applies to an unchanged file each time a scan, watch event or metadata refresh reaches `Commit` (the differential sweep's stat-only touch does not). The hash authorises nothing until `internal/rehash` matches it. A scan that contradicts it still versions the node, as for a `SERVER` row, instead of adopting the new hash in place. Down drops the column |
| `00118_user_idp_admin_lost.sql` | `users.idp_admin_lost_at` (`INTEGER`, nullable) | Set when a `source='forward-jit'` user signs in without an admin group (`authz.groups`, or `auth.forward.adminGroups` in mode `both`), cleared when the group is back. While set, `is_admin` does not count for the user's personal access tokens. Down drops the column |
| `00119_server_identity.sql` | `server_identity` (`id` PK CHECK = 1, `server_id` TEXT non-empty) | One row holding the random UUID the agent handshake returns as `serverId`. `db.Open` inserts it on first open and never updates it, so it survives restarts and upgrades and is part of a database backup. An identifier only: nothing authorises on it. Down drops the table |
| `00120_asset_fields_pick.sql` | `asset_fields` rebuilt (00108 recipe) so `field` also allows `pick`; `v_asset_fields_effective` and the `asset_fields_fts_*` triggers recreated; backfills `pick` from `node_metadata` `XMP:Rating` = `-1` (source `embedded`) and from the most recently revised `catalog_annotations.pick` (source `catalog`) | Pick/reject as an asset field (see "Asset fields") |
| `00121_node_origins.sql` | `node_origins` (`node_id` PK -> media_nodes RESTRICT, `kind` `mobile`/`agent`/`browser`/`scan`/`inbox` or NULL, `agent_id` NULL, `created_at`), index on `agent_id`; backfilled from `node_creators` joined with `device_pairing_kind` | Where each file came from (see "Node origins") |
| `00122_inbox.sql` | `storage_locations.inbox` (`INTEGER NOT NULL DEFAULT 0`, 0/1); `inbox_items` (`id`, `file_name`, `path`, `origin_kind` default `share`, `agent_id`, `size_bytes`, `mtime_ns`, `full_hash`, `state` `WAITING`/`HELD`/`FILED`/`DISMISSED`/`FAILED`, `reason`, `candidates_json`, `filed_node_id` FK RESTRICT, `created_at`, `updated_at`); partial unique index on `path` `WHERE state <> 'FILED'` | The inbox (see "Inbox"). Down drops the table and the column |
| `00123_publish_overrides.sql` | `publish_overrides` (`node_id` PK -> `media_nodes` RESTRICT, `action` `PUBLISH`/`UNPUBLISH` or NULL, `pinned` 0/1 default 0, `user_id` NOT NULL -> `users` RESTRICT, `updated_at`) | A person's publish choice for one file (see "Publish overrides"). Down drops the table |
| `00124_reprobe_attempts.sql` | `reprobe_attempts` (`node_id` PK -> `media_nodes` RESTRICT, `size_bytes`, `mtime_unix`, `fingerprint`, `attempts`, `retry_at`, `last_error`, `checked_at`) | `internal/reprobe` records a file it failed to re-read so it is retried with backoff (1 h, doubling up to 7 days) instead of on every pass. A row counts only while `size_bytes`/`mtime_unix` equal the node's and `fingerprint` the prober's; otherwise the node is a candidate at once and `attempts` restarts. Listed and re-queued (`retry_at = 0`) on the Processing page. Auxiliary table: the row is deleted when the node refreshes or the file turns out to have changed, and at the start of a pass when it no longer matches. Down drops the table |
| `00125_node_path_history_origin.sql` | `node_path_history.origin` and `.verified` (both nullable, see `node_path_history` below) | Backfills `origin = 'repath'`, `verified = 1` on rows within 5 minutes before a `repath.applied` event of their location, unless that window holds more rows than the run moved; a node a device created (`node_creators`) is never attributed, since only such a node can have been moved by a device. Then sets `full_hash_provenance` of live Tier-3 nodes back to `AGENT` (`was_server = 1`, re-hash bookkeeping reset) when a path change newer than the row has origin NULL or `agent`; `full_hash` is untouched and `internal/rehash` re-reads the file. Startup logs the count. Down drops the columns; the downgrade stays |
| `00126_downgrade_dormant_legacy_moves.sql` | None (data only) | Applies 00125's `full_hash_provenance` downgrade to the Tier-3 nodes it skipped, those `ARCHIVED`, `TRASHED` or `MISSING`, so restoring one cannot bring back a `SERVER` vouch for a path the server never read. `internal/rehash` re-reads them once they are live. Down is a no-op |
| `00127_user_idp_admin_confirmed.sql` | `users.idp_admin_confirmed_at` (`INTEGER`, nullable) | Last browser request in which a `source='forward-link'` or `'forward-jit'` user asserted an admin group, written at most once an hour. Once older than `authz.adminConfirmMaxAge`, or NULL, `is_admin` does not count for the user's personal access tokens. Current admins are backfilled with the migration time. Down drops the column |
| `00128_inbox_lookup_indexes.sql` | `idx_inbox_items_full_hash` and `idx_inbox_items_agent` | Lookups of `inbox_items` by content hash and by device, for device uploads |
| `00129_published_copies.sql` | `published_copies` (`source_node_id` UNIQUE and `copy_node_id` FK RESTRICT, `path` UNIQUE, `method` `LINK`/`COPY`/`PREVIEW`, `source_hash`, `size_bytes`, `mtime_unix`, `state` `PENDING`/`PUBLISHED`/`REMOVING`/`REMOVED`/`CONFLICT`/`FAILED`, `error`, retry columns) and `publish_dirty` (`node_id`, `created_at`, `generation`) | What the publish reconciler wrote into the exports folder and which groups it still has to look at (`docs/curation.md` 4). Down drops both tables |
| `00130_pairing_client_version.sql` | `device_pairing_seen.client_version` (`TEXT NOT NULL DEFAULT ''`) | The `clientVersion` a paired device sent on its latest handshake, shown on the Companion pairing page. Down drops the column |
| `00131_publish_rules.sql` | `saved_searches.publish_enabled` (`INTEGER NOT NULL DEFAULT 0`, 0/1; 1 only when `shared = 1`) | A publishing collection is a publish rule (`docs/curation.md` 3.4), always shared so everyone can see why a file is public. Down drops the column |
| `00132_event_queue_first_failed_at.sql` | `event_queue.first_failed_at` (`INTEGER`, nullable) | When a re-queued agent event first failed permanently; NULL means the row was never re-queued. The drainer re-checks a re-queued row for newer changes before applying it. Down drops the column |
| `00133_publish_state_view.sql` | View `v_publish_state` (`node_id`, `state` `yes`/`no`/`pending`/`conflict`) over `published_copies`, `publish_overrides` and `publish_dirty` | The publish state behind the asset list's published filter and badge (`docs/curation.md` 7.1). A file with no row is `no`. Down drops the view |
| `00134_publish_adoption.sql` | `published_copies.adopted` (`INTEGER NOT NULL DEFAULT 0`, 0/1) | An automatic export taken over when publishing was turned on. It stays published unless a reject, a manual unpublish or a trash says otherwise, and its file is not refreshed, until an admin applies the rules to existing exports (`docs/curation.md` 9). Down drops the column |
| `00135_edit_versions.sql` | `edit_versions` (`node_id` PK, `original_node_id`, `export_name`, `sequence`; unique on the last three; FKs RESTRICT) | Edits filed from the inbox (see "Edit versions") |
| `00136_published_copy_input_hash.sql` | `published_copies.input_hash` (`TEXT NOT NULL DEFAULT ''`) | What a RAW preview was made from: the RAW file and the metadata written into it. A different value rewrites the preview (`docs/curation.md` 3.3). Down drops the column |
| `00137_finals.sql` | `media_edges` rebuilt to allow `USED_IN`; table `finals` | A finished film and its clips; see "Finals and `USED_IN`" below. Down drops the `USED_IN` edges and the table |
| `00138_retire_candidates.sql` | `retire_candidates` (`node_id` FK RESTRICT, `trigger` `REJECTED`/`USED_IN_FINAL`/`DEVICE_DELETE`, `evidence_json`, `state` `OPEN`/`KEPT`/`UNPUBLISHED`/`TRASHED`/`WITHDRAWN`, `resolved_by` -> `users`, `resolved_at`), one `OPEN` row per node and trigger | The review list (`docs/curation.md` 6). Down drops the table |
| `00139_edit_state.sql` | View `v_edit_state` (`node_id`, `settings_at`, `exported_at`) and partial index `idx_node_metadata_lc_settings` | Files with develop settings or catalog edits, behind `editedNotExported` and `editOutdated`. Down drops both |
| `00140_archive_moves.sql` | table `archive_moves` | The pending removal of a file moved from exports to the archive; see "Archive moves" below. Down drops the table |
| `00141_delete_default_hide_and_review.sql` | `device_pairings.delete_default` also allows `hide_and_review` (column replaced, values kept) | A device can hide deleted files and put them up for review instead of trashing them (`docs/curation.md` 6.3). Down maps `hide_and_review` to `ask` |
| `00142_publish_handover.sql` | `published_copies.handover_note` and `handover_done` (`TEXT NOT NULL DEFAULT ''`) | Where the hand-over of albums from a replaced file to its edit stands, and the node ids already copied to (`docs/curation.md` 4.5). Down drops both columns |
| `00143_resolve_renders.sql` | `resolve_renders` (`agent_id`, `scope_id`, `job_id` UNIQUE together, `timeline_id`, `timeline_node_id` FK RESTRICT, `fast_hash`, `size_bytes`, `rendered_at`, `duration_seconds`, `media_file_paths` JSON) | The Resolve render jobs a snapshot reported; see "Finals and `USED_IN`" below. Down drops the table; films and edges stay |
| `00144_node_locations_suggestion.sql` | `node_locations.suggestion_id` (nullable FK -> `node_location_suggestions`, RESTRICT) | The confirmed suggestion a location was taken from unmoved, so it can be told from a real position; see "Location suggestions". Up fills it for confirmed suggestions whose location is still exactly the proposed point. Down drops the column |
| `00145_rejected_suggestion_gaps.sql` | `node_location_suggestions` data, two partial indexes on its `basis_node_id` and `basis_after_node_id` for `REJECTED` rows | Backfills `rejectedGapSeconds` and `rejectedAfterGapSeconds` into the evidence of rejected suggestions, and points them at the last version of files replaced since (rule 5 of the location suggestions below). Down drops the indexes and the two keys; the rows stay on the last versions. |
| `00146_face_same_person_dismissals.sql` | Auxiliary `face_same_person_dismissals` (`cluster_a`, `cluster_b`, `created_at`; PK `(cluster_a, cluster_b)`, `cluster_a < cluster_b`, `WITHOUT ROWID`, no FK) and an index on `cluster_b` | Remembers "not the same person" for the same-person list (see "Faces"). Down drops the table |
| `00147_camera_pair_analysis.sql` | `face_appearances.moved_by_hand` and the views `v_camera_pair_stills`, `v_{face,clip,ocr}_pair_eligible`, `v_{face,clip,ocr}_raw_stills` and `v_{face,clip,ocr}_inheritance` | A RAW+JPEG pair is analysed once, on the still ([people.md](people.md#rawjpeg-pairs)). The inheritance views answer "whose analysis does this node take" for proxies and paired RAWs. Down drops the views and the column |

### Camera names

`media_nodes.camera_model` (and `upload_camera_model`) hold one name per camera,
not whatever the file says (`internal/cameramodel`, `Names.Name(make, rawModel)`).
The table is the built-in DJI defaults (`PP-101` and `OsmoPocket3` to `Osmo Pocket 3`,
`AC003` and `OsmoAction4` to `Osmo Action 4`, `Mini4 Pro` to `Mini 4 Pro`,
`NEO2` to `Neo 2`; make `DJI` case-insensitive, model exact after trimming) plus the
user's `cameraNames` entries, which are keyed by raw model for any make and override
a default (name equal to camera switches it off). A model with no entry is stored
trimmed.

**Raw key invariant:** `node_metadata` (`source = 'internal'`, `key =
'internal:camera_model_raw'`) holds the file's own model, and the row exists exactly
when `camera_model` differs from it. For any node the raw model is that row's value,
else `camera_model`. Because the raw model is never lost, every edit of the table is
reversible: the camera-name worker (`internal/cameranames`) re-applies the table to
live nodes at startup and after each `cameraNames` save, and removing an entry
restores the raw name.

Every writer applies the table: the scan (`Result.SetCameraModel`, with the file's
make), server uploads (`camera_model` and `upload_camera_model`) and the agent
drainer, plus the inherit-metadata backfill of an empty `camera_model`. A device payload carries no camera make, so for the drainer (and for any
node with no `camera_make`) only user entries apply, never the DJI defaults; the
worker follows the same rule, so it never flips such a node back.

Per-camera settings (`cameraTimezones`, `cameraClockOffsets`) match a node by serial,
then by its raw model, then by its stored model (the file's own key wins, so a rename never switches which configured key applies). A key that is the file's own model
therefore keeps working across renames, and `capture_clock_offset_seconds` is never
touched by a rename.

### Issue #39 (Tier-3 EXIF Fields Migration)
- Promoted `camera_serial` (TEXT) and `lens_model` (TEXT) onto `media_nodes` from `node_metadata` overflow key-values so Tier-3 heuristic spatial-temporal queries can run efficiently in SQL without metadata joins.
- Added partial index `ix_media_nodes_camera_time ON media_nodes(camera_serial, captured_at_unix) WHERE camera_serial IS NOT NULL`.
- Added migration `00002_tier3_camera_fields.sql`.
- Added `ListTier3Candidates` query in `internal/db/queries/media_nodes.sql`.

### Issue #132 (index-suffix `filename_stem` matches capped below auto-accept)
- `internal/graph.FilenameStemResolver` requires a live, bare parent for matches that depend on
  stripping an index suffix. The index forms are `-N` and ` N` (one or two digits) and `(N)`
  (any digit count). These matches are capped at `0.89`, below Tier 2's `0.90` auto-accept
  threshold, unless corroborated by another resolver. Pairs that share a ` N` basename
  (case-insensitive, excluding the extension and trailing role suffixes) use ordinary direction
  and scoring because they retain the same number. Role suffixes (`_edit`, `_edit_N`, `-edit`, `_proxy`,
  `_vN`, ` copy`, and the editor markers `_panorama`, `_pano`, `-pano`, `_upscale`, `_upscaled`,
  `_hdr`, `-hdr`, `-enhanced`, `-enhanced-nr`, `-enhanced-sr`, `-enhanced-rd`; stacked ones such as
  `-HDR-Pano` are stripped one at a time) can match on the shared stem. The file carrying the marker
  is the child, the bare file the parent. `docs/contract/fixtures/filename_stems.json` lists the
  expected stem per file name; branchdam-agent's port of `naming.Stem` is tested against it.
- A Google Pixel's RAW+JPEG pair (`PXL_*.RAW-01.COVER.jpg`, `.RAW-01.MP.COVER.jpg`, `.RAW-01.jpg`,
  `PXL_*.RAW-02.ORIGINAL.dng`) shares one stem: for names starting `PXL_`, a trailing `.RAW-NN`
  with an optional `.COVER`, `.ORIGINAL`, `.MP` or `.MP.COVER` is dropped before the index/role
  markers, and counts as no suffix (not an index). The resolver proposes the DNG as parent of the
  JPEG as `CAMERA_PAIR` (see "In-camera RAW+JPEG pairs"), the type the server stores for the
  Android app's pair edge, so a pair the phone already linked gets no second edge. Normal Tier-2
  scoring applies.
- At startup, a batched backfill updates stored non-NULL stems to the current normalization.
- Migration `00006_downgrade_index_suffix_stem_edges.sql` is the matching one-time data correction
  for historical edges. `CONFIRMED`/`REJECTED` rows are never touched, migrations included.

### DJI filename-stem pairing

DJI `.lrf` proxies and qualifying same-directory `.srt` telemetry link under their video
with `PROXY_OF`. DJI slow-motion audio uses a separate rule. When a video and an `.aac`
share a normalized stem and directory, the video is the parent and the audio is the child,
regardless of arrival order. The Tier-2 `DERIVED_FROM` edge scores `0.90` with
`audio_companion: true` in the evidence and no camera-model boost. The usual index-suffix
direction and confidence limits still apply. The audio remains eligible for its own
transcription because it can hold the clip's only sound.

### Cross-set frame stem exclusion

- `internal/graph.FilenameStemResolver` emits no candidate when both nodes are camera
  frame-set members by the folder rule (`naming.FrameSetMember`, covering `TIMELAPSE_NNNN` and
  `PANO_NNNN` in `NNN_NNNN`, `<kind>_<model>_<NNN_NNNN>`, or `<model>_<NNN_NNNN>` with a
  matching `<kind>` ancestor folder inside the storage location) and their set folders differ.
  A frame and a file outside any set folder (such as a developed export) still match as usual.
- At startup, `internal/graph.RetireCrossSetStemEdges` runs once (guarded by
  `worker_fingerprints` key `graph_cross_set_stem_retire`) to set `is_active = 0` on existing
  `filename_stem` edges in `NEEDS_REVIEW` or `AUTO_ACCEPTED` that meet the same predicate,
  recomputing both endpoints' `graph_status` without touching `CONFIRMED`/`REJECTED` rows.

### XMP sidecar stem exclusion

- `FilenameStemResolver` skips pairs with an XMP sidecar at either endpoint. It checks both
  `file_ext` and the filename suffix so an agent rebase with stale extension metadata is covered.
  The `project_sidecar` resolver links the XMP companion.
- At startup, `RetireXMPStemEdges` uses the `worker_fingerprints` key `graph_xmp_stem_retire`.
  It deactivates active `filename_stem` edges in `NEEDS_REVIEW` or `AUTO_ACCEPTED` with an XMP
  endpoint and a JSON string at `$.filename_stem.filename_stem`, the graph engine's nested
  evidence. Each batch recomputes both endpoints' `graph_status`. Human `CONFIRMED` and
  `REJECTED` edges, edges without an XMP endpoint, and flat agent evidence are outside the
  predicate.

### In-camera RAW+JPEG pairs

A camera that shoots RAW+JPEG writes two originals for one shutter release. The edge between them
is `CAMERA_PAIR`, from the RAW (source) to the camera's `jpg`/`jpeg`/`heic`/`heif` (target). It is
not an export and never authorizes pruning: the JPEG cannot be reproduced from the RAW, so no prune
or verified-ancestor query lists the type (`TestPlanNeverPrunesACameraJPEGOfAnArchivedRAW`).

`graph.isCameraPair` decides it, in `inferNodeRelationship`, for the filename-stem, XMP
document-id and Tier-3 heuristic resolvers alike: the parent is a still RAW (`mediatype.IsRaw`),
the child a jpg/jpeg/heic/heif, both in the same directory, neither name carries an index or role
suffix, both have the same non-empty `camera_model`, their capture times differ by at most one
second, and the child's `EXIF:Software` / `XMP:CreatorTool` names no editor from `editorSoftware`.
A pair that fails keeps `FINAL_EXPORT`. Confidence and auto-accept follow the normal Tier-2 rules.
Pixel pairs satisfy the same rule; there is no Pixel special case.

The agent drainer stores an `android_camera_pair` edge sent as `DERIVED_FROM` as `CAMERA_PAIR`
(`docs/agent-api.md`). `graph.RetypeCameraPairEdges`, a startup pass with the fingerprint
`graph_camera_pair_retype`, rewrites active machine-written `filename_stem` `FINAL_EXPORT` or
`DERIVED_FROM` edges that satisfy the rule, and `android_camera_pair` `DERIVED_FROM` edges, to
`CAMERA_PAIR`, then recomputes `graph_status` on both endpoints. `CONFIRMED`/`REJECTED` edges keep
their type; where a `CAMERA_PAIR` row for the pair already exists, the old edge is deactivated.
An edge that runs still -> RAW (the still resolved first) has its source and target swapped in place,
keeping its id and review state, so `CAMERA_PAIR` always runs RAW -> still. When that swap, or the
revive of an inactive reversed `CAMERA_PAIR` row, would close a cycle of active edges, the edge is left
as it is and the cycle is logged at warn. The fingerprint is
versioned (now `2`), so databases that ran the earlier pass re-run it to reorient such edges.

Where the type counts: tag lineage, people lineage and location inheritance follow it as they
follow `FINAL_EXPORT`; accepted `CAMERA_PAIR` edges from a still RAW to a `jpg`/`jpeg`/`heic`/`heif`
fold the camera JPEG/HEIC under the RAW as a companion (00115) instead of forming a JPEG-cover
version stack. It is not an export
for the "edited, not exported" filter, and a camera JPEG is a face-scan original, not an export.
It is not in `pipeline.ValidParentRelationships`, so inherit-metadata does not stamp a
`DerivedFrom` from the RAW into the camera JPEG.

### Timelapse and panorama frame sets

`media_edges.relationship_type` is one of `DERIVED_FROM`, `FINAL_EXPORT`, `PROXY_OF`,
`PROJECT_SIDECAR`, `DUPLICATE_OF`, `FRAME_OF`, `CAMERA_PAIR` and `USED_IN` (see
"Finals and `USED_IN`" below). `FRAME_OF` runs from a set's first frame
(source) to each other frame (target). It never authorizes pruning and copies no tags.

`internal/graph.FrameSetResolver` (Tier 1, `frame_set`) writes these edges:

- A frame is a `.jpg`, `.jpeg` or `.dng` that `naming.FrameSetMember` matches: a `TIMELAPSE_NNNN`
  or `PANO_NNNN` file in its `NNN_NNNN` card folder, in the `<kind>_<model>_<NNN_NNNN>`
  folder an upload renders, or in an unprefixed `<model>_<NNN_NNNN>` folder with an ancestor
  folder inside the storage location named for that kind (`timelapse` or `panorama`).
- A set is the frames of one kind in one directory of one storage location. The first frame is
  the lowest number among its `ACTIVE`/`HIDDEN` frames; a DNG wins over a JPG of the same number.
  A set of one gets no edges.
- Edges are `AUTO_ACCEPTED`, with evidence
  `{"frame_set":{"kind":"timelapse","folder":"001_0189","frames":N}}`. An existing
  `FINAL_EXPORT` on the same pair (the stem match of a DNG and its JPG) does not hold one back.
- It runs when a node is ingested or rebased. A lower-numbered frame arriving later moves the
  set: the old edges are deactivated (`is_active = 0`) and new ones written in one writer
  transaction.
- A `CONFIRMED` or `REJECTED` edge is never changed. A rejected frame, and any later version of
  that file, stays out of the set. A confirmed frame is never elected first; if a new first
  frame takes over the set, the person's edge stays and the frame also joins the new one.

`internal/graph.FrameSetResultResolver` (Tier 3, `frame_set_result`) links a set to what the
camera rendered from it, with a `FINAL_EXPORT` edge from the first frame (source) to the result
(target). `FINAL_EXPORT` never authorizes pruning: the result is a camera original. For the same
reason, trashing any frame of the set (its head, or a frame whose active `FRAME_OF` edge points
at that head) with `keepExports=false` leaves a set's rendered result in place, whether
the edge is `AUTO_ACCEPTED` or `CONFIRMED` and even when another automated resolver (such as
`heuristic_spatial_temporal`) wrote the `FINAL_EXPORT` row. Any reviewed non-manual `FINAL_EXPORT`
whose target matches the candidate rules below is spared, not only the single pair
`frame_set_result` selects (for example, an export of the first frame taken by the same camera
within the result window). A `FINAL_EXPORT` a person creates by hand (`resolver = 'manual'`),
including over the same pair, cascades like any other.

- A candidate is a video for a timelapse, or a still for a panorama, that is not itself a frame
  or a proxy. It has the set's camera serial (the model when either side has no serial), and its
  corrected capture time lies between the first frame's and 10 minutes after the last frame's
  (`time_match: "utc"` in the edge evidence).
- A second rule, `time_match: "camera_clock"`, covers a DJI video whose UTC time is off because the
  frames' zone-less EXIF time was read in a wrong zone. It applies when the first frame's capture
  time came from a zone-less EXIF tag (`exif_local`) and the candidate's name is
  `DJI_<yyyymmddhhmmss>_<NNNN>_D.<ext>`. The name's time and the frames' EXIF time are both the
  camera's own clock, so they are compared as wall-clock times: the candidate matches when its name
  time lies between 5 seconds before the first frame's wall time and 10 minutes after the last
  frame's. Each frame's wall time is its stored instant shown in its own `internal:capture_tz`
  (frames of one set can resolve different zones). The camera check above still applies, with the
  canonical camera model.
- Confidence starts at `0.70`. `+0.20` when the counter of a DJI name
  (`DJI_<yyyymmddhhmmss>_<NNNN>_D.<ext>`) equals the second number of the set folder
  (`001_0189` gives `0189`; an unverified guess about DJI's numbering), and `+0.05` when it was
  captured within 60 seconds after the last frame. So only a counter match is `AUTO_ACCEPTED`.
- A set gets one edge: highest confidence, then smallest time gap to the last frame, then lowest
  node id. A better candidate, or a new first frame, deactivates the resolver's earlier edge.
- It runs when a video or a non-frame still is ingested or rebased, and when a set is formed or
  grows, so the files may arrive in any order.
- A `CONFIRMED` `FINAL_EXPORT` from the set to a file of the result's kind settles the set. A
  `REJECTED` pair is not proposed again. Both are read from every frame of the set's directory,
  so they hold when the first frame changes, goes missing or is replaced.

#### Frames ingested without their set folder

`FrameSetResolver` also has a fallback for loose frames, such as `2026/08/TIMELAPSE_0001.JPG` and
`TIMELAPSE_0001_1.JPG` (a clash rename). It guesses, so its sets go to the review queue.

- A candidate is a `.jpg`, `.jpeg` or `.dng` named `TIMELAPSE_NNNN` or `PANO_NNNN`, with or without
  the `_N` clash suffix, whose parent folder is not a set folder (`NNN_NNNN`,
  `<kind>_<model>_<NNN_NNNN>`, or `<model>_<NNN_NNNN>` under a matching `<kind>` ancestor
  inside the storage location). It needs a capture time and a camera serial or model.
- Candidates of one kind in one directory, from one camera (serial, or model when there is no
  serial), form a chain ordered by capture time (clock corrections applied).
- A new set starts where the frame number drops back to 0001 (including a second, later 0001 of the
  same file type, as after an aborted start), or the gap to the previous frame is
  more than 10 minutes or more than 5 times the chain's median gap. Gaps of zero (a DNG and its JPG,
  two shots in one second) do not count towards the median.
- A set needs at least 3 frame numbers. Its first frame is the earliest live one.
- Edges are `NEEDS_REVIEW` at confidence 0.85, resolver `frame_set_flat`, so the frames fold under
  the first one only once confirmed. The folder rule's human review rules apply.
- It runs on ingest, and a full rescan groups frames that are already indexed. A differential sweep
  skips unchanged files, so it does not.
- The fallback only retires its own unreviewed edges, and rewrites its own or a retired folder
  rule edge (below). It never changes an active folder rule edge or a `CONFIRMED`/`REJECTED` one.
- When frames leave their set folder but keep their node rows, the folder rule retires their
  edges. The fallback then proposes a pair again if its row is an unreviewed `frame_set` row that
  is inactive or retired in the same pass: `NEEDS_REVIEW`, 0.85, `frame_set_flat`. This lowers
  the row's confidence from 1.0, the one deliberate exception to "confidence only ever goes up"
  (`ReproposeRetiredFrameEdge`): the folder that justified 1.0 is gone.
- A loose set gets no rendered-result link: `frame_set_result` needs a set folder. The face,
  text and smart-search workers already skip its frames while the edges wait for review.

### Stitched panorama source frames (`panorama_frames`)

A stitcher names a panorama after one of its shots, and a catalog or sidecar links only that one.
`internal/graph.PanoramaFramesResolver` (Tier 3, `panorama_frames`) proposes `DERIVED_FROM` edges
from the panorama to the rest of its source frames (#1334).

- **Panorama:** a still image export (not a camera RAW) whose file name without its extension ends,
  case-insensitively, in `_panorama`, `-pano`, ` panorama` or `_pano` (`panoramaMarkers`).
- **Anchors:** the parents of the panorama's live `DERIVED_FROM` edges that are not `REJECTED`,
  whichever resolver made them except `panorama_frames` itself (its own edges are never anchors, even
  a confirmed one). With none, the one live node whose filename stem equals the
  panorama's name without the marker (`ByFilenameStem`; zero or several matches give no anchor).
  No anchor, no candidates.
- **Run:** from each anchor, walk its neighbours in corrected capture-time order, both ways. A frame
  counts if it is a live still in the anchor's directory and storage location, from the same camera
  (the serial when both have one, else the same non-empty model), and not itself a panorama. Each
  step is at most 15 s from the previous frame, the run spans at most 3 minutes, and it holds at
  most 40 frames, the anchor included.
- **Edge:** one `DERIVED_FROM` per frame except the anchors, `NEEDS_REVIEW` at confidence 0.80. That
  is deliberately below the Tier-3 auto-accept threshold (0.85), so every frame waits in the audit
  queue. Evidence: `match: "panorama_frames"`, `anchor_node_id`, `capture_delta_seconds` (to the
  anchor), `sequence_index` (0-based position in the run) and `run_length`.
- **Re-resolution:** the panorama is resolved again when an anchor appears, so frames are proposed
  without a rescan: after the agent drainer applies an `EVENT_EDGE_ATTACHED` onto a panorama, and
  after `POST /api/v1/edges/{id}/confirm` (and the MCP `confirm_edge`) confirms a `DERIVED_FROM`
  edge into one.
- A frame edge a person rejected is never proposed again (edge review precedence).

### Phase 7 (#53): `remote_sync_state`'s first write path
- `remote_sync_state` is no longer DDL-only. Phase 7 landed its first write path (#53): the query surface + `internal/sync` push state machine — idempotent on the `(node_id, remote)` PK, per-remote-scoped, with an atomic claim.
- Plus the `ListLiveNodesForSync` enqueue source (#55) and the `ListRemoteSyncStateByNode` sync-status read (#156).
- No schema migration was needed — the table already existed in `00001_init.sql`.

### Issue #61 (TTL Cache Pruning Engine)
- No migration — eligibility is expressible against the existing schema (`full_hash`'s length
  `CHECK`, `lifecycle_state`, `storage_locations.tier`/`prunable`). TTL itself is config-only
  (`StorageLocation.CacheTTLHours`), not a column — `prunable` alone was already plumbed
  end-to-end (config → DB → both storage DTOs → `StorageHealthPage.tsx`) but had no TTL semantics
  before this issue gave it one.
- Added `ListPrunableNodes` in `internal/db/queries/media_nodes.sql`: a Tier-1 `ACTIVE` node past
  its TTL (`mtime_unix`, not `last_seen_at`) is eligible only if a *live*
  (`lifecycle_state IN ('ACTIVE','HIDDEN')`) ancestor — walked via `media_edges` target→source,
  `REJECTED` edges excluded — on a `TIER3_MASTER_ARCHIVE` location has a non-NULL, 64-length
  `full_hash`. (Since tightened: only `CONFIRMED`/`AUTO_ACCEPTED` edges of the cache types
  `PROXY_OF`/`DERIVED_FROM`/`DUPLICATE_OF` are walked, every node on the walk must be `ACTIVE` or
  `HIDDEN`, and project files, `.xmp` sidecars, DJI `.srt` sidecars and `.aac` files are never
  candidates. `ListVerifiedTier3Ancestors`,
  `Execute`'s re-check, walks the same way.) Uses `length(full_hash) = 64` instead of a `GLOB` hex check — see the sqlc risk
  section above for why.
- Added `internal/prune` (`Plan`/`Execute`): `Execute` is `storage.Guard.Remove`'s first real
  production caller, gated by `Guard.CheckWrite` before every deletion. Purged nodes are marked
  `MISSING`, never deleted, matching the "rows are never deleted" invariant.
- Added `POST /api/v1/prune` — admin-gated automatically (`auth.RequireAdmin` gates by HTTP
  method, not per-route), dry-run by default (`execute` must be set explicitly to purge).
- **Follow-up (TOCTOU Safety):** `Execute` re-verifies eligibility inside the delete's own transaction
  (`ErrNoLongerEligible` if the DB-side Tier-3 ancestor lost its verified hash since `Plan` -- since #505 that includes a hash that is no longer server-computed per `full_hash_provenance`), and
  additionally `os.Lstat`s the candidate file immediately before `guard.Remove`, aborting with
  `ErrFileChangedSincePlan` on an `(mtime, size)` mismatch against what `Plan` recorded. The candidate
  row is re-read in that final check too: it must still be `ACTIVE` at the planned path with the
  planned size and mtime (`ErrNoLongerEligible` otherwise, so a renamed or trashed candidate is left
  alone), and the `MISSING` write is conditional on the same row (it also accepts `MISSING`, in case
  a watcher recorded the unlink first). A file already gone on its own is not an error: the node
  still lands in `MISSING`, but the result reports `gone` with `purged: false`, so it is not counted
  as a purge or as reclaimed bytes.

## Asset full-text search (migration 00045)

`media_nodes_fts` is an FTS5 contentless-delete table keyed by the node's integer
`id` (`rowid`). It stores tokens for `file_name`, `relative_path` and `meta`,
without duplicating the original text. `v_media_nodes_search` assembles the text
for backfill and trigger maintenance. Relative paths omit the storage location's
root and leading separator; paths outside that root retain their stored value.

`meta` combines the promoted `media_nodes.camera_model` and `lens_model` with
tags, annotation text, locations, places, people and values from
`node_metadata`. The `searchable_metadata_keys` table selects metadata keys
across all sources. Migration 00066 seeds these keys.

`transcript_fts` (migration 00073) is a second FTS5 table for spoken words, one
row per transcript node (`rowid` = `media_nodes.id`, text = the node's
segments joined with spaces). One row per node, not per segment: `q` ANDs its
terms, and FTS5 cannot match them across a node's rows. Triggers on
`transcripts` rebuild the row from the node's segments once per transcript
write; a delete trigger on `transcript_segments` removes it and an update
trigger rebuilds it, so an in-place correction cannot leave stale words
indexed. Keeping it out of
`media_nodes_fts` means the metadata, tag and annotation triggers cannot drop
transcript text; `q` searches both indexes and joins a transcript hit to its
node ([transcription.md](transcription.md)).

`ocr_fts` (migration 00075) is the same shape for on-screen text: one row per
scanned node (`rowid` = `media_nodes.id`, text = the node's `ocr_lines`
joined with spaces). Triggers on `ocr_scans` rebuild the row from the lines
once per scan write; a delete trigger on `ocr_lines` removes it and an update
trigger rebuilds it. The handler merges OCR and transcript hits into the
asset list's single match parameter, so `q` finds either without a second
filter ([ocr.md](ocr.md)).

| Keys | Contents |
|---|---|
| `EXIF:Make`, `EXIF:Model` | Camera make/model |
| `EXIF:LensModel` | Lens |
| `EXIF:DateTimeOriginal` | Raw capture date/time |
| `project_name`, `timeline_name` | Project/timeline names, when present |
| `XMP:Subject`, `XMP:HierarchicalSubject`, `IPTC:Keywords` | Embedded keywords |
| `EXIF:ImageDescription`, `EXIF:Artist`, `EXIF:Copyright` | Removed by 00067: search reads the effective title, caption, creator and copyright from `v_asset_fields_effective` instead, so an overridden file value no longer matches |

Camera model normally lives in the promoted column. Project and timeline
names enter the index when supplied in `node_metadata`.

To add a key, register it and re-index the nodes that already carry it in the
same migration transaction. The metadata triggers handle subsequent writes.

```sql
INSERT INTO searchable_metadata_keys (key) VALUES ('EXIF:Example');
INSERT OR REPLACE INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search
WHERE rowid IN (SELECT node_id FROM node_metadata WHERE key = 'EXIF:Example');
```

To remove a key, delete it from `searchable_metadata_keys` and run the same
re-index statement with that key in the same migration transaction. Changes to
the key table do not refresh existing FTS rows, so run the statement after both
removing and re-registering a key.

Migration 00045 is a narrow exception to the no-triggers rule: triggers maintain
only this derived search index, never lifecycle, lineage or audit timestamps.
Node inserts, relevant column updates and deletes update the index; selected
metadata inserts, updates (including key/node changes) and deletes reindex the
affected nodes. Storage-root changes also refresh relative paths. All updates
share the writer's transaction, so a rollback also rolls back the search index.
The migration backfills existing nodes and its Down removes all search objects.

The `unicode61` tokenizer folds case and diacritics, with `%` retained as a
token character to preserve literal filename searches. Underscores separate tokens,
so `q=0001` matches `DSC_0001.ARW`. Prefix indexes cover
lengths 2, 3 and 4 (other prefix lengths still work). FTS5 is required:
all Go build/test/vet entry points use `-tags sqlite_fts5`, golangci-lint sets
`build-tags`, and the shared Go CI workflow receives the tag through
`.github/ci-prebuild.sh` and `GITHUB_ENV`. `TestFTS5CompiledIn` deliberately fails
when tests are built without the tag.

### Asset API `q` and sorting

`GET /api/v1/assets?q=sony` searches filenames, relative paths and the selected
metadata. Each token is quoted (embedded quotes doubled)
and suffixed with `*`; terms combine with `AND`. User input never becomes FTS5
operators: `NEAR`, `-`, quotes and `*` are literal input to the tokenizer.
Punctuation, including underscores, separates tokens except for the literal `%`
token character. Empty/whitespace `q` disables search. The maximum is 256 characters.

An exact `node_uuid` (case-insensitive for ASCII UUIDs) also matches. `%` and `_` are not
wildcards. Existing structural filters combine with search and the total uses
the same predicate as the result list. Default lifecycle/supersession exclusions
are unchanged.

With `q` and no `sort`, results use ascending FTS5 `rank` (the default bm25 score;
lower is better), with exact UUID matches
after FTS hits. Equal scores use `id DESC` for stable pagination. An explicit
`sort=newest` or any other allowed sort overrides relevance; without `q`, the
default remains `id DESC`.

### Embedded keywords, rating and label

The probe stores the file's own keyword lists (`XMP:Subject`,
`XMP:HierarchicalSubject`, `IPTC:Keywords`, see `probe.KeywordKeys`) in
`node_metadata` as a JSON array of strings, so a keyword with a space stays
one keyword. Rows written before 00057 hold the old `fmt.Sprint` form
(`[a b c]`) and are still searchable word by word. Background sweeps skip
unchanged files, so existing files are re-probed into the JSON form, and gain
`XMP:HierarchicalSubject`/`IPTC:Keywords` rows, only on a manual (full) scan
of their storage location (`POST /api/v1/scan`); run one per location after
upgrading. `probe.ParseKeywords` reads both forms and
returns nothing for the old one, whose boundaries are lost. Since 00059 the
keywords feed the FTS `meta` column, so `q` matches them.

`GET /api/v1/assets` also filters on the effective rating (`minRating`,
1 to 5) and label (`label`, case-insensitive) from `v_asset_fields_effective`
(see "Asset fields": a user's value outranks the file's `XMP:Rating`/`XMP:Label`),
and on `media_nodes.captured_at_corrected_unix` (`capturedFrom`/`capturedTo`, RFC 3339
instants, half-open; a node without a capture time never matches a range). Capture
time sorting uses the same corrected value.
These are `EXISTS` checks on `asset_fields`' unique key, the same shape as
the tag, person and location filters, so rating and label are not copied onto
`media_nodes`.
`undescribed=true` keeps assets with no `asset_annotations` row of kind
`description` from any source (a note does not count); it is a `NOT EXISTS`
check on the same table, applied on every list path.

`hasMetadataConflicts=true` keeps assets with at least one recorded difference
between embedded and sidecar metadata. Run a full scan of each storage location
after upgrading to populate conflicts for previously indexed assets.

`editedNotExported=true` and `editOutdated=true` read the `v_edit_state` view:
one row per live file with edit settings. `settings_at` is the newest of
`catalog_annotations.edited_at` and the date of an XMP sidecar holding
LightCraft's `lc:settings` (`node_metadata`
`internal:lc_settings_at`, the sidecar's mtime; the settings are not stored).
`exported_at` is the newest mtime of a live file linked from the node, or from
its `CAMERA_PAIR` partner, by an active `FINAL_EXPORT` or `DERIVED_FROM` edge
whose `review_state` is not `REJECTED` (so `NEEDS_REVIEW` counts as an export),
following `superseded_by` to the current version. branchDAM's own published
copies are no export. `editedNotExported` keeps files with no export,
`editOutdated` those whose settings are newer than the newest export.
`GET /assets/{id}/publish` returns the same two states as `awaitingExport` and
`outdated`. The asset
detail lists the edit state as `catalogEdits` (`app`, `editedAt` in unix
seconds, raw `tools`), one entry per catalog row with `edited_at` set, most
recently changed first.

`pick=pick|reject` (repeatable for any-of) keeps nodes whose effective `pick`
field (see "Asset fields") has one of those values; nodes with no value, or
`none`, match neither. The `flag` facet counts the same values. Setting `pick`
writes no sidecar: nothing writes `lc:flag` yet.

`minQuality` (1 to 100) and `sort=quality` read the `internal` `quality:score`
row the smart-search worker writes ([smart-search.md](smart-search.md#quality-scores))
through the same `EXISTS` shape on `node_metadata`; an unscored node never
matches `minQuality` and sorts last.

### Capture time extraction and sources

`probe.capturedAt` resolves `media_nodes.captured_at_unix` using a fixed
precedence list (first hit wins) and records which tag class produced it in
`node_metadata` (`source = 'internal'`, `key = 'internal:capture_time_source'`):

1. `Composite:SubSecDateTimeOriginal` with an explicit offset (`exif_offset`).
2. `EXIF:DateTimeOriginal` + `EXIF:OffsetTimeOriginal` (`exif_offset`).
3. `XML:CreationDateValue` with an offset (Sony XAVC NRT XML, `sony_xml`), then
   `QuickTime:CreationDate` / `Keys:CreationDate` with an offset (Apple, `keys`).
4. `XMP:DateTimeOriginal` / `XMP-exif:DateTimeOriginal` (`xmp` when an offset
   is present; `exif_local` when zone-less, parsed as UTC).
5. `EXIF:DateTimeOriginal` without an offset, parsed as UTC (`exif_local`), then
   corrected to the zone it was taken in (see below).
6. `QuickTime:CreateDate`, falling back to `QuickTime:MediaCreateDate`, parsed
   as UTC, skipping `0000:00:00 00:00:00` and pre-1990 dates (`quicktime_utc`).
   When `QuickTime:AndroidVersion` or `QuickTime:AndroidModel` is present and
   `QuickTime:Duration` is positive, the duration rounded to whole seconds is
   subtracted to correct end-of-recording container timestamps
   (`quicktime_utc_end`).

A file with none of these (an upload only; a scan leaves `captured_at_unix`
empty) is dated by the upload engine: the client's `X-Capture-Timestamp`
(`client`), else a date in a known camera or messenger file name
(`filename`, zone resolved like `exif_local`), else the upload time
(`upload_time`). An embedded time always outranks all three.

A sidecar capture time takes precedence when it supplies an offset or the
embedded time has no known offset. When either timestamp lacks an offset,
the probe compares their recorded wall times to detect a conflict.

### Setting a capture time by hand

A person can type the capture time of one asset (scans, messenger images, a
wrong file from a right camera): `PUT /api/v1/assets/{id}/capture-time` with
`{"capturedAt": "<RFC 3339 with offset>"}`. It sets `captured_at_unix` and
`capture_utc_offset_min` (from the offset in the request), sets
`capture_clock_offset_seconds` to 0 and records source `user` ("Set by hand").
The time and source it replaced are kept in `internal:capture_time_previous`
and `internal:capture_time_previous_source`; a second edit keeps the first
memory. `DELETE` on the same path restores them (the clock offset comes from
the camera again) and removes the `user` source. Times before 1826 or more
than a day ahead are refused with 422; devices get 403 and the change writes a
`capture_time.set` / `capture_time.reset` audit event.

A node whose source is `user` is never changed by a re-probe, a rescan, the
capture-time zone backfill, the upload fixer or a camera clock offset: every
writer of `captured_at_unix`, `capture_clock_offset_seconds` and
`capture_utc_offset_min` skips it in SQL, and the probe's own source row does
not overwrite it (`pipeline.reconcileAllMetadata`).

After the change an upload the engine placed (it has the naming marker, see
"Fix dates and folders of uploads" in `docs/operations.md`) moves to the folder
of the new time with its companions, through the same helper
(`uploadrefile.Runner.MoveNode`). The response carries `moved`, `filePath` and
a `moveNote` when the move was refused or failed; a failed move leaves the new
date saved and the file where it was.

The probe records differences in rating, label, keywords, title, description,
capture time and GPS as pairs of `node_metadata` rows with `source = 'internal'`.
`internal:conflict:<key>` holds the embedded value and
`internal:conflict-sidecar:<key>` holds the sidecar value.

`pipeline/commit.go` (`reconcilePromotedColumns`) overwrites `captured_at_unix`
whenever a freshly probed value differs ("overwrite-on-differ"), so existing
rows with a `NULL` or stale `captured_at_unix` are repaired on the next full
scan without a backfill migration.

A zone-less time (`exif_local`) is then read in a zone chosen by the node's own
GPS (a `0, 0` position counts as none), the camera's `cameraTimezones` entry, geotagged neighbours shot alongside or `metadata.defaultTimezone`, in that
order, and `captured_at_unix` holds the real instant. Two more `internal`
`node_metadata` rows record the choice: `internal:capture_tz` (an IANA name,
`UTC` when nothing else applies) and `internal:capture_tz_source` (`gps`,
`camera`, `neighbours` or `default`). When a file fell back to `default` before its
geotagged neighbours were located, the geotag worker (gated by `metadata.autoLocation`)
automatically re-resolves it once trustworthy first-hand neighbours exist, expires
stale pending proposals referencing it, re-resolves its edges, and re-runs location
suggestions. A node that has no `capture_tz` row still holds the wall time read as UTC;
the `CAPTURE_TZ_BACKFILL` job fixes those (and re-applies changed settings). Details:
[configuration.md](configuration.md) "Capture-time zones".

### Local capture offset

`media_nodes.capture_utc_offset_min` is the UTC offset, in minutes, of the wall clock where and when the
shot was taken. `captured_at_unix` and `captured_at_corrected_unix` stay instants, and every sort keeps
using them; the offset only says what a person there would have read, so a clip shot at 05:22 in East
Java (UTC+7) groups on its own date for a viewer in Germany. `NULL` means nothing says where it was
shot (the API omits `captureUtcOffsetMin`; `0` is a real offset). The first step that yields a value
wins (`internal/captureoffset`, `Resolve`):

1. the zone at the node's own first-hand position (its EXIF GPS or its own DJI `.srt` fix, the sources
   `pipeline.ChooseCaptureZone` accepts, via `internal/tz`), at the corrected capture instant, so a
   daylight-saving change is read at the moment of capture;
2. the recorded `internal:capture_tz` zone of an `exif_local` node, at the instant (the unconfigured
   `UTC` default is no evidence and is skipped);
3. the offset the file itself states (`exif_offset` and the QuickTime `keys` source, recorded as
   `internal:capture_file_offset_min`), unless a `cameraClockOffsets` entry applies to the node (an
   offset was needed, so the camera's own zone is not trusted);
4. geotagged neighbours: live nodes with a first-hand position whose corrected instant is within 6
   hours, used only when at least 2 files exist and the zones at their own positions all give the
   same offset. A node with an uploader uses that uploader's neighbours when it has any, else
   everyone's. Neighbours are read grouped by `(same_uploader, lat rounded to 2 decimals, lon
   rounded to 2 decimals)`, each row carrying a real file's position from the group, its file count,
   and its earliest and latest corrected instants (both checked so a daylight-saving change inside
   the window counts as a disagreement). At most 200 groups are read (the uploader's first, then
   nearest in time); when more exist the read counts as not all agreeing, since a disagreeing one
   may be hidden, unless the uploader's own set was read whole (the omitted row belongs to another
   uploader).
   A neighbour's stored offset never counts, so two nodes without a position cannot lend each other one;
5. otherwise `NULL`.

Ingest (`pipeline.commit`, the agent `node-created` drain) resolves steps 1 to 3 from the
database in the writer transaction; the Immich export node is queued for the pass. A node's own
position is its EXIF fix, else its DJI `.srt` fix (`v_node_first_hand_position.priority`). The `internal/captureoffset` worker resolves the rest without file
I/O, in small writer transactions, from `pending_capture_offset`: the geotagger (a `dji_srt` fix added or
removed), the camera clock projection, the capture-time zone backfill and ingest queue a node, and a
node that gains a position queues the position-less nodes within 6 hours. The worker deletes a node's
queue row before resolving it and queues nothing itself, so a node whose offset stays `NULL` is visited
once per queueing, never in a loop. It also queues every dated node still `NULL` at startup. Probe version
8 re-reads existing files so `internal:capture_file_offset_min` reaches them.

Day, month and year groups (`v_node_date_groups`, `GET /api/v1/assets/groups` and the list behind it)
bucket a node by its own offset when it has one and by the caller's `tzOffsetMin` otherwise. With
`groupBy` the list orders by that bucket first, then by instant, so a group is a contiguous run of the
list (the group's `offset` and the count agree) even though the offsets make days interleave in capture
order. Without `groupBy` the sort is unchanged.

### Video perceptual hash extraction and source

Video nodes (`mediatype.IsVideo`) also populate `media_nodes.phash` when
`workers.perceptualHash` is enabled (`probe.ExtractVideoPHash`). `ffmpeg`
samples one frame at 10% of the probed duration (falling back to the poster
seek offsets `"1"` then `"0"`), rejects near-uniform frames (all-black
lead-ins, fades, or solid slates), and records the source in
`node_metadata` (`source = 'internal'`, `key = 'internal:phash_source'`):

- `video_frame@<ms>`: timestamp in milliseconds of the frame that produced
  `media_nodes.phash`.
- `video_frame@unavailable`: `ffmpeg` was available and ran, but no usable
  non-uniform frame could be decoded (for example, unsupported camera-original
  RAW video such as `.braw`/`.r3d` or uniform-only frames).

`pipeline/scan.go` (`phashStillValid`) skips re-running `ffmpeg` on subsequent
passes as long as `size_bytes` and `mtime_unix` are unchanged and either
`phash` is non-null or `internal:phash_source` is `video_frame@unavailable`.

In Tier-3 matching (`HeuristicSpatialTemporalResolver`), a video-sourced
`phash` (`video_frame@*`) still awards the `+0.09` bonus when Hamming distance
is `<= 10`, but a distance `> 10` does not hard-drop the candidate — because a
frame 10% into a clip normally differs from a paired still RAW, the candidate
is kept in `NEEDS_REVIEW` (capped at `0.79`).

The same resolver also links an edited still export to a phone original that is
not RAW and usually has no serial (`match: "editor_export_still"`). All of these
must hold: the child is a still (JPEG, TIFF, PNG, HEIC/HEIF) whose
`EXIF:Software` or `XMP:CreatorTool` contains a known photo editor name
(Luminar, Lightroom, Photoshop, Capture One, Affinity Photo, Pixelmator,
darktable, RawTherapee, DxO, ON1, Snapseed, VSCO; case-insensitive substring);
the parent is a still image whose own Software/CreatorTool names none (so an
export is never a parent); the camera model is the same and non-empty; the
corrected capture times are within 1 second; both pHashes exist with Hamming
distance `<= 12`; and any serials present on both sides agree. A RAW parent
that shares the export's serial stays on the existing serial/lens/pHash path;
this path applies when a serial is missing on either side or the parent is not
RAW. Confidence is
`0.75`, `+0.05` at Hamming `<= 6`, `+0.04` for the same lens model, capped at
`0.84`, so the edge always lands in the audit queue unless a filename-stem or
document-id match corroborates it. Only the single best parent is returned
(confidence, Hamming distance, time delta, lowest id). `XMP:CreatorTool` is
persisted into `node_metadata` for this (probe version 10 re-reads existing files).

### Video production fields

Standalone audio (`mediatype.IsAudio`) is probed with ffprobe too and stores
the same keys where they apply (`format_name`, `duration_seconds`,
`audio_codec`, the two `ffprobe:audio_*` rows, and `ffprobe:start_timecode` when
the file carries one). It stores no picture. An embedded cover does not write
`width`, `height`, `video_codec` or any video production row, from ffprobe or
from exiftool. A node probed before that rule keeps those rows until the next
sweep (`probe.Version` 7), which deletes them. Those rows are what the asset
detail's extracted tags and video-production table show. The asset list
already omitted `displayWidth` and `displayHeight` for audio. Stills and
videos still store exiftool `width` and `height`.

For every video (`mediatype.IsVideo`) the scan stores the fields multicam
sync, conform and grading need as `node_metadata` rows (`probe.FFProbe`,
`pipeline.ffprobeMetadata`; #741). A key is written only when the probe
reported a value, except `ffprobe:hdr`: every file with a video stream gets
one, `none` when the transfer is not PQ or HLG (including when it is unknown).

`source = 'ffprobe'`, from the first video stream that is not an attached picture (cover art) unless noted (the older
`format_name`, `duration_seconds`, `video_codec`, `audio_codec`, `width` and
`height` rows keep their unprefixed keys):

| Key | Value |
|---|---|
| `ffprobe:fps` | Frame rate as a decimal rounded to 3 places (`29.97`): `avg_frame_rate`, else `r_frame_rate`; a rate above 1000 (a timebase such as `90000/1`) is not stored |
| `ffprobe:frame_rate` | `r_frame_rate` rational (`30000/1001`) |
| `ffprobe:avg_frame_rate` | `avg_frame_rate` rational; absent when ffprobe reports `0/0` |
| `ffprobe:start_timecode` | `tags.timecode` of the video stream, else of any other stream (QuickTime `tmcd` track), else of the container |
| `ffprobe:rotation` | Clockwise display rotation in degrees, `0`-`359`: the `rotate` tag, else the negated Display Matrix side-data rotation |
| `ffprobe:color_transfer`, `ffprobe:color_primaries`, `ffprobe:color_space` | ffprobe's names (`arib-std-b67`, `bt2020`, `bt2020nc`); `unknown`/`unspecified` are not stored |
| `ffprobe:pix_fmt` | Pixel format (`yuv420p10le`) |
| `ffprobe:bit_depth` | `bits_per_raw_sample`, else derived from `pix_fmt` (`...p10le` is 10, planar 8-bit YUV is 8) |
| `ffprobe:hdr` | `pq` (`smpte2084`), `hlg` (`arib-std-b67`) or `none`; derived from `color_transfer` |
| `ffprobe:audio_channels`, `ffprobe:audio_sample_rate` | First audio stream's `channels` and `sample_rate` |

`source = 'internal'`, from a DJI `djmd` metadata track (`probe.DJIColorProfile`, `probe.ColorProfileMetadataKey`; written only when a recognised profile is detected):

| Key | Value |
|---|---|
| `internal:color_profile` | `normal`, `hlg` or `dlog_m`; camera-recorded colour profile decoded from the first packet of a DJI `djmd` stream (`ffprobe:hdr` stays the container's view); a re-read that changes the profile or `ffprobe:hdr` resets the node's thumbnail and preview clip so they regenerate with the right display transform |

Stills have no ffprobe rows: their pixel size is stored as `exiftool` `width`
and `height` (`File:ImageWidth`/`File:ImageHeight`, else `Composite:ImageSize`,
else `EXIF:ExifImageWidth`/`EXIF:ExifImageHeight`). A video carries these rows
too, unrotated; the asset list ignores them there in favour of ffprobe's.

A HEIC/HEIF still with no usable `EXIF:Orientation` may state its turn only in
the container (`irot`/`imir`). The equivalent orientation (1-8) is stored as
`source = 'internal'`, `internal:container_orientation`, never as an EXIF tag, so
metadata inheritance does not copy or write it. A re-read that no longer derives
it deletes the row.

`source = 'exiftool'`, through the ingest allowlist (`exifRawAllowlist` in
`internal/pipeline/result.go`), under exiftool's `-G` group names:

| Key | Value |
|---|---|
| `QuickTime:StartTimecode` | QuickTime user-data start timecode (`QuickTime:TimeCode` is only the `tmcd` track reference and is not stored) |
| `QuickTime:AndroidCaptureFPS` | Android capture frame rate |
| `XML:VideoFormatVideoFrameCaptureFps`, `XML:VideoFormatVideoFrameFormatFps` | Sony XAVC NRT XML capture and format frame rate (capture differs from playback for slow motion) |
| `XML:LtcChangeTableTcFps`, `XML:LtcChangeTableLtcChangeValue`, `XML:LtcChangeTableLtcChangeFrameCount`, `XML:LtcChangeTableLtcChangeStatus` | Sony NRT XML LTC timecode table, when present. A clip with more than one `LtcChange` entry (a timecode jump) stores only the first: the clip's starting LTC (`FirstValueKeys` in `internal/probe/probe_exif.go`) |
| `XMP:StartTimecodeTimeValue`, `XMP:StartTimecodeTimeFormat` | `XMP-xmpDM:StartTimecode` |
| `XMP:TapeName`, `XMP:AltTapeName`, `XMP:Scene`, `XMP:TakeNumber`, `XMP:ShotName`, `XMP:CameraLabel` | `XMP-xmpDM` production fields. xmpDM has no `Reel` property: the reel is `tapeName` (Premiere's Tape Name), `altTapeName` the alternate reel name. `XMP:Scene` also carries an IPTC Core scene code when that is what the file has |

Rows follow the usual reconcile: a full scan re-probes every file and
overwrites a row whose value differs, so a node indexed before these keys
existed gains them on its next full scan (a differential scan only re-probes
changed files). A clip uploaded through the browser or an agent upload is
stored with only `format_name`, `video_codec` and `audio_codec` from ffprobe;
it gains the other `ffprobe` rows, including the production fields, the next
time its location is fully scanned.

The asset list (`GET /api/v1/assets`, and the bulk filter, metadata export, smart
collections and MCP `search_assets` that share its filters) filters on these
video production rows (#785, #1151):
`hdr=pq|hlg|none` keeps nodes whose `ffprobe:hdr` row has that value (anything
else is a 422), `fps=<decimal>` keeps nodes whose `ffprobe:fps` equals it at
2 decimals (`round(value, 2)` on both sides), so `fps=29.97` matches `29.97`,
`fps=23.98` matches `23.976` and `fps=30` matches `30` but never `29.97`, and
`colorProfile=log|hlg|normal` keeps nodes whose `internal:color_profile` row
(`source = 'internal'`) matches (`log` matches `probe.LogColorProfiles`,
today `dlog_m`; `hlg` and `normal` match their own values). `hdr`, `fps`
(`source = 'ffprobe'`) and `colorProfile` (`source = 'internal'`) are `EXISTS`
checks on `node_metadata` rows; a node without the row (a still, or a clip not
yet fully scanned) never matches. The asset detail page's frame rate, dynamic
range and colour profile rows link to the filtered list.

The same list accepts `mediaType=photo|video|audio|timelapse|panorama`. The photo,
video and audio filters use the media extension registry. Timelapses and panoramas
match the named first frames with an active `FRAME_OF` edge in `AUTO_ACCEPTED`
or `CONFIRMED` state. With `includeCompanions=true`, they also match the other
frames on those edges.
The photo filter excludes both ends of those edges.
`minDuration` and `maxDuration` are inclusive bounds in whole seconds read against the
`ffprobe` `duration_seconds` row for video and audio. Files without the row are excluded
when either bound is present. Both bounds are at least zero, and the maximum must exceed
the minimum when both are supplied.

`orientation=landscape|portrait|square` keeps assets whose displayed orientation matches
`probe.DisplaySize`: videos read `ffprobe`'s `width`, `height` and `ffprobe:rotation`
(quarter turns at `abs(rotation % 180) = 90`), and stills read `exiftool`'s `width`,
`height` and `EXIF:Orientation` (quarter turns at 5 to 8), falling back to
`internal:container_orientation` when the tag is absent or 0. Assets with missing, non-positive
or out-of-range size metadata match none of the three values. Anything else is a 422.

The OCR worker writes a slate's `Scene`/`Take` pair under the same
`XMP:Scene` / `XMP:TakeNumber` keys with `source = 'ocr_evidence'`
(migration 00075 and [ocr.md](ocr.md)). `ListNodeMetadata` orders by source,
so the file's own `exiftool` rows are listed first and the asset detail's
production summary keeps them; a later scan that finds no slate deletes the
proposal.

### Node origins

`node_origins` (migration 00121) records where a node's file came from, one row
per node, written in the transaction that creates the node. The first writer
wins: a later scan never changes it.

| Created by | `kind` | `agent_id` |
|---|---|---|
| A paired device (upload, tus, event, rebase, virtual node) | `mobile` or `agent`, NULL while the device's kind is unknown | the authenticated device |
| A browser upload | `browser` | NULL |
| A scan, watch or sweep | `scan` | NULL |

The kind comes from `device_pairing_kind`. A device has no row there until its
first telemetry post; that post fills `kind` on the device's rows that are
still NULL. Identity comes only from the authenticated key, never from a
payload field. `inbox` is a file filed from the inbox.

A successor node a scan creates (a file changed in place) copies the origin of
the node it supersedes. Immich export copies get no row, and neither do nodes
from before the migration that no device created. Ownership checks keep using
`node_creators`.

### Tags and annotations

`asset_tags` and `asset_annotations` (migration 00048) hold text a
person or an assistant wrote. They are not `node_metadata`. A tag is
trimmed and lowercased, 1 to 64 characters, and unique per node.
`source` is `user` or `assistant`. A node has at most one `description`
per source. Both feed the `meta` column of
`media_nodes_fts`, so `q` matches them. `GET /api/v1/assets?tag=` is
an exact tag filter on top of the other list filters, over every source.
`GET /api/v1/tags` counts tags of every source on live nodes only (not
archived, trashed, or superseded). `POST /api/v1/tags/revert` deletes
assistant rows (optional `patId` and `since`) and is admin-only.

Since 00057 a tag has one of five sources, and since 00108 a sixth. There
is one row per `(node_id, tag)`, and a higher source wins:
`user` > `assistant` > `catalog` > `embedded` > `auto` > `lineage`.

- `user`, `assistant`: written through the tag routes and MCP
  `tag_assets` (`source` follows the caller, see `enrichmentActor`).
- `catalog`: the tags `pick` and `reject`, from the pick flag of a desktop
  photo catalog (`POST /api/v1/agent/catalog-snapshot`, `internal/catalog`).
  `catalog_annotations` is the source of truth; `tags.RefreshTx` derives
  the row from it in the snapshot's transaction, and again after any later
  tag write on the node (the catalog that changed most recently and holds a
  pick wins when several annotate a node; a catalog that clears its pick
  stops contributing it). It replaces only an
  `embedded`, `auto` or `lineage` row and skips a hidden tag. Removing the
  annotation deletes only the `catalog` row, then the embedded and lineage
  refresh re-derives what it displaced. Edit state (`edited_at`,
  `edit_tools_json`) has no projection and stays in `catalog_annotations`.
  Sidecar write-back never writes `catalog` tags.
- `embedded`: a keyword in the file (`XMP:Subject`,
  `XMP:HierarchicalSubject`, `IPTC:Keywords`, stored as a JSON array and read by
  `probe.ParseKeywords`). A hierarchical keyword contributes its leaf
  (`Places|Portugal|Lisbon` becomes `lisbon`); a keyword the tag rules
  reject is dropped. The legacy `"[a b c]"` form, whose keyword
  boundaries are lost, produces none until a manual (full) scan re-probes
  the file. The pipeline refreshes a node's embedded rows in its commit
  transaction when a keyword key is new or changed; the people/tag loop
  (`internal/sync`) backfills every node on its first pass after start.
  A keyword key a fresh exiftool probe no longer reports is deleted from
  `node_metadata` (the only key the pipeline deletes), so removing a
  file's keywords removes their tags. Only a pass where exiftool actually
  ran (`Result.ExifProbed`) deletes, even if it reported nothing
  allowlisted; a pass without exiftool output (absent or failing) deletes
  nothing.
- `auto`: a machine tag with `confidence` (the CLIP score) and `model`
  (the CLIP model), written by the smart-search tag rules (`tag_rules`,
  00058; [smart-search.md](smart-search.md) "Tag rules") through
  `tags.SetAutoTx`. A node holds the tag while an enabled rule with that
  tag scores it at or above the rule's threshold; otherwise the row is
  deleted, unless that rule's prompt cannot be encoded or its vector does
  not fit the index, in which case the existing `auto` rows are kept.
  `UpsertAutoTag` replaces only an `auto` or `lineage` row and
  skips a hidden tag; `DeleteAutoTag` deletes only `auto` rows.
- `lineage`: copied down the graph, parent (edge source) to child (edge
  target), over active, accepted (`AUTO_ACCEPTED`, `CONFIRMED`)
  `PROXY_OF`, `DERIVED_FROM` and `FINAL_EXPORT` edges between live nodes,
  chaining (master to render to export to proxy). Every non-lineage row on
  a live node is copied. A node reachable from several parents gets the
  union; `source_node_id` is the originating node (lowest id on a tie).
  Tags never copy up.

The people/tag loop (`internal/sync`) refreshes lineage rows, and lineage
people, after library changes, at most once every 10 seconds (the first pass
after start is immediate). It reads first and applies afterwards: whether a
difference is pending is checked on the reader, and the writer is taken only
when one is. The write re-derives the affected rows inside its transaction,
so a change committed since the read is not undone.

Projected rows (`embedded`, `lineage`, `auto`) are attributed to the
system user. A projection never overwrites a higher source; when the
winning row goes away (an assistant revert or MCP `untag_assets`, a
keyword removed from the file), the refresh re-derives the next one, so
reverting an assistant tag that is also a file keyword leaves an
`embedded` row. A writer re-adding a tag takes a row held by a lower
source (`ClaimAssetTag`: a person takes any non-user row, an assistant a
projected one), clearing `confidence`, `model` and `source_node_id`.

`asset_tags_hidden` keeps removed tags removed. When a person deletes a
tag (any source), the tag is hidden on that node: no projection re-adds
it there, and lineage does not copy it to that node or below it. A person
re-adding the tag deletes the hidden row. An assistant never re-adds a
hidden tag: a person's removal outranks an assistant write as it does a
projection, so `POST /api/v1/assets/{id}/tags` answers 409 and MCP
`tag_assets` reports the pair as `skipped` (reason `hidden`). Revert and
MCP `untag_assets` (assistant rows only) hide nothing. An assistant caller of
`DELETE /api/v1/assets/{id}/tags/{tag}` may likewise only remove assistant
rows (409 otherwise), since anything else would be re-derived or is a
person's.

Every tag write (add, delete, claim, revert, MCP tag/untag) that changed
a row re-derives the touched nodes' embedded rows and then the lineage
rows of those nodes and every node below them, in its own transaction
(`tags.RefreshTx`), so descendants change with the write. The walk for
that scope starts from every ancestor of it (a descendant's rows also
depend on its other parents), not from the whole graph. An MCP
`tag_assets`/`untag_assets` batch is one transaction with one refresh. A
write that changed nothing (re-adding a tag already held) skips the
refresh. The people/tag loop re-derives every lineage row on the
coalesced scan and edge events, which also covers edge review and
lifecycle changes no tag write saw.

### Asset fields

`asset_fields` (migration 00067) holds seven descriptive fields, one row per
`(node_id, field, source)`: `rating`, `pick` (since 00120), `label`, `title`,
`caption`, `creator` and `copyright`. The effective value is the highest source present,
`user` > `catalog` > `assistant` > `embedded` (`v_asset_fields_effective`,
mirrored by `fields.Rank` and `fields.Effective`). `catalog` rows (since
00108, `user_id` NULL) are the rating, pick and colour label a desktop photo
catalog holds, projected from `catalog_annotations` by `fields.SetCatalogTx`
in the snapshot's transaction (per field, the most recently changed catalog
with a non-empty value wins); a user value outranks them, and removing the
annotation removes the row. The rating and label filters and the FTS `meta` column
(title, caption, creator, copyright) read the effective value only.

- `embedded`: projected from the file's own `exiftool` `node_metadata` by
  `fields.RefreshEmbeddedTx`, in the pipeline's commit transaction whenever
  one of the keys below is new or changed. The first key present wins:

  | Field | Keys |
  |---|---|
  | `rating` | `XMP:Rating` |
  | `pick` | `XMP:Flag` (LightCraft's `lc:flag`) when `pick` or `reject`, else `XMP:Rating` of `-1` as `reject` |
  | `label` | `XMP:Label` |
  | `title` | `XMP:Title` (dc:title) |
  | `caption` | `XMP:Description` (dc:description), `EXIF:ImageDescription` |
  | `creator` | `XMP:Creator` (dc:creator, a list stored as `A; B`), `EXIF:Artist`, `XMP:Credit` (photoshop:Credit) |
  | `copyright` | `XMP:Rights` (dc:rights), `EXIF:Copyright` |

  A key a fresh exiftool probe no longer reports is deleted from
  `node_metadata` (as for keywords; only when exiftool actually ran), so
  removing a caption in Lightroom drops the embedded value or lets the next
  key take over. A file value is trimmed and cut to 2000 characters but never rejected
  (Lightroom's rejected rating is `-1`; a label can be any text). `user_id`
  is NULL. The XMP keys other than `XMP:Flag` are on the ingest allowlist
  since 00067, so files scanned earlier gain them on their next full scan.
  `XMP:Flag` is allowlisted since 00120; probe version 11 re-reads existing
  files in the background (`internal/reprobe`), so it needs no full scan.
- `user`: `PUT /api/v1/assets/{id}/fields/{field}` with `{"value": "..."}`.
  Validated: `rating` an integer 0 to 5, `pick` one of `pick`, `reject` or
  `none` (a stored "neither", which outranks a catalog's or file's flag; it
  matches no `pick` filter value), `label` one of Red, Yellow, Green,
  Blue, Purple (any case, stored canonical), the rest at most 2000
  characters without control characters other than newlines and tabs; an
  invalid value is 422. An empty value deletes the user row, so the next
  source (assistant, then the file's) becomes effective again. A scan never
  touches a user row, so a user's 4 stars stay effective when the file later
  says 2, while the embedded row updates underneath. Any signed-in person may
  set fields (like tags, `isUserEnrichment`); an assistant caller (OAuth or
  MCP-only token) is refused with 403, and a PAT write needs the `admin`
  scope. Writes `actor_audit` `field.set` (with the value) or
  `field.cleared`, and broadcasts over SSE.
- `assistant`: reserved; nothing writes it yet (the assistant write tool
  stays `set_description`).

`GET /api/v1/assets/{id}/fields` returns all seven fields in that order, each
with `effective` (null when no source has a value) and `sources` (highest
first). MCP `get_asset` carries the same list as `fields`.

### Locations

`node_locations` (migration 00049) holds one resolved location per node.
`source` says where the point came from, in order of precedence:

1. `exif`: the node's own `Composite:GPSLatitude/Longitude` rows in
   `node_metadata`, from a scan or the agent drainer.
2. `dji_srt`: DJI flight telemetry, from either a paired `.srt` telemetry
   proxy (`source_node_id` is the `.srt` node) or, when no paired `.srt`
   provides a valid fix, the first valid fix in the video's embedded
   `djmd` telemetry stream (`source_node_id` is the video node itself).
   The worker reads the `.srt` file through `storage.Guard.OpenRead` and
   the video's embedded telemetry via `probe.Prober` (`exiftool -ee3`),
   both outside any transaction, and caches the first fixes in
   `node_metadata` (`source` `internal`: `DJISRT:Status`,
   `DJISRT:GPSLatitude`, `DJISRT:GPSLongitude`, `DJISRT:Stamp` on the
   `.srt` node; `DJI:GPSLatitude`, `DJI:GPSLongitude`, `DJI:TrackStamp`
   on the video node). `DJI:TrackStamp` combines the video's and any paired
   `.srt`'s identity so an idle pass writes nothing and a changed file
   rebuilds the track. An embedded stream whose output exceeds
   `probe.MaxTelemetryOutputBytes` is recorded as `DJI:TrackSkipped`
   (the track stamp and `probe.Version`) and not read again until either
   changes; a paired `.srt` still produces its track. Any other failed
   read, or one over 2 minutes, is recorded on the video as
   `DJI:TelemetryError` (JSON `stamp`, `attempts`, `retryAt`): while the
   track stamp is unchanged the video is not read again before `retryAt`,
   which backs off from 1 hour, doubling to 7 days. Edge evidence is
   never used for coordinates, because a paired device can write it. The
   `.srt` edge must be an active `PROXY_OF` from an mp4/mov to an `.srt` in
   the same directory with the same stem (the resolver's rule). Any review
   state but `REJECTED` counts: a location authorises nothing.
3. `lineage`: the winning parent's location (`source_node_id`). Parents
   rank as in `pipeline.PickWinningParent` (the rule metadata inheritance
   uses), except that a parent with no location that could not pass one on
   (trashed, archived, superseded, or not a photo or video, such as a
   project file) is skipped, and that a `FRAME_OF` edge is a location
   parent too: a frame of a timelapse or panorama set takes the location of
   the set's first frame. Metadata inheritance never writes a frame's file,
   so the worker does not queue frames for it. Inactive edges (`is_active = 0`) count for
   neither this nor the DJI branch.

A `user` row (`set_by_user_id`) is a person's manual location and
outranks all three. The worker only refreshes its names after a
`geocoder_version` bump. `(0, 0)` is "no fix" and is ignored.

For DJI videos (with a paired `.srt`, embedded `djmd` telemetry, or both),
`internal/geotag` builds a unified flight track by aligning `.srt` and
embedded frames 1-to-1 by time offset (nearest partner within one frame
interval). Per-frame merge precedence: `lat`/`lon` prefer the video when
valid (not `0,0`), else `.srt`; `alt_rel` and `alt_abs` prefer `.srt`,
else the video's `RelativeAltitude`/`AbsoluteAltitude`; `roll`, `pitch`,
`yaw`, `gimbal_pitch`, `gimbal_yaw` and `gimbal_roll` come from the video
only; `ISO`, `Shutter` and `FNum` come from `.srt` only. The merged
track is downsampled (at most one point per second) into `node_tracks`
(migrations 00069 and 00094) keyed by `(node_id, t_ms)`, and summary
metadata is cached on the video node in `node_metadata` (`source`
`internal`, `DJISRT:MaxAltRel`, `DJISRT:MaxAltAbs`, `DJISRT:DistanceM`,
`DJISRT:BBox`, plus `DJISRT:ISO`, `DJISRT:Shutter` and `DJISRT:FNum`
from the max-altitude frame when present). For any video with a `djmd`
data stream (including
cameras that write no `.srt`, such as the Osmo Pocket 3 and Osmo Action 4),
`internal/probe` also reads the per-frame metadata via `exiftool -ee3` and
summarizes clip medians into `node_metadata` (`source` `internal`, written
only when present): `DJI:ISO`, `DJI:ISORange` (`min-max` when min and max
differ), `DJI:ShutterSpeed` (`1/N` when the rounded denominator is >= 2 (exposures up to ~0.67s), decimal seconds otherwise), `DJI:ColorTemperature`,
and `DJI:FNumber`. These sit beside `DJISRT:*` and do not replace them. `GET /api/v1/assets/{id}/track` serves the track as
GeoJSON. `GET /api/v1/locations/points` reports `hasTrack` for individual
asset pins based on whether `node_tracks` has rows for that asset. Cluster
points report `false`. It also accepts the asset list's filter parameters
(`ListAssetsInput`, minus `limit`, `offset`, `sort`, `stack`, `groupBy` and
`tzOffsetMin`) to narrow the returned points to assets the list would
return. Because `stack` is excluded, the filtered map is always unstacked
(matching the unfiltered map) and can show pins for versions that the
default stacked asset list folds into one row.
`minAltitude`/`maxAltitude` filter by the cached max altitude
(`DJISRT:MaxAltRel` above takeoff first, falling back to `DJISRT:MaxAltAbs`
in metres above sea level when relative altitude is absent).

`internal/geo` turns coordinates into `city`, `admin1` (region) and
`country`/`country_code` from an embedded GeoNames extract, with no
network access. A place covers a radius that grows with its population,
so a city centre is named after the city rather than a small locality
nearby. The country comes from an embedded Natural Earth boundary
polygon, not from the place, so near a border it follows the polygon
rather than the nearest town; the city is then picked among the places of
that country only. The 1:10m boundary is simplified to about a kilometre.
A curated `internal/geo/data/overrides.tsv.gz` corrects confirmed simplification
errors within a circle around each listed place. The optional fifth TSV column,
`radius_km`, sets a radius greater than zero and at most 5 km, and defaults to 1 km
when omitted. Inside the circle, the listed country wins and city selection
still uses the existing coverage rule. If overrides overlap, the nearest wins
(table order breaks ties). A correction stands down where the polygon country
has a place of its own within 250 m, so the twin town across the border keeps
its own country. Outside those circles the polygon still decides;
points in no polygon keep the existing fallback. Territorial stances,
including Crimea and Israel/Palestine, are not overridden, and the Croatian
villages whose country the unsettled Croatia-BiH border leaves open keep the
polygon country.
`make geo-data` rebuilds both datasets, packs `scripts/geo-data/overrides.tsv`,
and writes `internal/geo/data/disagreements.tsv` listing every place centre in
a foreign polygon with both codes. This report is for manual curation, not an
automatic override list: every candidate is checked against the place's country
and administrative unit, the confirmed ones are added to
`scripts/geo-data/overrides.tsv`, and the rows left out are recorded there with
their reason. Geo version 6 refreshes previously stored names.

`places` are named areas a person defines (centre and `radius_m`).
`node_places` lists which located nodes fall inside each one. It is
computed in Go, refreshed when a location or a place changes. A place
refresh pages through the bounding box 500 nodes per writer transaction.
A manual location of `(0, 0)` is refused (400), as it means "no fix".

City, region, country and place names feed the `meta` column of
`media_nodes_fts`. `GET /api/v1/assets?location=` matches any of them
(or the ISO country code) case-insensitively. Renaming a place re-indexes
its members through `places_fts_update`. `GET /api/v1/locations` returns
facets with live-node counts.

`geotag.Worker` nominates only nodes whose stored row differs from what
the evidence calls for (`ListGeotagCandidates`), so an idle pass writes
nothing. A pass that changed something is followed by another, so
multi-hop lineage converges. When `metadata.autoInherit` is on, each node
whose `node_locations` row the worker just wrote also has metadata
inheritance re-run (outside the writer transaction) so an inheritance child
gets its newly resolved place stamped into its file without waiting for
another scan. An SSE broadcast (a scan commit or an edge
review) kicks a pass, at most every 10 s. `metadata.autoLocation`
switches it off live. Inherited GPS that `InheritMetadata` wrote into a
child file reads back as `exif` after a rescan: `source` is where the
coordinates were read, not where they first came from.

The resolved names are also written into the files themselves: metadata
inheritance stamps the place of the asset into an inheritance child's file as
`XMP-iptcExt:LocationShownCity`/`XMP-photoshop:City`,
`XMP-photoshop:State`, `XMP-photoshop:Country` and
`XMP-iptcCore:CountryCode`. The place is taken as a whole from one source:
the child's own resolved place, or -- for a child that has neither
coordinates nor a place of its own, and therefore inherits the parent's
coordinates -- the parent's place. A child with coordinates of its own never
gets the parent's place: that would name the wrong place. Camera companion
files (DJI `.LRF` proxies, `.SRT` and `.XMP` sidecars) keep their lineage edge
but are never written into, so a companion's place is never stamped into its
file.

The same-stem `.aac` slow-motion audio link is a `DERIVED_FROM` edge and the
audio remains a standalone asset. Metadata inheritance skips `.aac` files
to preserve the original audio, which may be the clip's only sound.

A field the child's file already carries is never overwritten. The file
itself is the source of truth here: the plan reads the child's file, so a
city an editor or the user wrote into it is kept even when the asset was
indexed before the location tags were persisted. A file names its place
under several spellings -- the legacy Photoshop `City`, the IPTC-IIM `City`,
and the IPTC extension's `LocationShown` structure, which carries the city,
region, country and country code together -- and any of them counts as the
file already naming that part of its place.

The names in a file are therefore a snapshot: a file that has already been
stamped keeps the names it was stamped with. A later geocoder data update
(a `geocoder_version` bump, e.g. new country polygons) refreshes the
`node_locations` row, but not the file -- the plan sees the place the file
already carries and never rewrites it.

### Location suggestions

`node_location_suggestions` (migration 00051) holds *proposed* locations:
a point a person has not looked at yet. Camera footage has no GPS of its
own, but the phone clips shot alongside it do, and the two live in separate
folders -- so the match is made by capture time, not by folder.

A row is never a location. `node_locations` stays the single source of
truth for where an asset was shot: the suggestion pass
(`internal/geotag`, `Worker.suggest`) only ever writes proposals, and only
a person's confirm writes the location (`geotag.SetUserLocationTx`, so the
location carries the reviewer's name and outranks the automatic sources,
like a manual location).

A suggestion confirmed at its proposed point is recorded in
`node_locations.suggestion_id` (migration 00144): `source` is `user`, but the
point is an estimate nobody measured or placed. The location API reports
`estimated` and `estimatedFromNodeIds` (the basis clips) for it and for every
lineage or published copy of it (`GetLocationEstimate`), and asset details show it as
"Estimated". Confirming at a moved point, or setting a location by hand (even
the same one), leaves `suggestion_id` NULL. Capture time zones may still be
inferred from an estimated point.

The rule, for a live photo or video node N (`mediatype.LocatableExtensions` --
never sidecars, audio or project files) with no `node_locations` row, no
lineage parent edge from a locatable photo or video (active,
`AUTO_ACCEPTED`/`CONFIRMED`, tier 1-2, `DERIVED_FROM`/`FINAL_EXPORT`/`PROXY_OF`/`FRAME_OF`
targeting N), a non-null `captured_at_corrected_unix` and no own GPS fix:

1. The neighbours are the located live nodes whose own point is
   first-hand (`node_locations.source IN ('exif', 'dji_srt', 'user')`, and
   `suggestion_id` NULL: a confirmed suggestion's point is itself an
   estimate, and estimates must not build on estimates), that are not
   published copies (their GPS tags are written from the source's location,
   which may be an estimate) and whose corrected capture time is within **30 minutes** of N's.
2. If N has an `uploaded_by_user_id` and any neighbour shares it, only
   those neighbours count: two shoots on the same afternoon by different
   people must not cross-match.
3. With t N's corrected capture time, the *before* clip is the remaining
   neighbour with the latest corrected capture time `<= t` and the *after*
   clip the one with the earliest `>= t` (ties: lowest id). If both exist
   and differ and the speed between them (`geo.DistanceKm` over the time
   gap) is at most `MaxInterpolationSpeedKmh` (**200 km/h**), the proposal
   is the point interpolated linearly by time between the two (the shorter
   way round the antimeridian). The 2 km agreement is not checked and the
   other neighbours are ignored. `evidence_json` records `mode:
   "interpolated"`, the `fraction`, the `speedKmh` and both clips' points;
   `basis_node_id` is the before clip and `basis_after_node_id` the after
   clip.
4. Otherwise (one side only, or too fast), all remaining neighbours must
   agree on a place: within **2 km** of each other, pairwise
   (`geo.DistanceKm`). The proposed point is the closest one in time, ties
   going to the lowest id (`mode: "nearest"`, `basis_after_node_id` NULL).
   If they disagree, or none remain, there is no suggestion.
5. A `(node, point)` a person rejected is never proposed again. Another point
   is proposed only when a clip closer in time than the rejected ones gives
   it, or when the rejected evidence was corrected since: one of its clips has
   another location, or the time between it and the asset changed.
   The rejected row is that memory; the reject adds `rejectedGapSeconds` (and
   `rejectedAfterGapSeconds`) to its evidence, how long after each clip the
   asset was shot. Migration 00145 recorded them for the rows rejected before
   that, as of the upgrade. When a file gets a new version, the rejections of
   the asset, and those based on the clip, move to the new node, and its open
   proposals expire.

`state` is `NEEDS_REVIEW` until a person decides, then `CONFIRMED` or
`REJECTED`; a partial unique index on `(node_id)` keeps one pending
proposal per asset. `basis_node_id` is the clip the point came from and
`evidence_json` records what the pass saw (the window, how many clips
matched, how far apart they were).

The pass is deterministic (node-id order), idempotent and keyset-paged
like the location pass, one writer transaction per batch, with no
filesystem I/O. An asset with a pending proposal stays a candidate: when the
rule now gives another point or other clips (a closer clip was imported, a
clip's location was corrected) the proposal is expired and a new one written,
and when it gives none (the clips disagree now) it is only expired. An
unchanged one is left alone, so a second pass writes nothing. An asset with no clip shot alongside it that
carries a point is not a candidate either: no neighbour can be matched for
it, so it leaves the candidate set instead of being examined on every pass.
An asset whose only neighbours disagree -- they are more than 2 km apart --
stays a candidate: the window still holds a located clip, so the neighbour
join runs again on every sweep, and no proposal is written for it. One
pass examines at most `DefaultSuggestBudget` candidates and resumes where
the previous one stopped, so a large catalogue is swept over several
passes instead of being read in full on every interval; the sweep starts
over at the first id once it reaches the end of the candidate set.

Suggestion matching uses the corrected capture time index and waits while clock
offset batches are pending. Its `evidence_json` records the applied `offsetSeconds`
and `basisOffsetSeconds` (and `basisAfterOffsetSeconds` for an interpolated
proposal) when non-zero. A clock change expires affected pending
proposals and allows new suggestions. At the start of each suggestion pass,
pending (`NEEDS_REVIEW`, non-expired) proposals whose node now has a
`node_locations` row are also expired (`expired_at` set), as are those whose
clips no longer have a first-hand location, are no longer within the window of the node, or no longer on both sides of
it for an interpolated proposal, or whose recorded clock offsets are not the
stored ones, because a capture time or offset changed since. A rescan,
re-read, re-date or hand-set time that moves a node's capture time expires its
pending proposals directly. The node is then a candidate again.

A pending proposal also expires once its node is linked to a photo or video parent,
by the same rule that keeps such a node from being a candidate: only the original
is reviewed, and its location is copied down once it has one. This holds even when
the original has no location yet and no clip matches its own capture time. A
project file is never such a parent, and a trashed, archived or superseded one
counts only if it has a location. Reviewed proposals
(`CONFIRMED` and `REJECTED`) are never expired and remain in the history.

`GET /api/v1/location-suggestions` defaults to `state=pending` (proposals
awaiting review). `state=decided` returns reviewed proposals, ordered by
review time in the default sort. `state=all` returns both groups with pending
proposals first. The response total counts only the selected states.
`GET /api/v1/assets/{id}/location-suggestion` returns one asset's pending
proposal, or `null`. Proposals whose asset, basis, or after-basis is
`TRASHED` or `ARCHIVED` are hidden on read from the queue and its total,
the asset-page hint, and the asset list's `suggestedPlace`; the suggestion
rows are untouched, so restoring the node brings them back unchanged.
`MISSING` stays listed, matching the edge audit queue. The confirm takes an optional body `{lat, lon}`: a point
that differs from the proposal is written instead, and the row's evidence
records `adjusted: true` with `originalLat`/`originalLon` and
`adjustedLat`/`adjustedLon` (the row keeps the proposed point for the record).
`POST /api/v1/location-suggestions/{id}/confirm` and `/reject` decide one,
`POST /api/v1/location-suggestions/bulk` decides several at once. Only a
person may decide: an assistant (an OAuth MCP session or an `mcp:*` token)
is refused, exactly as it is for a manual location. The decisions are
audited as `location.suggestion_confirmed` and
`location.suggestion_rejected`.

A confirm writes the location and marks the proposal confirmed in one
transaction, and then stamps the confirmed asset's own file with the place
(`pipeline.InheritMetadata`, as a manual location does). Kicking the worker
is not a substitute: the location pass only re-nominates a node whose
location row is stale, and a location a person set never is. A proposal
whose asset, basis, or after-basis is `TRASHED` or `ARCHIVED` is refused
with a conflict (409), re-checked inside the writer transaction; reject
stays allowed. A proposal
whose asset has been located since -- a scan found GPS in the file, or a
person set the place by hand -- is stale too, and the confirm refuses it
with a conflict rather than replacing the better point. The queue marks
such a proposal with `located`, and the panel offers it a rejection only: a
confirm button there could only ever answer with a conflict.

The stamp of a single confirm stays inside the request -- it is one file,
and the request waits for it, exactly like a manual location. A bulk
confirm of a page of proposals does not: it decides in the request (the
decisions are database writes, and they are quick) and hands the files to
the geotag worker's own stamp queue (`geotag.Worker.QueueInherit`), which
stamps them on a later pass, in the worker's budget. A page of exiftool
writes inside one request would outlast the server's write timeout, and
the browser would see a network error over decisions that were already
applied.

The two are not equivalent. The inline stamp is done when the request
returns; the queued one happens later, in the worker's budget, and the
queue lives in the worker's memory -- a restart between the confirm and
the pass that would have drained it loses the pending stamps.
`node_location_suggestions.stamped_at` (migration 00052) is the exact
durable record: it stays `NULL` until `pipeline.InheritMetadata`
succeeds (in the worker's `drainPendingInherit` or the inline stamp of a
single confirm), and a skipped stamp (the file is not an inheritance
child, the tier is read-only, or the write failed) leaves it `NULL`. At
startup, the worker re-queues every row with `state = 'CONFIRMED' AND
stamped_at IS NULL`, with no time window. A file that already carries the
place is planned away -- the place is never written over what the file
has -- so re-queuing one costs a couple of reads and no write, and marks
`stamped_at`.

Nothing but the tags inside the file is at stake. A confirmed proposal
writes `node_locations` in the request, so the asset keeps its place in
the app whether or not the file was stamped; only the file's own place
tags are left behind, until the worker drains them or restarts and
re-queues every unstamped confirmed row.

### Similar assets

`GET /api/v1/assets/{id}/similar` returns other `ACTIVE` or `HIDDEN`
nodes that have a perceptual hash, ordered by Hamming distance to the
source hash, then by id. Defaults are `limit=20` (maximum 100) and
`maxDistance=12` (0 through 64). The source node is excluded.
`TRASHED`, `MISSING` and `ARCHIVED` nodes are not candidates. Companions,
folded or orphaned (`companion_nodes`: folded frames of a timelapse or panorama
set, `.lrf` proxies, `.srt`, `.xmp` and `.aac` sidecars) are excluded
from candidates regardless of parent liveness, and when the source is a folded frame of a set, its own
set's first frame (its active, accepted `FRAME_OF` parent) is excluded
too; other sets' first frames remain candidates. A source
with no perceptual hash returns an empty `assets` list and
`reason` `no_perceptual_hash`. `mode=semantic` ranks by smart-search
frame vectors instead (`docs/smart-search.md` "Similar assets"); the
default `mode=perceptual` is what this section describes. The MCP
`find_similar` tool calls the same handler.

### People

`node_people` (00050) stores `(node_id, person_name)` uniquely, with names of 1–128
characters, `source` (`immich`, `lineage`, `user`, and since 00055 `faces`, `faces_proxy`), optional `immich_person_id`, optional
`source_node_id` (the export for lineage), and `created_at` from `unixepoch()`.
`node_people_hidden` has primary key `(node_id, person_name)` and persists human removals.
Imports replace only Immich rows; human rows and hidden records survive every pass.

The name joins `v_media_nodes_search.meta`; insert/update/delete triggers keep FTS in
step. The four asset list/count queries share an exact `person` filter. People facets
count live, non-superseded nodes. Lineage nominates only differences and chooses a
single accepted parent, copying back from export to source. It removes stale inherited
rows when names, accepted parents or lifecycle states change. Multiple exports naming
the same person on a source use the smallest export id as deterministic provenance.

### Faces

Face recognition is described in [people.md](people.md). Its tables (00054, 00072 and 00146) are auxiliary;
all FKs are `RESTRICT`.

- **`face_clusters`**: one row per person, named (`person_name`, unique case-insensitively)
  or not, plus `hidden`. It holds the float32 **sum** of its members' normalised
  embeddings (`embedding_sum`, 512 × 4 bytes little-endian) and their count `n`. The
  direction of the sum is the centroid. Storing the sum lets a member be removed or moved
  exactly.
- **`face_appearances`**: one row per person per asset, a track of the same face across the
  sampled frames. It holds the mean embedding, the best face (`best_frame_ms`, box `x1..y2`
  as fractions of the frame), `first_ms`/`last_ms`/`frames`, `state` and `assigned_by`.
  - States: `ASSIGNED` (by `auto` or `user`), `NEEDS_REVIEW` (a proposal for `cluster_id`),
    `UNNAMED`, `REJECTED`.
  - Only `ASSIGNED` and `UNNAMED` rows count towards their cluster's sum. The embeddings of
    those rows are also the individual faces the matcher compares a new face with.
  - Ids are `AUTOINCREMENT` because crops are files named by id and must never be reused.
- **`face_rejections`**: `(appearance_id, cluster_id)` pairs a person ruled out. The matcher
  skips those clusters, and a rescan carries the pairs over to the same person's new face.
  An unnamed cluster left with no faces (n = 0) is removed with its rejections on every
  refresh. A named one is only removed when a person's own reject or move took its last
  face (`DeleteFaceClusterIfEmpty`, audited as `face.forgotten`). After a rescan it stays,
  with no faces, until forgotten. Moving or confirming a face into a cluster deletes any
  rejection of that pair.
- **`face_scan_state`**: one row per scanned node, with `DONE`/`SKIPPED`/`FAILED`, `attempts`,
  `model`, `stamp` (`mtime_unix:size_bytes`) and `sampling` (`<scan version>:<interval>:<cap>`).
  - `ListFaceScanCandidates` rescans a node when its stamp or model differs, and a video
    when its `sampling` differs from the current one (a still image never).
  - It retries `FAILED` until 3 attempts.
- **`face_same_person_dismissals`**: `(cluster_a, cluster_b)` pairs, ascending, that a person
  said are different people. The ids are snapshots without a FK (cluster ids are never
  reused). A merge moves them to the surviving cluster; every path that deletes a cluster
  (merge, forget, emptied by a reject, move or refresh, wipe) deletes its rows.
- **`face_name_suggestions`** stores the proposed name, rationale (up to 500 characters),
  source user and optional PAT, and review state. The appearance FK is `RESTRICT`.
  The `cluster_id` snapshot has no FK because the original cluster can be deleted while
  the suggestion waits. The unique `(appearance_id, cluster_id, name)` key uses
  `COLLATE NOCASE` on the name so a dismissed name cannot reappear in another case.
- **`v_face_name_suggestion_targets`** selects `UNNAMED` appearances in visible clusters
  with no person name, on live nodes (`lifecycle_state` other than `ARCHIVED` or `TRASHED`)
  with `superseded_by IS NULL`. Pending suggestions are reviewable only while the
  appearance still belongs to the snapshotted cluster and qualifies for this view.

### Smart search

Smart (semantic) search is described in [smart-search.md](smart-search.md). Its tables
(00056) are auxiliary; all FKs are `RESTRICT`.

- **`node_clip_frames`**: one CLIP image embedding per sampled frame (`frame_ms`; a still has
  one frame at 0), float32 little-endian and L2-normalised, with the `model` that produced it.
  A completed rescan deletes the node's frames (of any model) and inserts the new ones in the
  same transaction; a `FAILED` or `SKIPPED` scan leaves them alone.
- **`clip_scan_state`**: like `face_scan_state`: `DONE`/`SKIPPED`/`FAILED`, `attempts`,
  `model`, `stamp` (`mtime_unix:size_bytes`), `version` (`smartsearch.EmbedVersion`), `sampling` (`<interval>:<cap>` a video was embedded with), `frames`.
  `ListClipScanCandidates` rescans a node when its stamp, model, or embed version differs, when a video's sampling differs from the current settings, and
  retries `FAILED` until 3 attempts (resetting attempts when stamp, model, version, or sampling changes).
  It also lists a node whose `node_metadata` `quality:version` is stale, to recompute its
  quality scores ([smart-search.md](smart-search.md) "Quality scores"). Candidates are
  live images and videos on every tier, except targets of an active, accepted `PROXY_OF` edge.

- **`tag_rules`** (00058): a CLIP text prompt (`prompt`) that assigns `tag` (source `auto`)
  to every indexed node whose best frame scores at or above `threshold`, while `enabled`.
  Several rules may share a tag; a node then holds it at the best matching score. The
  smart-search worker keeps the `auto` rows in step (per node after a scan, and a batched
  sweep after a rule change); see [smart-search.md](smart-search.md) "Tag rules".
- **`tag_rule_suggestions`** (00061): the last tag-rule suggestion job's proposals, one row
  per vocabulary prompt (`prompt` PK) with its German `tag`, the `threshold` it was counted
  at, `match_count` and up to five `sample_node_ids` (JSON, best first). The job itself is a
  `scan_jobs` row of kind `TAG_SUGGESTIONS` (no storage location; `files_seen` = prompts
  scored, `files_failed` = prompts not encoded).

The asset list queries take the search result as a JSON parameter (`smart`, an array of
`[id, score]` pairs). A `LIMIT -1` CTE over `json_each` materialises it once; the list
`LEFT JOIN`s it (SQLite builds an automatic index on the id), keeps only matched rows, and
sorts by its score for `sort=relevance`. `ListMediaNodeIDsSearch` and
`ListMediaNodeIDsFiltered` are the id-only variants of the two list paths: smart search scores
only the ids they return.

`RefreshPeopleTx` keeps `node_people` in step after every change:

- one `faces` row per assigned, named, visible person;
- one `faces_proxy` row per accepted `PROXY_OF` child;
- never a name in `node_people_hidden`;
- never replacing a name the node already has from another source.

### Collections

A smart collection (00060, issue #699) is a saved search over the asset list. `saved_searches`
stores the filter params of `GET /api/v1/assets` as a JSON object in `query_json`, never the
matching assets, so opening one runs the live list query and new matching footage appears
without anyone adding it. Two hand-picked lists (00085, `saved_search_items`) correct it at the
edges.

- **Membership:** (matches the filter AND not excluded) OR included. Every list and count query
  variant applies it (`media_nodes.sql` and the id-only smart-search variants in
  `smart_search.sql`) when `GET /api/v1/assets` gets `collection=<id>`, with the request's other
  params as the filter. The caller must see the collection (404 otherwise). `/{id}/assets`,
  `/{id}/count` and so MCP's `get_collection_assets` set the param themselves. An included asset
  skips every filter, companion folding and semantic-search match included, but not the
  lifecycle rule: it is not listed while `ARCHIVED` or `TRASHED` unless the filter names that
  state, and a superseded or purged node is never listed. `collection` is never stored in a
  `query_json`.
- **Empty filter:** a stored query of `{}` means hand-picked only. The filter part matches
  nothing, whatever other params the request has, so the collection holds exactly its includes
  (nothing at first). Before 00085, `{}` matched every asset.
- **Preview:** `collectionPreview=true` (a boolean on `GET /api/v1/assets`, `/assets/groups` and
  the metadata export, with `collection` set) computes membership as if the request's own filters
  were the stored query: the collection is hand-picked only exactly when the request carries no
  stored-type filter (the keys under "What is stored"). The web list sends it in edit mode ("Edit
  filters"), so it shows what saving those filters would hold, whatever the stored query is.
  Without it, membership follows the stored query. It is request-only, never stored, and has no
  effect without `collection`.
- **Publishing** (`saved_searches.publish_enabled`, 00131): a collection with it on is a publish
  rule and is always shared (CHECK). `PUT /api/v1/collections/{id}/publish` with `{enabled, token}`
  switches it; only an admin may, and only an admin may change or delete a publishing collection.
  Changing its filters or items needs the `token` of a `POST /api/v1/publish/preview`, and the
  filters `smart`, `lifecycleState` and `published` (a rule cannot depend on its own result) are refused. See `docs/curation.md` 3.4 and 7.2.
- **Items:** `POST /api/v1/collections/{id}/items` with `{add: [nodeId...], remove: [nodeId...]}`
  (at most 500 each, at least one id in total, no id in both). `add` sets an `INCLUDE` row and
  `remove` an `EXCLUDE` row, each replacing the other. An unknown id is a 422 and nothing is
  written. The id of a superseded node picks its current successor. Owner and person only, one
  transaction, audited as `collection.items_changed` with the counts of rows that changed, broadcast on the SSE
  hub. It returns the collection, whose `includedCount` and `excludedCount` leave out superseded
  and purged nodes. They are the sizes of the two lists, not the collection's asset total.
- **Bulk edits:** `POST /api/v1/assets/bulk` takes `collection` and `collectionPreview` in its
  `filter`, with the meaning they have on the list. It resolves the filter through the list's own
  code (`prepareAssetSearch`, then `listAssetIDs` with stacking off), so a bulk edit changes
  exactly the assets `GET /api/v1/assets?collection=<id>&stack=false` lists for the same filters:
  includes in, excludes out, and the same `q` hits in transcripts and on-screen text. The caller
  must see the collection (404 otherwise), checked before any batch is written. Paging with
  `afterId` runs over the sorted ids of that set. Adding to and removing from a collection still
  take ids.
- **Smart search:** included assets are ranked apart from the filter matches, so they never
  take a `smartSearch.maxResults` slot.
- **Supersede:** when a node is superseded, its items are copied to the successor in the same
  transaction. An item the successor already has is kept.

- **What is stored:** only the list's filter keys (`q`, `smart`, `tag`, `person`, `location`,
  `cameraMake`, `cameraModel`, `graphStatus`, `lifecycleState`, `storageLocationId`, `unlinkedOnly`,
  `uploadedByUserId`, `capturedFrom`, `capturedTo`, `addedFrom`, `addedTo`, `minRating`, `label`, `undescribed`,
  `hasMetadataConflicts`, `editedNotExported`, `editOutdated`, `pick`, `minQuality`, `minAltitude`, `maxAltitude`, `hdr`, `colorProfile`, `orientation`, `fps`, `includeCompanions`,
  `mediaType`, `minDuration`, `maxDuration`).
  `httpapi.validateListParams` reads them off `ListAssetsInput`'s query tags and applies the
  same `maxLength`/`enum`/`minimum`/`maximum` rules Huma does, plus the list's metadata
  checks (`metadataFilterParams`). The capture bounds are RFC 3339 strings. The collection
  API uses an inclusive `capturedFrom` and an exclusive `capturedTo`, with the end strictly
  after the start when both are supplied. The asset list shows the bounds as local calendar
  days with an inclusive end. `minRating` is an integer from 1 to 5 (0 clears the filter), and
  `label` is a string. An unknown key or a bad value is a 422.
  `limit`, `offset`, `sort`, `collection`, `collectionPreview`, `groupBy`, `tzOffsetMin` and `stack` belong
  to the request that opens a collection and are stripped. Zero values (no filter) are dropped, so the stored object is
  minimal. `uploadedByUserId` is a literal user id: a shared "Anna's uploads" means Anna for
  every reader.
- **Lifecycle:** like the asset list, a collection without `lifecycleState` lists every state
  but `ARCHIVED` and `TRASHED`, whatever other filters it has; those two are listed only when
  `lifecycleState` names them.
- **Visibility:** a collection is private to `user_id` unless `shared = 1`, which makes it
  readable by every user. Every read by id (`GetVisibleSavedSearch`) takes the caller and
  applies that rule, so a private collection of another user is a 404, not a 403.
- **Writes:** create, update (rename, replace the query, toggle `shared`) and delete are for
  the owner, and a person only (assistants and `mcp:*` tokens read). An admin may also delete
  a shared collection. Each write is audited (`collection.created`, `collection.updated`,
  `collection.deleted`) and broadcast on the SSE hub.
- **Counts:** `GET /api/v1/collections` carries no asset totals. Each collection's total comes from
  `GET /api/v1/collections/{id}/count`, the list's own count query, so one slow or failing
  collection never breaks the list. `GET /api/v1/collections/{id}/assets` is the asset list
  with the stored filters and hand-picked lists plus the request's `limit`, `offset` and `sort`.
- **Semantic search:** with a saved `smart` prompt, both the count and assets endpoints rank
  the assets that pass the other filters and use the same capped match set. The assets default
  to relevance order. Both endpoints return 503 when smart search is unavailable, including
  when it is disabled. The collections list can still show the saved queries.

## Companion files

The rule is defined once, in the view `companion_nodes(node_id, parent_id)` (00086), which
every query that hides or cascades companions reads. It has one row per companion and parent,
and does not look at either node's `lifecycle_state`. It filters `companion_edges`, which holds
the type and extension rule for edges in any state, for callers with their own edge-state rule:
a version collision also copies `REJECTED` ones, and the transcript audio-companion lookups take
accepted ones only. Add a new kind of companion to `companion_edges` only.

- **Companion:** the target of an active (`is_active = 1`), non-`REJECTED` edge of one of
  these types. Extensions are normalized using `lower(ltrim(file_ext, '.'))`. A file
  without a qualifying edge is a normal asset.

  - `PROXY_OF` for `.srt` and `.lrf` targets.
  - `PROJECT_SIDECAR` for `.xmp` targets.
  - `DERIVED_FROM` from a video to an `.aac` target. The audio keeps its own transcript.
  - `FRAME_OF` for any target, the frames of a timelapse or panorama set. A `NEEDS_REVIEW`
    one does not fold its target.
  - `CAMERA_PAIR` from a still RAW (`arw cr2 cr3 nef dng raf rw2 orf pef srw`) to a `jpg`, `jpeg`,
    `heic` or `heif` target, the camera's own still of an in-camera RAW+JPEG pair (00115). A
    `NEEDS_REVIEW` one does not fold its target. The extension list matches `rawExts` in
    `internal/mediatype/mediatype.go`.

- **Live parent:** an edge source whose `lifecycle_state` is `ACTIVE` or `HIDDEN`.
- **Folded:** a live (`ACTIVE` or `HIDDEN`) companion with at least one live parent. Hidden from
  the default `GET /api/v1/assets` list and count (on both the search and filtered paths), and
  included when `includeCompanions=true` is passed (with `orphanedCompanion: false`).
- **Orphaned:** a companion with no live parent (every parent is `MISSING`, `TRASHED`, or
  `ARCHIVED`). Listed in `GET /api/v1/assets` under its normal lifecycle filter and flagged
  `orphanedCompanion: true` on both `GET /api/v1/assets` and `GET /api/v1/assets/{id}` (batched
  per page via `ListOrphanedCompanionIDs`). Because trash, restore, purge, and supersede
  cascade from a parent to its companions, "orphaned" only results from changes outside
  branchDAM (a parent deleted or moved on disk, or an unmounted drive) or an explicit
  single-companion restore.
- **Location exclusion:** map pins and country/city/place facets in `node_locations.sql` exclude
  every `ACTIVE`/`HIDDEN` companion, folded or orphaned, regardless of parent liveness or
  `includeCompanions`.

## Version stacks

The asset list folds an original's versions into one row. The rule is defined once, in the
view `version_edges(parent_id, node_id)` (00092): an active (`is_active = 1`),
`AUTO_ACCEPTED` or `CONFIRMED` edge of type `DERIVED_FROM`, `FINAL_EXPORT`, `CAMERA_PAIR`,
`PROXY_OF` or `DUPLICATE_OF` that is not a companion edge (`companion_edges`; companions are folded as
above).

- **RAW+JPEG cover:** for pair edges that are not folded as companions (`DERIVED_FROM` or
  `FINAL_EXPORT`; accepted `CAMERA_PAIR` edges from a still RAW to a `jpg`/`jpeg`/`heic`/`heif`
  enter `companion_edges` in 00115 and are excluded from `version_edges`), the JPEG of an in-camera
  pair is the cover row and the RAW folds under it.
  A pair edge is a version edge of type `DERIVED_FROM` or `FINAL_EXPORT` from a still RAW
  (`arw cr2 cr3 nef dng raf rw2 orf pef srw`) to a `jpg`, `jpeg`, `heic` or `heif`, where both
  nodes have `captured_at_corrected_unix` and the two differ by at most 2 seconds. The view
  (00102) emits it reversed (`parent_id` = the JPEG). Only the RAW's pair edge with the lowest
  target id is flipped; a later export of the same RAW stays its child and so folds under the
  RAW, which folds under the cover. The extension list is hardcoded in the view and must be
  kept in sync with `rawExts` in `internal/mediatype/mediatype.go`. `media_edges`, the lineage
  graph, pruning and the agent API still see RAW → JPEG. `version_edges` is the `UNION ALL` of two
  plain views, `version_edges_cover` (the reversed pair edge) and `version_edges_rest` (every other
  version edge); it may emit the same `(parent_id, node_id)` pair twice, so consumers dedupe or use
  `EXISTS`. A `node_id`/`parent_id` predicate in a direct subquery is pushed into both and seeks
  `ix_media_edges_target` or the source index. SQLite materializes the compound view when it is
  joined inside a recursive CTE, so the stack walks (`ListStackPairs*`) step through the two plain
  views directly with `UNION`, which also terminates a loop among version edges. Keep both views
  plain (no CTE, no compound select) when editing them. A future migration that rebuilds
  `media_edges` or `media_nodes` must drop and recreate all three views (`version_edges`,
  `version_edges_cover`, `version_edges_rest`), not just `version_edges`: SQLite validates the
  plain views on the rebuild and fails with `error in view version_edges_cover: no such table:
  main.media_edges`.
- **Folding is relative to the result set.** The list's filters (including `q`, `smart`,
  `collection` and companion folding) are applied first. A node in that set is folded when a
  version parent of it is also in the set. A search matching only an export still lists the
  export; a filter matching the original and its exports lists only the original.
- **Root:** a node in the set with no version parent in the set. Only roots are rows, and
  `total` (and the `/assets/groups` counts and offsets) count rows.
- **`stackCount`:** the root's descendants in the set, reached through version edges over
  nodes in the set only. A node with two parents is counted under each.
- **`GET /api/v1/assets/{id}/stack`** takes the list's filters and returns the descendants
  of `{id}` in the set, in capture order (unknown capture time last).
- **`stack=false`** lists every node, with no `stackCount`. Stacking is on by default for
  `GET /api/v1/assets` and `/assets/groups`. It is a view setting, so a collection never
  stores it. MCP `search_assets`, the collection count and assets routes and the metadata
  export do not stack.
- **Bulk actions:** an action that names a stacked row by id applies to that asset only. A
  filter-targeted action (`filter`, "select all matching") applies to every asset in the
  set, folded or not.

In the stacked list queries the filtered set is the `filtered` CTE, evaluated once; the outer query
keeps the roots. The anti-joins use `EXISTS` against the CTE on purpose: `IN (SELECT ...)`
makes SQLite run the filters a second time, or probe the parent index once per node of the
set, which is quadratic. With `stack=false`, dedicated unstacked queries skip the `filtered`
CTE and query `media_nodes` directly (preserving early `LIMIT` termination on the default
`id DESC` sort).

### Inbox (migrations 00122, 00128)

`inbox_items` holds one row per file `internal/inbox` sees in the `inbox: true` location. `size_bytes` and
`mtime_ns` are the last observation: a file is processed once a second poll sees the same values, and a change
sends the row back to `WAITING`.

| `state` | Meaning | `reason` |
|---|---|---|
| `WAITING` | Not processed yet, changed since, or retried | NULL |
| `HELD` | Waits for a person | `no_match`; `several_matches` (listed in `candidates_json`; the list may be partial when the candidate query filled its page); `too_many_candidates` (the candidate query filled its page and none of the rows read can be listed); `missing_capture_data`; `final_manifest` (a render manifest waiting for its video to be filed); `render_missing` (a render manifest with no video here); `duplicate_unverified` (a node records these bytes, but its file does not prove it) |
| `FILED` | The archive holds the bytes (`filed_node_id`); the inbox file was removed. History: kept, and outside the one-open-row-per-path index | `duplicate`; `edit`; `final` (a film or its manifest) |
| `DISMISSED` | A person dismissed it; kept until the file changes | NULL |
| `FAILED` | The server could not finish | `read_error`; `filing_failed` (nothing was filed); `remove_failed` (in the archive, but the inbox file was kept) |

The row of a `WAITING`, `HELD` or `FAILED` file that disappears is deleted, the one exception to rows never being
deleted: it describes a file that was never ingested. A device upload sets `agent_id` to the authenticated
pairing and `origin_kind` to `agent` or `mobile`; a file dropped into the folder is `share` with no device.
`candidates_json` is for later steps (`docs/curation.md` 5). `full_hash` and `(agent_id, state, id)` are
indexed for the upload's lookups.

### Publish overrides (migration 00123)

`publish_overrides` holds at most one row per file: a person's choice about publishing it
(`docs/curation.md` 3.2 and 3.3). `action` is the manual `PUBLISH` or `UNPUBLISH`, NULL when there is none,
`pinned` keeps an original visible beside its edits. `user_id` records who last changed the row, and
`updated_at` when. Clearing a choice sets `action` to NULL and leaves the row in place.

### Edit versions (migration 00135)

`edit_versions` (`node_id` PK, `original_node_id`, `export_name`, `sequence`, unique on the last three; both ids
FK RESTRICT) records each edit filed from the inbox. `export_name` is the inbox file name, lowercased, and
`sequence` the N of `<original stem>_edit_N`. Publishing shows only the highest live (`ACTIVE` or `HIDDEN`)
sequence per `(original_node_id, export_name)`. A superseded node's row, and the rows of edits made from it, move
to the successor. Such a node also keeps the arrival bytes' `ingest_full_hash`, `ingest_fast_hash` and
`ingest_size_bytes`, so sending the same export again files nothing.

### Finals and `USED_IN` (migration 00137)

`finals` (`node_id` PK, `rendered_at`, `manifest_node_id`, both ids FK RESTRICT) marks a finished film
(`docs/curation.md` 5.4). `rendered_at` is the render's file time. The same migration rebuilds `media_edges`
so `relationship_type` also allows `USED_IN`, from a clip (source) to a film (target).

- **Filing:** the inbox files a video that has a `.dam.json` beside it, or one a person files with
  `{"as": "final"}`, to `finals/yyyy/yyyy-mm-dd/<render name>` (the manifest's `film_date`, else the file
  time in UTC) in the writable Tier-3 location
  with the lowest id, adding `_2`, `_3` on a collision. The manifest goes beside it. Manifests are not treated as
  duplicates of each other; where identical bytes are already a live node, `manifest_node_id` points at that node.
- **Links:** the manifest's references are stored in `node_references` on the film. Each one that resolves
  (with `pathRewrites`) becomes a `USED_IN` edge, resolver `render_manifest`, `AUTO_ACCEPTED` at 1.00. The others
  stay and link when the clip arrives. A person can add `USED_IN` edges through the edge routes.
- **Render jobs:** `resolve_renders` keeps the jobs of `POST /api/v1/agent/resolve-snapshot`, the first version
  of each. A job whose film is found by fast hash, size and duration adds the `finals` row (`manifest_node_id`
  NULL) and `USED_IN` edges with resolver `resolve_render`, `AUTO_ACCEPTED` at 1.00
  (`docs/agent-api.md` 2.1).
- **Timeline names:** a snapshot may suggest a `USED_IN` edge from a timeline node to a film, resolver
  `resolve_timeline_name`, `NEEDS_REVIEW` at 0.60. Once confirmed, the film's `finals` row and clip edges (same
  resolver, `AUTO_ACCEPTED` at 1.00) are made once; `clipsLinkedAtUnix` in the timeline edge's evidence records it.
  A timeline is not a clip: the review list leaves its edge out.
  A published copy is never a candidate for these references (`docs/integrations.md`, previous-path and basename matching).
- **Not a version:** no view, publish group, trash or restore cascade, prune query, tag, people or metadata
  inheritance, or export master path follows `USED_IN`. A resolver never proposes `DERIVED_FROM`,
  `FINAL_EXPORT`, `PROXY_OF`, `DUPLICATE_OF`, `FRAME_OF` or `CAMERA_PAIR` into a film; a person still can.
- A successor node copies its predecessor's `finals` row and clip references. `CONFIRMED` and `REJECTED`
  `USED_IN` edges are copied too, and so are the accepted `resolve_timeline_name` clip edges, which are never
  made again.
- The list and collection filter `final=true` keeps films.

### Archive moves (migration 00140)

`archive_moves` records each "Move to archive" of a file that was only in exports (`docs/curation.md` 5.4), so
that removing the exports file survives a restart.

| Column | Purpose |
|---|---|
| `source_node_id`, `archive_node_id` | The exports node and its archive copy (both FK RESTRICT) |
| `path`, `size_bytes`, `mtime_ns`, `full_hash` | The exports file as it was copied; it is removed only while all of these still match |
| `archive_hash` | The bytes filed in the archive; the archive copy and the published copy must both hold exactly these |
| `manifest_node_id`, `manifest_path`, `manifest_size_bytes`, `manifest_mtime_ns`, `manifest_hash`, `manifest_copy_path` | The `.dam.json` beside the file and its archive copy; NULL, empty or zero without one |
| `state`, `note` | `PENDING`, `REMOVED`, or `KEPT` (left in exports for good; `note` says why) |
| `created_at`, `updated_at` | |

A partial unique index allows one `PENDING` row per `source_node_id`.

### Archive re-path journal (migration 00078)

| Table | Columns | Purpose |
|---|---|---|
| `repath_moves` | `storage_location_id`, `node_id` (NULL for an unindexed companion), `from_path`, `to_path`, `size_bytes`, `mtime_ns`, `state` (`PENDING`/`COMMITTED`), `created_at` | One row per file of a group being moved. `PENDING`: the node path is not updated, recovery rolls back. `COMMITTED`: it is (set in the same transaction), recovery finishes. Deleted once the file has one name again. |
| `repath_runs` | `storage_location_id`, `started_at` | The location held by the apply run in progress. Cleared at startup. |

A row in either table for a location stops any scan job from being created for it
(`docs/operations.md` "Applying an archive re-path").

### Node path history (migration 00091)

`node_path_history` (`id INTEGER PRIMARY KEY`, `node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT`, `file_path TEXT NOT NULL`, `replaced_at INTEGER NOT NULL`, `origin TEXT`, `verified INTEGER`, `UNIQUE(file_path, node_id)`) records a node's previous `file_path` in the same writer transaction whenever its path changes to a different value (`UpdateNodePathForRepath`, `RebaseMissingNodePath`, and `RebaseNodePathByUUID`). `db.RecordNodePathHistory` skips empty or unchanged paths; on `ON CONFLICT(file_path, node_id)` it replaces `replaced_at`, `origin` and `verified`, so a row describes the latest move away from that path. `origin` (`CHECK IN ('repath','refile','watcher','scan','agent')`) is who changed the path: `internal/repath`, `internal/uploadrefile`, the watcher's move detection, the commit path's move detection (`scan`), or a device (`agent`: `/agent/rebase` and the node-moved and path-rebased events). `verified` (`CHECK IN (0,1)`) is whether the server verified the bytes at the new path: 1 for `repath`, `refile` and a watcher or scan move matched by full hash, 0 for a move matched by fast hash alone and for every `agent` move. Both are NULL for rows written before `00125`, except repath rows that migration could prove from a `repath.applied` audit event. Indexed on `file_path` (`idx_node_path_history_file_path`). `ListLiveNodesByPreviousPath` lets `resolveReferenceTarget` match project-file and render-manifest references against a moved node's previous paths (rewritten path first, then raw path) after exact and `pathRewrites` lookups miss and before the basename fallback.

The one-off startup repair of non-canonical paths (`pipeline.RepairNonCanonicalPaths`,
`docs/operations.md` "One-off path repair") rewrites both `media_nodes.file_path` and this table's
`file_path` to `filepath.Clean` form. It changes a spelling, not a path, so it adds no history row.

### Worker fingerprints (migration 00076)

`worker_fingerprints` (`worker TEXT PRIMARY KEY`, `fingerprint TEXT NOT NULL`,
`updated_at INTEGER NOT NULL DEFAULT (unixepoch())`) stores one SHA-256 digest
of the last-seen usable engine and tool configuration per enrichment worker
(`transcription`, `ocr`, `smartSearch`, `faces`, `summaries`). At the start of
each usable `Run`, if a stored fingerprint differs from the current one, one
writer transaction resets that worker's `FAILED` rows (`attempts = 0`) and
updates the fingerprint atomically. On the first run after upgrade (no stored
row), the fingerprint is stored without re-queueing. For `summaries`, the API
key enters as an HMAC-SHA256 under `BRANCHDAM_SECRET_KEY` when set, or presence
only (`set`/`none`) otherwise; no secret or unkeyed hash is stored.
The table also holds one marker that is not a worker: `path_canonicalisation`,
written once the path repair above has finished.
