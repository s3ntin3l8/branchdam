# Operations

Day-2 reference: what's running, how to upgrade safely, how to back up, and what to check when
something looks wrong. For first-time bring-up, see [`deploy.md`](deploy.md); for what every
config key does, see [`configuration.md`](configuration.md).

## What's running

Everything below is one process (`cmd/branchdam`), started by the `start*` functions in `cmd/branchdam/` and joined by `run()` (`shutdown.go`). There
is no separate scheduler or sidecar to operate.

| Component | Cadence | Config gate | Log signal |
|---|---|---|---|
| HTTP server (SPA + REST + SSE) | always on | — | `listening addr=...` |
| Watcher supervisor (`internal/pipeline.WatcherSupervisor`) | continuous, per location | `storageLocations[].watch: true` | started only if any location opts in; per-location fsnotify events aren't logged individually |
| Sweeper supervisor (`internal/pipeline.SweeperSupervisor`) | periodic, per location (`sweepIntervalSecs`, default 10 min) | `storageLocations[].sweep: true` | same as above |
| Sidecar write-back (`httpapi` `sidecarWriter`) | debounced, about 5s after a curated-metadata edit | `storageLocations[].writeSidecars: create` or `merge` (or the Storage Health per-location override, applied live) | `sidecar write-back failed ...` on errors; every write is a `sidecar.written` audit row |
| Immich sync worker (`internal/sync.Worker`) | polls `remote_sync_state` every 10s, batches of 16 | `immich.apiUrl` + `immich.libraryId` both set and resolved | `sync: immich worker started libraryID=... exportPath=...`; absent entirely if not configured |
| Agent `event_queue` drainer (`internal/agent.Drainer`) | always on, one query per tick even when idle | none — one global queue, no per-location toggle | — |
| Probe re-read worker (`internal/reprobe.Worker`) | one file at a time; a pass that refreshed nothing sleeps 10 min, one that made progress continues after a short pause; paused while a scan runs; a file that fails is not read again for 1 h, doubling with each further failure up to 7 days | always on, on every active non-virtual location whatever its `sweep`/`watch` settings; idle when no node has a stale `probe_fingerprint` | `reprobe: pass finished refreshed=... skippedChanged=... failed=... remaining=...` (only for a pass that did work) |
| Camera-name worker (`internal/cameranames.Worker`) | once at startup, then after every `cameraNames` save; keyset batches of 200, one short writer transaction per batch, resumable through `pending_camera_name_reapply` | always on | `camera names: re-apply failed ...` on errors; idle when the queue is empty |
| Thumbnail worker (`internal/thumbs.Worker`) | polls `media_nodes` for `PENDING` every `thumbnails.intervalSecs` (default 5s), batched | `thumbnails.enabled` (default `true`) | `thumbs: worker started cacheDir=...`; absent entirely if disabled or the cache dir couldn't be created |
| Hash and probe pools (`internal/workers.Pool`) | on demand, as ingest submits files | always on; sized by `ingest.hashWorkers` (or the legacy `workers.hashWorkers`) / `ingest.probeWorkers` | `exiftool not found on PATH ...` / `ffprobe not found on PATH ...` at startup if a tool is missing |
| People and tag lineage loop (`internal/sync.Supervisor`) | after library changes, at most once every 10s; Immich people import every 6h | always on; the import needs the Immich sync worker configured | `sync: people lineage`, `sync: tag lineage`, `sync: import Immich people` warnings on errors |
| Publish reconciler (`internal/publish.Worker`) | at startup, on new publish marks and every 10s; a full pass daily | `publish.enabled`; while off it only drops the dirty marks | `publish: pass failed`, `publish: conflict, leaving the file alone ...` on problems |
| Trash retention worker (`internal/prune.TrashWorker`) | at startup, then hourly | `trash.retentionDays` (`0` unlinks nothing) | `trash: pruned expired files purged=... freedBytes=... nodesPurged=...` (only when something was purged) |
| Inbox poller (`internal/inbox.Poller`) | every 10s | idle unless a location has `inbox: true` | `inbox: removed a file the archive already holds ...`; `inbox: poll failed` on errors |
| Rehash worker (`internal/rehash.Worker`) | 2s between batches, 5 min when idle | always on | `rehash: file matches the agent-asserted full_hash ...`; a `WARN` on a mismatch or unreadable file |
| Hash backfill (`internal/hashbackfill.Worker`) | 2s between batches, 5 min when idle; paused while a scan runs | always on, for what `workers.fullHashPolicy` covers; concurrency `ingest.hashBackfillConcurrency` | `hashbackfill: full_hash computed ...` |
| Preview clip worker (`internal/thumbs.ClipWorker`) | continuous while work remains, else every 30s; paused while a scan runs | `thumbnails.enabled` and `thumbnails.previewClips` | nothing at startup; `thumbs: preview clip failed ...` on errors |
| Capture offset worker (`internal/captureoffset.Worker`) | at startup, when kicked, and every minute | always on | `capture offset: pass failed` on errors |
| Geotag worker (`internal/geotag.Worker`) | every 2 min, and soon after library changes (at least 10s apart) | `metadata.autoLocation` (queued file stamps still drain when off) | `geotag: suggestion pass examined rows and proposed nothing ...`; `geotag: pass failed` on errors |
| Capture clock worker (`internal/captureclock.Worker`) | at startup, after a settings save, and every minute | always on | `capture clock: refresh failed` on errors |
| Face worker (`internal/faces.Worker`) | every 5 min, or at once on a settings change or rescan | `faces.enabled` and `faces.mlUrl` | `faces: re-queued items after config or decoder change ...`; `faces: pass failed` on errors |
| Smart search worker (`internal/smartsearch.Worker`) | every 5 min, or at once on a settings change | `smartSearch.enabled`, `faces.mlUrl` and `smartSearch.model` | `smartsearch: re-queued items after config or decoder change ...`; `smartsearch: pass failed` on errors |
| Transcription worker (`internal/transcribe.Worker`) | every 5 min, or at once on a settings change | `transcribe.enabled`, `transcribe.url` and `transcribe.model` | `transcribe: re-queued failed items after config change ...`; `transcribe: pass failed` on errors |
| Summary worker (`internal/summarize.Worker`) | every 5 min, or at once on a settings change | `llm.enabled`, `llm.summaries.enabled`, `llm.baseUrl` and `llm.model` | `summarize: re-queued failed items after config change ...`; `summarize: pass failed` on errors |
| OCR worker (`internal/ocr.Worker`) | every 5 min, or at once on a settings change | `ocr.enabled` and `ocr.url` | `ocr: re-queued items after config or decoder change ...`; `ocr: pass failed` on errors |
| Capture-time zone backfill (`internal/tzbackfill.Worker`) | on demand, one job at a time, started from Settings | none | `tzbackfill: ready tzDatasetVersion=...` at startup |
| Upload staging cleanup (`internal/tusupload.Store`) | at startup, then hourly; removes partial uploads after 24h | always on | `tusupload: reclaimed expired partial uploads count=...` |

**Probe re-read failures.** A file the probe re-read worker cannot open, stat, resolve or commit (deleted
since it was indexed, an offline share whose mountpoint still exists) is recorded in `reprobe_attempts` and
left alone until its backoff expires: 1 h after the first failure, doubling each time up to 7 days. A change
to the node's size or mtime, or to the probe fingerprint (a probe change, or `exiftool`/`ffprobe` appearing),
makes it a candidate again at once. Only the first failure of a file is logged at `WARN`; later ones are
`DEBUG`. The failed files are listed on the Processing page under "Probe re-read", where Retry clears the
wait; the worker takes them up on its next pass (up to 10 minutes later when it is idle). A file whose size
or mtime on disk no longer match its node is not a failure: it is left to the next scan.

**Failed agent events.** An event from a paired device that fails for good (a fatal error on the first
attempt, or 20 failed attempts) changes nothing in the library, and the device is not told. It is listed on
the Processing page under "Agent events" with its event type, device and error. After correcting the cause,
**Retry** (one event) or **Retry all** puts it back in the queue with a fresh retry budget; the drainer takes
it up on its next pass. A move, delete or restore that a newer change to the same node has overtaken (a later
processed event from the same device, or the node being created, moved, trashed or restored since, by an
`/agent/rebase` or in the web UI) is shown as
"Superseded by a later event" and stays failed, so that a retry cannot undo the newer change. The drainer
checks again before applying a re-queued event.

A manual scan (`POST /api/v1/scan`) runs as its own tracked goroutine (`pipeline.ScanTracker`)
independent of the above; it's what the Ingest Jobs page shows.

**Docker image size:** the runtime image ships both `ffprobe` and `ffmpeg` (statically built,
`mwader/static-ffmpeg`, pinned by digest — see the Dockerfile's ffprobe/ffmpeg stage comment).
Adding `ffmpeg` (#224, for video poster-frame thumbnails via
`probe.Prober.ExtractVideoPoster`/`internal/thumbs.Cache.Generate`) adds one more static binary
versus `ffprobe` alone — measured against the exact pinned digest, `ffmpeg` is ~134MB
uncompressed (about the same as `ffprobe` itself) and ~55MB gzip-compressed, so that's roughly
what the final image grows by on disk and what a registry pull transfers, respectively — a
deliberate, documented tradeoff against copying just the smaller `ffprobe` binary from the same
base stage, not an oversight. This is why video thumbnail support wasn't bundled into the
original thumbnail-cache work (PRs #218–#223): it was a scope decision about the image, not a
missing feature.

## Response compression

The server gzips responses itself when the client sends
`Accept-Encoding: gzip`, so no reverse proxy setting is needed. It compresses
JSON API responses and the web app's HTML, JavaScript, CSS, SVG and JSON
files (also plain text and CSV) of at least 1 KiB, and sends
`Vary: Accept-Encoding` with them. Web app files are compressed once per
process and the stored bytes served; `index.html` (the page shell, which is
filled in per request) and API responses are compressed on each request.

It leaves these uncompressed:

- the event stream (`/api/v1/events`) and `/mcp`;
- thumbnails, preview clips, video segments, face crops, media streaming and original
  downloads, and any other image (except SVG), video or audio response;
- uploads, backups, range responses, `HEAD` requests and `204`/`304`
  responses;
- responses that carry a credential, because the length of a compressed secret
  can leak it: sign-in, session, MFA, password reset, user administration,
  access token, pairing and agent handshake routes, `/.well-known/`, the
  publish preview, activate and apply-rules routes, `/api/v1/config`, `/api/v1/settings`, and any response that
  sets a cookie;
- responses with a strong `ETag` or an existing `Content-Encoding`.

## Upgrades

This deployment tracks `ghcr.io/s3ntin3l8/branchdam:latest` on purpose (see
[`deploy.md`](deploy.md#3-composeoverrideyaml)), so a release can roll forward on any
`docker compose pull`, not just when you deliberately choose to upgrade. That has one real
consequence: **goose migrations run automatically at container startup and are one-way.** There is
no `goose down` path wired into the app, and even where a migration technically has a `Down` step,
some are documented as deliberate no-ops (data corrections aren't reconstructible — see
`docs/schema.md`'s note on migration `00006`).

So, every time, in this order:

```sh
# 1. Back up first — see below. Before the pull, not after.
# 2. Then:
docker compose pull
docker compose images branchdam   # record the resolved digest
docker compose up -d
docker compose logs -f branchdam  # watch for migration errors, not just a clean "listening" line
```

Recording the digest (or the `-X main.version` build stamp visible via `GET /api/v1/me` /
the SPA) is what makes "did the last pull cause this?" an answerable question later — a floating
tag with no record of what you were actually running isn't reproducible.

After the upgrade, open **Settings** → **Server Info** and confirm two things match the
release notes / the image digest you just pulled:

- **Version** (from `-X main.version`, exposed at `GET /api/v1/config.version`)
- **UI build** (from `web/dist/BUILD_ID` written by Vite's `branchdamBuildStamp` plugin
  at build time, exposed at `GET /api/v1/config.spaBuildId`; the SPA's own inlined
  `__BRANCHDAM_BUILD__` shows next to it)

If Version matches the new release but UI build does not, the running binary embedded an
older SPA than the one in the freshly-pulled image — most often a cached Docker layer that
didn't rebuild `web/`. Re-pull with `--no-cache` and confirm the new UI build shows up.
A mismatch on UI build between the Settings page and the value `/api/v1/config` returns
means the browser is holding a stale shell: hard-refresh (`Ctrl/Cmd+Shift+R`).

### One-off path repair

Paths stored before device paths were cleaned can be spelled like `/archive/a/./b.mov` or
`/archive/a//b.mov`, which a lookup by `/archive/a/b.mov` misses. The first start after the upgrade
rewrites them (`media_nodes.file_path` and `node_path_history.file_path`) and logs one line,
`path repair: canonicalised stored paths`, with `rewritten`, `collisions` and `skipped` counts.
Nothing is merged or deleted, and later starts neither rescan nor log. `skipped` counts values left
as they were: not an absolute path, outside every location, in a virtual one, reserved (`.trash`,
`.part`, inbox), ending in a segment that cleaning would change (a trailing `/.`), with a `..` after
anything but an existing real directory, running through a file where a directory was, or a history row whose clean spelling the node already has.
While a location cannot be loaded or a path cannot be read (`retryNextStart=true`), or a re-path
move is still being recovered, the repair runs again on the next start.

A warning `path repair: two live nodes are the same path, both left unchanged` names both nodes
(`nodeId`/`nodeUuid` and `otherNodeId`/`otherNodeUuid`) that would end up at `path`: one file
indexed twice. Both rows are left as they were. There is no in-app merge. Take care before
trashing one of the two: both name the same file, so outside a Tier-3 or read-only location trashing
either moves that file into `.trash`. The repair does not revisit them by itself: if only one of a
pair is live later and is still spelled the old way, stop the server, run
`DELETE FROM worker_fingerprints WHERE worker = 'path_canonicalisation';` on the database and start
it again.

## Backup and restore

### Automatic snapshot before a migration

When an existing database has migrations pending, the server first writes a copy of it to
`backups/branchdam-pre-v<from>-to-v<to>-<unix>.db` next to `database.path` (`/data/backups/` by
default), then migrates. The newest `database.preMigrationBackups` snapshots are kept (default 3,
`0` takes none); older ones are deleted after a successful migration, and no other file is touched.
If a migration keeps failing, only the first and the latest snapshot of that attempt are kept. When
an upgrade fails partway and a later start finishes it, the snapshot from before the first attempt
counts as that upgrade's snapshot and is kept ahead of the newer, half-migrated ones
(`backups/unfinished-upgrade` records which one it is).

If the snapshot cannot be written (a full disk, for example), nothing is migrated: the server logs
an error and exits. Free space, or set `database.preMigrationBackups: 0` to migrate without one.

### On-demand backup

An admin can copy the live database without stopping the server:

```sh
curl -X POST -H "Authorization: Bearer $BRANCHDAM_PAT" https://dam.example.com/api/v1/backup
# {"name":"branchdam-manual-1798102800.db","sizeBytes":52428800}
```

The file lands in the same `backups/` directory and the call is recorded in the audit log as
`server.backup`. Writes to the database wait until the copy is finished, and a second request while
one is running gets `409`. On-demand backups are never deleted automatically.

**Disk space:** every snapshot or backup is roughly the size of the database, so allow for the
database size once per file kept, on the same volume. These copies stay on that volume and do not
protect against losing it; copy them elsewhere for that. They hold everything the database holds,
including password hashes and encrypted settings.

### Restoring a snapshot or backup

```sh
docker compose stop branchdam
docker run --rm -v branchdam_branchdam-data:/data alpine sh -c '
  cp /data/backups/<file>.db /data/branchdam.db &&
  chown 65532:65532 /data/branchdam.db &&
  rm -f /data/branchdam.db-wal /data/branchdam.db-shm'
docker compose start branchdam
```

The `chown` matters: the helper container runs as root and the server as uid 65532, so a
`branchdam.db` that did not exist before would otherwise be one the server cannot open.

Removing `-wal` and `-shm` is required: they belong to the replaced database. Everything written
after the copy was taken is lost. To undo an upgrade, also pin the previous image before starting,
or the new one migrates the restored database again.

Thumbnails under `/data/thumbs` are regenerated and need no backup.

### Full volume backup

Stop the container, then copy the entire `/data` volume — **not** just `branchdam.db`. SQLite runs
in WAL mode here, so the live state is spread across `branchdam.db`, `branchdam.db-wal`, and
`branchdam.db-shm`; the main file alone is not a valid backup while the WAL hasn't been
checkpointed.

```sh
docker compose stop branchdam
docker run --rm -v branchdam_branchdam-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/branchdam-data-$(date +%Y%m%d).tar.gz -C /data .
docker compose start branchdam
```

To restore it, stop the container, extract the archive back into the volume, and start it again.
The files must end up owned by uid 65532, as above (`chown -R 65532:65532 /data` if they are not).

There is no automated backup scheduler — this is a manual, deliberate step, not a background job.

**`branchdam.db` can hold encrypted secrets once the settings UI is used.** UI-configured
secret fields (e.g. an Immich API key set through the settings page, see
[`configuration.md`](configuration.md)'s precedence section) are stored in the `app_settings`
table encrypted with `BRANCHDAM_SECRET_KEY` (AES-256-GCM). Two consequences:

- **Back up `BRANCHDAM_SECRET_KEY` (in `.env`) with the same care as the database itself.** Losing
  it while secret overrides exist doesn't corrupt anything — the server still starts, logs an
  error, and falls back to the `.env`/`config.yaml` value for that field — but the encrypted
  override itself is unrecoverable; you'll need to re-enter it through the UI.
- **A `branchdam.db` backup pairs with the `BRANCHDAM_SECRET_KEY` that was active when it was
  taken.** Restoring the database onto a host with a *different* key produces the same graceful
  degradation as a lost key, not a restore failure — but any secret set through the UI has to be
  re-entered.

### Backing up the archive, and rebuilding exports

The database backups above hold no media. **The archive (`TIER3_MASTER_ARCHIVE`) is the copy that
matters**: originals, filed edits and finished films live there, and branchDAM makes no second copy of
it. Back it up with your usual file tools (filesystem snapshots, `rsync`, `restic`, a NAS replication
job), including hidden files and the `.xmp` sidecars. `.trash/` holds files that are still restorable
until the retention purge, so include it if you want that after a restore.

Back up the database and the archive together: the database records each file by its path. Restore
the archive to the same container path. An inbox may hold files that are not filed yet, so include it
or empty it first.

**Exports (`TIER2_EXPORTS`) need less.** Once publishing is on, every copy branchDAM publishes can be
rebuilt from the archive, at the same path, because the database stores it. Mount an empty, writable
exports folder at the same path and restart the server: the first pass after a start checks every
published file and writes the missing ones again (a running server does so in its daily full pass).
Then check `GET /api/v1/publish/status` for conflicts and errors. Not rebuilt:

- files that branchDAM did not publish, such as a render saved straight into exports, or its
  `.dam.json`;
- automatic exports made before publishing was turned on, while it is still off.

Back up the exports folder too if it holds any of those.

## One instance per database file

Startup (`reconcileOrphanedScanJobs`) marks every `scan_jobs` row still `RUNNING` as `FAILED`,
on the assumption that this process is the only writer and any `RUNNING` row it finds was left by
a crashed *previous* instance of itself. This is a real, enforced assumption, not just a
convention: running `make dev` (or a second container) against a database file a running instance
already owns will mark that other instance's genuinely in-flight jobs `FAILED` out from under it.
There is no flock/pid guard — don't point two branchDAM processes at the same `database.path`,
ever, including briefly for debugging.

## Pruning

`POST /api/v1/prune` is dry-run by default; the request body must set `execute: true` to actually
delete anything. There is no scheduler — pruning only happens when you call this endpoint, which
for a first test deploy is the right default: it's worth understanding what a dry run reports
before ever letting it delete real files.

A Tier-1 node is eligible only if **all** of:
- it's `ACTIVE` on a `prunable: true` (Tier-1-only) storage location,
- its `mtime_unix` is older than that location's `cacheTtlHours`,
- it has a *live* ancestor (`ACTIVE` or `HIDDEN`) on a `TIER3_MASTER_ARCHIVE` location with a
  verified, non-`NULL`, 64-character `full_hash` that the server computed itself (a scan, an
  upload, the background backfill of a missing hash, or the background re-hash of a hash a
  paired device asserted -- see below), reached only through `CONFIRMED` or
  `AUTO_ACCEPTED` cache edges (`PROXY_OF`, `DERIVED_FROM`, `DUPLICATE_OF`) whose every
  intermediate node is also `ACTIVE` or `HIDDEN`,
- its extension is outside the protected set for project files (`.drp`, `.fcpxml`, `.edl`,
  `.prproj`, `.dam.json`), `.xmp` sidecars, `.srt` flight logs and `.aac` audio files.

**Agent-asserted hashes (#505).** A workstation or mobile agent that copies a file onto the
archive itself reports its `fullHash` in an event; the server records that hash as *asserted*
(`full_hash_provenance.source = 'AGENT'`) and it authorises no purge -- here or through the agent's
own `node-status` -- until the background re-hash worker (`internal/rehash`) has read the file
through the Guard's read path and matched it. It reads asserted files on every active, non-virtual
location, but only a Tier-3 master's hash ever authorises a purge. A file whose size or mtime
changes while it is read, or that is replaced, counts as unreadable. Files are read in node order
whatever their tier, so a new Tier-3 master waits behind any backlog on other tiers, and pruning
under it waits too. The worker runs continuously, one file at a time in
batches of 16 with a short pause between batches, and idles once nothing is left; a file it cannot
read is retried after an hour. A **mismatch** is logged at `WARN` (`rehash: agent-asserted
full_hash does not match the file`, with the node UUID, path and both hashes) and recorded as
`rehash_state = 'MISMATCH'` with the computed value in `rehash_computed`; the stored `full_hash` is
never replaced by what was read (the archive copy may be the damaged one), and it never authorises
pruning. The file is read again a day later, then after 2, 4, 8 ... days, at most every 30 days
(only mismatches count toward that: a read that fails because the share is unmounted is retried
hourly and doesn't lengthen the wait).
To repair it, compare the archive copy with a known-good copy (the device's own hash is the stored
value): if the archive copy is damaged, restore the good copy over it and the next re-read verifies
the master. Then scan the archive location: restoring the file changed its mtime, and pruning
re-checks every Tier-3 ancestor's mtime and size against the database right before it deletes, so
until a scan records the new values, purges under that master stop with "ancestor unreachable". The
scan also re-hashes the master from its bytes and records that hash as server-computed, which
verifies it right away and clears the mismatch backoff -- no waiting for the next re-read. If
the archive copy is right and the device's hash was wrong, the master stays unverified and its
Tier-1 caches are kept, never purged.

Right after upgrading, every hash on a `TIER3_MASTER_ARCHIVE` location starts out asserted -- the server cannot tell an
older device's assertion from a hash it scanned -- so cache pruning pauses until the worker has
re-read the archive once (a single sequential pass; each match is recorded as it goes).

`PROJECT_SIDECAR` and `FINAL_EXPORT` edges never make a node prunable: a project file or sidecar
is the *child* of the media it references, and an export is finished work, so neither can be
rebuilt from the Tier-3 master.

`Execute` re-verifies eligibility twice more, immediately before deleting, to close two TOCTOU
windows a dry-run `Plan` can't see: the DB-side Tier-3 ancestor can lose its verified hash between
`Plan` and `Execute` (aborts `ErrNoLongerEligible`), and the on-disk file can change after the last
scan observed it (aborts `ErrFileChangedSincePlan`, checked via an immediate `Lstat` against the
`(mtime, size)` `Plan` recorded). The candidate itself is also re-read from the database right
before the delete: if it is no longer `ACTIVE` at the planned path with the planned size and mtime
(renamed, trashed or versioned during the batch), it is skipped with `ErrNoLongerEligible`, and the
final `MISSING` write is conditional on the same row, so a later change is not overwritten. A file
that had already vanished on its own is reported with `gone: true` and `purged: false`: its node is
marked `MISSING`, but nothing was deleted, and neither the audit log's purge count nor reclaimed
space includes it. Purged nodes are marked `MISSING`, never deleted from the
database — matching the "rows are never deleted" invariant everywhere else in the schema.

The on-disk checks run twice per candidate: first as a lock-free reject, then again after the
authoritative database read — only that second pass counts. No filesystem call is made while the
database's single writer connection is held (so a dead NFS/SMB mount can't stall every write): the
database is read again after the second pass, in its own transaction, and `Guard.Remove` follows
once that commits.

A scan or watch event that finds a file whose size/mtime changed *while it was being hashed* (a
copy still in flight) skips it without counting a failure; the next scan, or the writer's next
filesystem event, indexes it once it has settled.

## Trash

Trashing moves a file into its storage location's `.trash/` and marks the node `TRASHED`. The hourly
trash purge deletes it `trash.retentionDays` (30 by default, `0` turns the purge off) after the
recorded trash time, and until then it can be restored.

On a Tier-3 archive a trash is **logical only**: the file stays where it is and no space is freed.
The one exception is "move to trash" for a batch confirmed on the review list
(`POST /api/v1/retire/actions`), which moves archive files and their companions into the archive's
`.trash/`. Send `dryRun: true` first to get the number of files, their total size and the deletion
date. A single-asset, device or automatic trash never moves an archive file, and on a read-only
location even the review list leaves it in place and says so in the item's `note`.

No purge, automatic or by hand, deletes a file that is the only verified copy of a file pruned from
local scratch (see [Pruning](#pruning)). The retention purge keeps it in `.trash/` and logs
`trash: expired file kept, not deleted` on each pass; restore it to clear the warning.

## Archive re-path planning

`POST /api/v1/repath/plan` computes a read-only dry-run plan showing how files on a single
`TIER3_MASTER_ARCHIVE` location would be reorganised under the current `ingest.namingTemplate`
(for example after changing the template or editing a node's camera make, model, lens, or capture time).
It is admin-only (`requireSettingsAdmin`; machine principals are refused with `403`), accepts
`{storageLocationId, pathPrefix?, limit?, offset?}`, and writes nothing to disk or the database.
Non-Tier-3 or virtual locations and any `pathPrefix` that is not a real directory (including a
symlinked directory or a path under a regular file) or escapes the location root are refused with
`422`. For large archives, pass `pathPrefix` to scope the plan within the request timeout
(derived from `http.writeTimeoutSecs` and capped at `10s`; exceeding it answers `504`).

**Target calculation.** In each eligible group, the primary file, each indexed non-companion, and
each indexed `.aac` with no video match render their target directories with
`naming.RenderPath(ingest.namingTemplate, ...)` using their effective capture time in UTC (without
camera clock offsets), `camera_make`, effective camera model, `lens_model`, and `file_name`. The
filename also determines the media type.

- **Precedence:** for nodes placed by an upload using `ingest.namingTemplate`, the planner prefers
  the stored upload naming inputs (`upload_captured_at_unix`, `upload_camera_model`) over the probed
  `captured_at_unix` and `camera_model` columns. This keeps freshly uploaded files whose client-supplied
  `X-Camera-Model` header disagreed with embedded EXIF in place on a dry run
  with the same template, while preserving the probed EXIF values on `media_nodes`.
- **Existing and scanned nodes:** nodes created before `upload_*` columns existed, nodes indexed by a
  directory scan, and uploads that did not use `ingest.namingTemplate` have `NULL` upload naming inputs
  and fall back directly to `captured_at_unix` and `camera_model`.
- **Explicit metadata corrections and timezone backfill:** when `camera_model` or `captured_at_unix`
  is later updated (for example via `reconcilePromotedColumns` after an EXIF edit or
  `inherit-metadata`), the corresponding `upload_*` column is cleared so the planner reflects the
  corrected metadata. Running the capture-timezone backfill
  (`POST /api/v1/metadata/capture-timezone/backfill`) similarly invalidates a header-supplied
  `upload_captured_at_unix` whenever it changes `captured_at_unix`.

A file without a capture time and the files that follow it are marked `skipped`.

**Grouping rules.** Files in the same directory sharing a case-insensitive stem (filename without
extension, plus `<name>.<ext>.xmp` sidecars) are merged from disk and the database into one group,
so companions (such as DJI `.srt` flight logs and `.xmp` sidecars) stay with their master:

- **Companion placement:** the re-path plan looks for companion masters within the same stem
  group. An XMP sidecar with an explicit master filename follows that file. DJI `.srt` and `.lrf`
  companions prefer a video. A `.aac` follows only a video (including a `.lrf`); with none in the
  group it is standalone audio and, when indexed, renders from the template. Ties within the group
  use the highest indexed node ID. Uploads look for matching masters across directories in the
  destination storage location. Files that have neither a target nor a match follow the group's
  primary media file (still RAW, then video, then still image, then a standalone `.lrf`, then
  audio, so a lone audio file is planned like any other media). Files with different destinations
  split into separate groups with their companions. Each file keeps its filename.
- **Whole-group skips:** a stem group containing a project file (`.drp`, `.fcpxml`, `.edl`,
  `.prproj`, `.dam.json`), a member whose `lifecycle_state` is not `ACTIVE` or `HIDDEN`, no primary
  media file, or an unindexed primary is marked `skipped`. Each resulting target group is also
  skipped if the destination escapes the location root (including via a symlinked target
  directory), is blocked by a non-directory, or is inaccessible.
- **Collisions:** if any member's target is already occupied on disk or by a live database row,
  or if two groups render to the same target, the whole group is marked `collision` and excluded
  from `move`.
- **In-place groups:** a group already in its target directory is omitted.

**Response.** Returns `{items, counts, fingerprint}` where `items` is a paginated slice of
`{nodeId?, from, to, status, reason?, sourceFingerprint?}` in a stable order. Paths are relative to
the location root, and `nodeId` is omitted for unindexed companions on disk. Move items include a
`sourceFingerprint` that identifies the files in the original stem group, including those
assigned to another target or already in place. `counts` reports totals over the whole plan for
`move`, `collision`, `read_only`, and `skipped`. The top-level `fingerprint` covers the whole plan
and lets clients check that all pages came from the same plan. A `readOnly` archive still computes
targets and marks movable groups `read_only`.

## Applying an archive re-path

> **Warning.** Moving archive files breaks everything outside branchDAM that points at the old
> paths, above all editing projects (DaVinci Resolve, Final Cut Pro, Premiere, EDL): their media
> goes offline until you relink it by hand. branchDAM does not rewrite project files, and there is
> **no undo**. branchDAM's own lineage survives, because node ids do not change.

`POST /api/v1/repath/apply` takes `{storageLocationId, pathPrefix?, items}`, where `items` are the
`move` entries of a preview (`{nodeId?, from, to, sourceFingerprint?}`). Page through the whole
plan with the same `pathPrefix`, preview again if the top-level `fingerprint` changes across pages,
and copy each move item's `sourceFingerprint` into the apply request. It answers `202` and runs in
the background, one run at a time.
`GET /api/v1/repath/status` reports `running`, `total`, `moved`, `skipped` (counted in files),
`skippedItems` with reasons (first 1000) and a run-level `error`. The status is held in memory, so a
restart clears it. Both routes are admin only. Each finished run writes one `repath.applied` audit
event.

**What is moved.** The server recomputes the plan when the run starts. A group moves only if it is
still `move`, every file was sent with the same `nodeId`, `from` and `to`, and every supplied
`sourceFingerprint` matches the recomputed preview. A mismatch skips the whole group. If clients
omit `sourceFingerprint` for every item in a target group, same-stem siblings assigned to another
target group or already in place block the move. No existing file is overwritten. Node ids, uuids,
hashes, edges and the `HIDDEN` state stay as they are. Emptied directories are left behind, and
local copies on agents or phones are not moved.

**Refusals.** A read-only, virtual or non-Tier-3 location is refused with `422`. A scan job running
for the location, a watcher on it, or another run answers `409`. While a run is active, no scan of
the location starts (`409` from `POST /api/v1/scan`; sweeps are skipped).

**How a file moves, and recovery.** Each group is first written to a move journal
(`repath_moves`). Every file then gets its new name as a hardlink, the paths are updated in one
database transaction, and only then are the old names removed. A name is removed only while it is
a second name of the same file. On filesystems without hardlinks (exFAT, some SMB/FUSE mounts), and
for a file the server is not permitted to open, the file is renamed instead, never replacing an
existing target. On a filesystem that also lacks an
atomic no-replace rename, a crash at the wrong moment can leave an empty file at a target; delete it
and preview again.

If the server stops part-way, the next start (and the next apply) settles the journal: a group whose
paths were not yet saved is rolled back to its old names, one whose paths were saved is finished.
Preview and apply again to move what was rolled back. If a journal entry cannot be settled (for
example the archive is not mounted or was set read-only), it is kept, scans of that location stay refused, and the log
says why; fix the mount or the setting and restart, or apply again. The same happens when a file's
only remaining name is not the one its path is saved under and its size or modification time changed
since the move started: move it to the path named in the log, then restart or apply again.

### Fix dates and folders of uploads

Settings → Ingest & naming → **Fix dates and folders of uploads** (admin only) is a reusable action with a
dry run. `POST /api/v1/maintenance/upload-refile` takes `{apply?, limit?}`; without `apply` it only
reports. It works in batches (200 changes by default, `more: true` when it stopped early) and a
second run finds nothing to change.

1. **Re-date.** A live upload whose capture time source is `upload_time`, or that has no recorded
   source and a capture time within 5 s of its creation, takes the date from a known camera or
   messenger file name (`naming.CaptureTimeFromFilename`, zone resolved like an upload) and records
   source `filename`. A name without a date is listed as "no date in file name" and left alone.
2. **Re-file.** A file the upload engine placed (it has `upload_captured_at_unix`, which a scan never
   sets) moves to the folder the naming template gives for its naming time: that marker plus the
   node's clock offset. Only the folder changes; the file name, including a collision suffix, stays.
   Files found by a scan, companions placed beside a master and members of a timelapse or panorama
   set are never moved on their own. Companion files (`.lrf`, `.srt`, `.xmp`, `.aac`) move with their
   asset, and a target that exists gets a `_N` suffix on the whole group; nothing is overwritten.
   Locations with a running scan, an unfinished re-path or a watcher are skipped.

Each file is renamed through `storage.Guard` and its row updated in one transaction; if the
transaction fails the files are renamed back. Each applied run writes one `uploads.refiled` audit
event with the counts.

## Exporting curated metadata

The metadata you curate in branchDAM (effective rating and label, title, caption, creator,
copyright, tags, people, place, lineage) leaves the DAM on demand, without touching the
originals. The asset list's **Export metadata** menu offers both formats for the **current
filter** or the **current page selection**; both endpoints are also usable directly:

| Route | Returns |
|---|---|
| `GET /api/v1/export/metadata.csv` | one CSV row per asset, streamed |
| `GET /api/v1/export/metadata.zip` | one standalone `<filename>.xmp` sidecar per asset |

Both take **exactly the asset list's filter params** (`q`, `tag`, `person`, `location`,
`capturedFrom`/`capturedTo`, `addedFrom`/`addedTo`, `minRating`, `label`, `undescribed`, `minQuality`, `smart`,
`cameraMake`, `cameraModel`, `graphStatus`, `storageLocationId`, `lifecycleState`, `unlinkedOnly`,
`uploadedByUserId`, `includeCompanions`, `sort`), so "export what I am looking at" needs no second query language.
`limit`/`offset` are ignored: an export covers every matching asset, not one page, and the
response is written out as it is read rather than buffered in memory. `ids=<comma-separated
node ids>` instead selects explicit assets (the page selection) and replaces the filter params;
ids that are archived, trashed, superseded, or unknown are skipped. Pass filters or `ids`, not
both. Row order is the list's order. A selection may name at most 1000 ids, and the
comma-joined list at most 8192 characters; a larger one is refused with a 422. The menu
disables its "selected" entries above that and points to the current filter, which exports
any number of assets.

Both routes are for a **person**: an authenticated browser/local session. Assistants (OAuth MCP
sessions, `mcp:*` tokens) are refused, and paired devices cannot reach them at all. Every
export is recorded in the actor audit as `metadata.exported`, with the format and the number of
assets, before any bytes are sent.

**CSV columns** (`internal/httpapi/metadata_export.go`'s `exportCSVHeader`, and the route test's
golden file):

| Column | Value |
|---|---|
| `path` | the asset's path on its storage location |
| `storage_location` | the storage location's display name |
| `captured_at_utc` | capture time as RFC 3339 in UTC (`2025-06-01T08:00:00Z`); empty if unknown |
| `captured_at_local` | the same instant in the file's own zone offset (EXIF `OffsetTimeOriginal`) when the file names one, e.g. `2025-06-01T10:00:00+02:00`; empty otherwise |
| `camera` | the promoted camera model |
| `rating`, `label`, `title`, `caption` | the **effective** values: a person's edit outranks the file's embedded value |
| `tags` | projected tags, `;`-joined |
| `people` | recognised/named people, `;`-joined |
| `place` | resolved `City, Region, Country`, with named places appended after `; ` |
| `gps` | the effective point as `lat,lon` (six decimals), from `node_locations` |
| `master_path` | path of the nearest `TIER3_MASTER_ARCHIVE` ancestor through active, non-rejected lineage edges (a master reports its own path); empty when the asset has none |

Creator and copyright are not CSV columns (the column set above is the format); they leave the DAM
in the XMP packet as `dc:creator` and `dc:rights`.

A complete CSV ends with a comment line, `# branchdam export complete: assets=<n>`, naming the
number of assets the export planned to write. It is not an asset row, and it is written only when
the stream finished, so a download that stops short (a dropped connection, a reader error
mid-export) is missing the marker and can be told apart from a complete one.

**XMP ZIP entries.** An entry is named after the asset's path relative to its storage-location
root with `.xmp` appended (`2026/07/IMG_1.CR2.xmp`), which is the `<filename>.xmp` naming the
graph already treats as a sidecar and keeps same-named assets in different folders distinct. The
document is a standard XMP packet: `dc:subject` and `lr:hierarchicalSubject` (the tags),
`xmp:Rating`, `xmp:Label`, `dc:title`, `dc:description`, `dc:creator`, `dc:rights`,
`Iptc4xmpExt:PersonInImage`, `photoshop:City`/`State`/`Country`. Empty fields are omitted, and a
file value that is not an integer is left out of `xmp:Rating` rather than making the packet
invalid. If the export fails partway the archive is deliberately left unterminated (no central
directory), so a partial download opens as a corrupt zip instead of a smaller but valid one.

**The branchDAM namespace and write marker** (`internal/metadata/xmp.go`) are the provenance
contract:

- namespace: `https://branchdam.local/ns/1.0/`, prefix `branchdam:`
- `branchdam:nodeId` -- the media node id; `branchdam:nodeUuid` -- its stable UUID identity
  (what a re-scan or an editor round-trip can match on)
- `branchdam:marker="branchdam/metadata-v1"` -- **this document was written by branchDAM**. The
  value is versioned; a future format bump changes it so a writer can recognise a marker it does
  not understand.
- `branchdam:writtenAt` -- when the document was produced (RFC 3339, UTC)

- `branchdam:contentHash` -- the SHA-256 of the document with that one attribute line removed.
  It is what tells a document branchDAM wrote and nobody changed from one another tool edited.

The sidecar write-back (next section) reuses this namespace and marker. Nothing in the export
writes next to the originals.

## Writing sidecars beside the originals

`storageLocations[].writeSidecars` (`off` by default; see [`configuration.md`](configuration.md))
opts a location into writing the curated metadata to an XMP sidecar next to each original, so
other tools see it. It can also be set per location from the Storage Health page's **Edit**
form, and that override applies live — the next write-back after the change uses the new mode,
no restart. The control is disabled for a `readOnly` or virtual location, which never write
sidecars however the mode is set: the API still accepts and stores the override (only the UI
disables the control), so the storage-health response can report e.g. `merge` for one that can
never write, and `storage.Guard` refuses every write before any syscall. Only values a person
(or the assistant) set in branchDAM are written:
`xmp:Rating`, `xmp:Label`, `dc:title`, `dc:description`, `dc:creator`, `dc:rights` and the
user and assistant tags (`dc:subject`, `lr:hierarchicalSubject`). What the file itself already
carries, lineage and auto tags, people and the resolved place stay out of it.

- **When:** about five seconds after an edit (field set or cleared, tag added or removed,
  bulk edit, assistant-tag revert), batched. The pending set lives in memory: edits made in the
  last seconds before a restart are written on the next edit of that asset, not on startup. A
  tag that only reaches an asset through lineage does not trigger a write; the edited asset does.
- **Where:** `<file name>.xmp` (`IMG_1.CR2.xmp`), the unambiguous naming. An existing sidecar is
  updated under whichever name the scanner reads for that file, except a `<stem>.xmp` that a
  second media file with the same stem shares (a RAW+JPEG pair), which is left alone.
  Sidecars, project files, trashed or archived nodes and virtual locations are skipped, and the
  original is never opened for writing. A node with nothing curated gets no sidecar. A written
  `.xmp` is an ordinary sidecar file to the scanner and the watcher, so it is ingested as a
  node of its own, as any other `.xmp` is: opting a location in adds one sidecar asset per
  curated file.
- **`create`:** writes a sidecar only where none exists, and keeps refreshing the sidecars
  branchDAM wrote while they are unchanged. A sidecar written by another tool, or one branchDAM
  wrote that another tool has since changed, is left alone.
- **`merge`:** additionally updates the branchDAM-owned properties of an existing sidecar and
  preserves every other one (develop settings, other namespaces and `rdf:Description` blocks,
  comments, keywords branchDAM did not put there). Keywords are merged item by item. A document
  that is not a well-formed XMP packet is left unchanged and logged as a warning with its path.
- **Safety:** every write goes through `storage.Guard` (a read-only location is refused before
  any syscall), to a temporary file that is then linked or renamed into place, so the watcher
  never sees a half-written sidecar. Replacing an existing sidecar swaps the file, so it comes
  back owned by the server's user with the server's default mode (and without xattrs or ACLs);
  keep it writable for the tool that shares it. A new sidecar never replaces one that appeared
  meanwhile. Each write is recorded in the audit log as `sidecar.written` by the system actor.
- **No feedback loop:** a scan reads sidecars over the file's own tags, so a sidecar branchDAM
  wrote would otherwise come back as `embedded` tags and fields. The document therefore carries
  `branchdam:marker`, `branchdam:contentHash` and the lists of the fields and tags it owns
  (`branchdam:ownedFields`, `branchdam:ownedTags`). While the hash matches, the scan leaves
  exactly those values out. Once another tool changes the file the hash no longer matches and
  everything in it, rating included, is ingested as `embedded` like any third-party sidecar's;
  a value a person set in branchDAM still wins over it. Keywords or values another tool merged
  into a branchDAM-written sidecar are not owned, so they are still ingested.
- The watcher sees the sidecar being written and re-probes the original, which now reads
  nothing new from it. This costs one probe per write.

## Storage health and location stats

`GET /api/v1/storage-health` reports per-location disk capacity (`totalBytes`, `usedBytes`, `freeBytes` from `statfs`) alongside what branchDAM actually tracks on each location:

- `nodeCount`: indexed nodes on the location whose `lifecycle_state` is not `ARCHIVED` or `TRASHED` (includes `ACTIVE`, `HIDDEN`, and `MISSING`).
- `indexedBytes`: sum of `size_bytes` for live nodes (`ACTIVE` and `HIDDEN`) on the location.
- `trashedBytes`: sum of `size_bytes` for `TRASHED` nodes still on disk under `<root>/.trash/`.

Both `indexedBytes` and `trashedBytes` are `0` when a location has no matching nodes, and are reported for virtual and degraded locations as well.

`GET /api/v1/storage-health/locations/{id}/stats` returns a per-location library breakdown (404 for an unknown `id`):

- `kinds`: live-node (`ACTIVE` and `HIDDEN`) `{kind, count, bytes}` rows in the fixed order `photo`, `raw`, `video`, `proxy` (`.lrf`), `audio`, `sidecar` (`.xmp`, `.srt`), `project` (`.dam.json`, `.drp`, `.fcpxml`, `.edl`, `.prproj`), `other`, omitting kinds with a count of `0`.
- `missing` and `trashed`: `{count, bytes}` for `MISSING` and `TRASHED` nodes on that location.
- `largestFiles`: up to 5 largest live nodes (`{nodeId, fileName, bytes}`).
- `serverData`: server-wide branchDAM data sizes (identical across locations):
  - `databaseBytes`: size of `database.path` plus its `-wal` and `-shm` files (missing files count as `0`).
  - `thumbnailBytes`: total regular-file size under `thumbnails.cacheDir`, cached in memory for 10 minutes (`internal/clock`) so concurrent requests share one directory walk and unreadable entries are skipped.
  - `thumbnailBytesAt`: Unix timestamp (seconds) when `thumbnailBytes` was measured.

On the Storage Health page each real location's capacity bar splits the used portion of the
volume into branchDAM's indexed files (indigo, capped so it stays inside that used portion) and
everything else on the disk (grey). The empty track is free space. The legend's Free figure is
`totalBytes − usedBytes` (the empty track); the Free Space stat stays `freeBytes` from `statfs`,
which can be smaller when the filesystem reserves blocks. The "Capacity Used" percentage turns
amber above 75% and red above 90%. The **branchDAM Files** stat is the uncapped index, separate
from the legend's "branchDAM files on disk". **Details**, next to **Edit**, opens a library
dialog for that location: the kind breakdown, missing and trashed counts when they are above
zero, the five largest files, and the server-wide database and thumbnail sizes (shared by every
location). The stats request runs only while the dialog is open, and opening it does not close
or reset an in-progress **Edit**.

## Storage location safe-field overrides

The Storage Health page's inline **Edit** control lets an operator override seven fields per
location from the UI: `name`, `watch`, `sweep`, `sweepIntervalSecs`, `cacheTtlHours`,
`writeSidecars`, and `enabled`. `rootPath`, `tier`, and `readOnly` stay config-only -- they gate
`storage.Guard`'s Tier-3 write refusal and the Tier-1 prune authorization, and a UI edit to any
of them could silently invalidate those guarantees. All but `writeSidecars` take effect on the
**next restart** -- the seeder (`seedStorageLocations`) is what applies them, and it only runs at
startup. `writeSidecars` applies live: the sidecar writer re-reads the override before its next
write, so a mode change needs no restart. Display is immediate for every field: the Storage
Health page's **DISABLED** badge and the merged values in the API response reflect an override as
soon as it is saved, since those are read straight from the override row -- it's only the actual
watch/sweep/scan-target *behavior* that waits for the next restart.

**`enabled: false` is narrower than it looks.** It means: no watch, no sweep, not offered as a
manual scan target, and rendered as disabled in the UI. It does **not** mean the location stops
being read or stops authorizing prunes:

- `storage.Guard` still resolves the location, so thumbnails and `inherit-metadata` on already-
  indexed nodes under it keep working.
- If the location is a `TIER3_MASTER_ARCHIVE`, disabling it does **not** revoke its authorization
  of Tier-1 cache purges -- `ListPrunableNodes` doesn't filter on `is_active`.

The Storage Health page shows a distinct **DISABLED** badge (sourced from the override) separate
from **INACTIVE** (sourced from `is_active`, which only means the mount failed to resolve at
startup and self-heals on the next successful scan) -- don't conflate the two when reading them:
"I turned this off" and "the NAS fell off the network" look different on purpose. The server
refuses to disable the last enabled storage location (`422`), and refuses a positive
`cacheTtlHours` override on a non-prunable location (`422`, mirroring `validatePruneConfig`'s
startup check).

## Processing

The **Processing** page (admin only) shows each background worker's figures and the files it
failed on: transcription, OCR, smart search, faces, summaries, thumbnails, preview clips, hash
backfill, rehash and probe re-read. Retry one file, or all of a worker's failed files.

A preview clip is listed once it is `FAILED`, meaning all five attempts were used. No error text is
stored for it; the server log line `thumbs: preview clip failed` has the cause. `UNSUPPORTED` clips
are counted as skipped and are not listed.

## Metrics

`GET /api/v1/metrics` reports background-worker health in the Prometheus text
format. It is admin only. A scraper authenticates with a
[personal access token](admin-pats.md) of an admin, with the scope
`metrics:read`:

```yaml
scrape_configs:
  - job_name: branchdam
    scheme: https
    metrics_path: /api/v1/metrics
    authorization:
      credentials_file: /etc/prometheus/branchdam.token
    static_configs:
      - targets: ["dam.example.com"]
```

If a forward-auth proxy sits in front of the server, the proxy has to let this
path through with the `Authorization` header, or the scraper has to reach the
server directly.

| Metric | Meaning |
|---|---|
| `branchdam_worker_backlog{worker}` | Items waiting for a worker. A worker that is disabled, or has no engine URL or model, reports 0. |
| `branchdam_worker_failed{worker}` | Failed items of a worker. |
| `branchdam_agent_events{status}` | Agent event queue rows: `PENDING`, `PROCESSED`, `FAILED`. |
| `branchdam_immich_sync{status}` | Immich sync rows: `NOT_QUEUED`, `PENDING_CLOUD_PUSH`, `PUSHING`, `PUSHED`, `PUSH_FAILED`. |
| `branchdam_build_info{version}` | Always 1; the label is the server version. |

The `worker` label is one of `transcription`, `ocr`, `smartSearch`, `faces`,
`summaries`, `thumbnails`, `hashBackfill`, `rehash`, `geotag`, `captureOffset`,
`captureClock`, `cameraNames` or `tzBackfill`. For the first eight, the failed
figure is the one on the [Processing](#processing) page. Of the others:

- `geotag` backlog counts assets whose location is out of date plus videos
  whose DJI telemetry is unread. Failed counts videos whose embedded telemetry
  is skipped for good (over the size limit), plus videos whose last telemetry
  read (embedded or `.srt`) failed or timed out and is waiting out its retry
  backoff.
- `captureOffset`, `captureClock` and `cameraNames` count queue rows (one row
  per camera for a clock change, one in total for a camera name re-apply). They
  retry and record no failures, so their failed figure is always 0: alert on a
  backlog that does not drain.
- `tzBackfill` backlog counts zone-less capture times with no zone applied; it
  drains only when an admin runs the job. Failed is 1 while the latest job
  failed.

A scrape that cannot read the database within 5 seconds answers 503.

## Restarting from the UI

Most settings changes (`GET`/`PUT /api/v1/settings`, and every storage-location safe-field
override above) only take effect on the next process restart -- the registry field is frozen into
a supervisor at startup, or the seeder that applies a storage-location override only runs at
startup. Rather than requiring an operator to SSH to the Docker host and run
`docker compose restart`, the Settings page has a **Restart server** card, and the Storage Health
page shows its own **Restart to apply** button whenever any location has a pending override.
Both call the same admin-gated `POST /api/v1/restart` and require an inline confirm
step before firing.

**What it actually does.** The handler responds success first, then -- after a short delay so the
response isn't blocked by the shutdown it triggers -- cancels the process's shutdown context. This
runs the exact same graceful-shutdown sequence a `SIGTERM`/`docker compose restart` would (HTTP
server drain, then joining every background scan/watch/sweep/sync goroutine, then closing the
database), and once that finishes, the process **re-execs itself in place**
(`syscall.Exec(os.Executable(), os.Args, os.Environ())`) instead of exiting. This is why it works
identically under Docker, systemd, or a bare `make dev-api` with no restart-policy or supervisor
of any kind required -- there's nothing to "come back," the same process image just starts over.

**Two limits worth knowing before you click it:**

- **`config.yaml` is re-read from disk; `.env` is not.** Re-exec inherits the current process
  environment rather than reloading it, and Compose only injects `.env` at *container* start. If
  you edited `.env` on the host, this button won't pick it up -- you still need
  `docker compose up -d` (or a full container restart) for that.
- **It restarts the same binary, not a new image.** Deploying an updated container image is still
  a `docker compose pull && docker compose up -d`, not this button.

A scan in flight is stopped, not blocked on -- the shutdown sequence's join has a bounded timeout,
and any interrupted scan's `scan_jobs` row is reconciled as orphaned on the next startup (the same
self-heal that already covers an ungraceful crash), so restarting mid-scan is disruptive but never
unsafe.

## Stop grace period

On `SIGTERM` the server shuts down in two steps, each with its own 10-second deadline:

1. up to 10 s for the HTTP server to finish the requests in flight;
2. then up to 10 s, shared, to join the background workers and drain the worker pools.

After that it closes the metadata-probe processes and then the database (it skips the database
close if a join timed out, and leaves SQLite's WAL to recover). That is about 20 s in the worst
case, for example when a scan is hashing a large file or a long `ffmpeg` run is in progress.

Docker sends `SIGKILL` 10 s after `SIGTERM` by default, which would cut the second step off:
the joins never finish and cleanups such as removing the transcription worker's temporary WAV
file never run. The compose files therefore set `stop_grace_period: 30s`. Keep it at 25 s or
more if you write your own, and give other supervisors the same margin (`docker stop -t 30`,
systemd's `TimeoutStopSec=30`). A shutdown that finishes sooner is not delayed.

They also set `init: true` (`docker run --init`), so a small init process runs as PID 1, passes
`SIGTERM` on to the server and reaps the subprocesses orphaned by a timed-out join.

`compose-dev.yaml` sets both too, but it runs the server under `sh` and `go run`, which do not
pass `SIGTERM` on to it, so that stack does not shut down gracefully.

## Troubleshooting

### `/readyz` and `/healthz`

`GET /healthz` is liveness: it answers 200 `ok` whenever the process is serving HTTP. `GET /readyz`
is readiness, and is what the container `HEALTHCHECK` (`branchdam -healthcheck`) calls. `/readyz`
needs no credentials. It answers within about 2 seconds, with 200 or 503 and one entry per check:

```sh
docker compose exec branchdam /usr/local/bin/branchdam -healthcheck -config /config/config.yaml; echo $?
curl -s https://dam.yourdomain.example/readyz
# → {"status":"unavailable","checks":{"reader":"ok","storage":"ok","writer":"failed"}}
```

| Failing check | Meaning | What to look at |
|---|---|---|
| `reader` | The database did not answer a read in time. | The `/data` volume. |
| `writer` | The single writer connection could not be acquired, so writes are waiting. | A long write in progress (a manual database backup holds the writer until it finishes), a stall on the `/data` volume, or another process holding the database lock. |
| `storage` | No storage location is active. | The Storage Health page and `storageLocations` in `config.yaml`. |

The response never carries error text; the log line `readiness check failed` does. The writer check
writes nothing, so a full disk or a database that fails only on write can still pass it. The storage
check reads the database only and never touches a mount.

| Symptom | Likely cause | Fix |
|---|---|---|
| Container never reaches `(healthy)` | A startup error before the server binds, or `/readyz` answering 503 | `docker compose logs branchdam` — a config load, migration, or storage guard error exits the process before `listening` is ever logged. If the process is up, look for `readiness check failed`, which names the check and its error. |
| Container turns `(unhealthy)` while running, or Traefik stops routing to it | A `/readyz` check is failing | See [`/readyz` and `/healthz`](#readyz-and-healthz) above. |
| Storage Health shows a location inactive | `storageLocations[].rootPath` in `config.yaml` doesn't match the compose volume's mount target, or the host path doesn't exist | Check the tier table in `deploy.md` §4; `storage.LoadGuard` skips an unresolvable mount rather than failing startup, and `deactivateStorageLocations` marks it inactive — this is silent by design (M6), so check this page after every config change. |
| `GET /api/v1/me` returns an empty `name` | Authentik's outpost `authResponseHeaders` doesn't list `X-Authentik-Username` (or the other identity headers), so Traefik strips it even though the outpost set it | `forward-auth.md` §4. |
| A write returns `403 authentication required` | No `X-Authentik-Username` header reached branchDAM at all — misconfigured `authResponseHeaders`, or a request that reached `:8080` without going through the `authentik@file` middleware | Confirm the request hit the `branchdam` router, not `branchdam-agent` (path prefix `/api/v1/agent` routes differently) or a direct hit on the port. |
| `/api/v1/agent/*` returns `503` | No pairing service wired (nil `LookupKey` gate) | Wire a `Pairing.KeyLookup` implementation, or pair a device via `POST /api/v1/companion/pairings` and retry with its per-device key. |
| `/api/v1/agent/*` returns `401` with a key set | Key doesn't match any paired device, or `X-API-Key` header not being forwarded by Traefik | Confirm the key in your request matches the paired device's key exactly; confirm the agent router's rule matches the request path. |
| Immich sync worker never starts | `immich.apiUrl` or `immich.libraryId` empty, or still holding an unresolved `${VAR}` (the environment variable was never set) | Expected if you don't have Immich configured — this is the documented off switch, not a bug. If you do expect it running, check `.env` for the referenced variable. |
| Storage Health shows `N directories not watched (raise fs.inotify.max_user_watches)`; the log has one `indexer: could not watch some directories` warning | The library has more directories than the kernel's inotify watch limit (`fs.inotify.max_user_watches`, 8192 on many NAS kernels). The limit is per user and shared by every process of that user. Changes under an unwatched directory are only picked up by a scan or the periodic sweep. | Raise the limit on the **host** (containers share it): `sudo sysctl -w fs.inotify.max_user_watches=524288`, persist it with `echo 'fs.inotify.max_user_watches=524288' \| sudo tee /etc/sysctl.d/90-inotify.conf`, restart branchDAM, then run a scan of the location. If the limit is not the cause, set `logLevel: debug` to see each directory and its error. A directory the server has no permission to read is not counted; it is logged as `indexer: not watching unreadable path`. |
| A scan job sits `RUNNING` forever | The process crashed mid-scan and hasn't restarted yet | On the *next* startup, `reconcileOrphanedScanJobs` marks it `FAILED` automatically — nothing to do manually. If the process is still alive and a job is genuinely stuck, that's a real bug, not this. |
| A scan job is `COMPLETED` but `lastError` says `MISSING sweep skipped: scan saw zero files ...` | The walk completed without error but observed zero files under the location while it still had prior `ACTIVE` nodes — a stale NFS handle recovered as an empty directory, or a remount at the wrong subpath, are the common causes (#225). This is **not a failure**: the scan genuinely completed, and — unlike the pre-#225 behavior — every previously `ACTIVE` node was deliberately left untouched rather than being swept `MISSING` just because this one pass saw nothing. | Check that the mount is actually present and populated at `storageLocations[].rootPath`, then re-run the scan. A location that's supposed to be empty (nothing left to index) can ignore this — it's informational, and no node was affected. A genuinely deleted file is still caught by the sweep on any later pass that sees at least one file. |
| A scan job is `COMPLETED` but `lastError` says `unreadable directories: N, unreadable files: M ...` | The walk could not read N directories, or stat M files, under the location (permissions or ACL change, a root-owned `@eaDir`, a flaky SMB folder, a stale NFS handle). The rest of the location was scanned and swept; nodes and duplicate copies at or under the unreadable paths keep their previous state. | Find the paths in the server log (`indexer: skipping unreadable path`, `indexer: skipping entry that could not be stat'ed`), restore read access, and re-run the scan. A directory that is meant to stay unreadable can be ignored; files deleted inside it are not marked `MISSING` until the server can read it. |
| Startup logs `exiftool not found on PATH` | The container image lost its `exiftool` install, or you're running outside the container without it | EXIF/XMP extraction and RAW preview extraction (pHash fallback) are disabled; indexing still works via `fast_hash` alone (spec directive 9.4's documented fallback), so this degrades gracefully but silently reduces what gets extracted. |
| Startup logs `ffprobe not found on PATH` | Same as above, for video stream inspection | Video files still index; stream metadata (codec, duration, resolution) won't be extracted. |
| Video assets stuck `thumb_state = 'UNSUPPORTED'` | `ffmpeg` (not `ffprobe` — a separate binary, separate `Prober.HasFFmpeg()` check) is missing from the container image or the host's `PATH`, so `probe.Prober.ExtractVideoPoster` returns no bytes and `Cache.Generate` has no remaining fallback (#224) | The shipped image includes `ffmpeg` as of #224 — if you're running outside the container or on an older/custom-built image, install it. `docker compose logs branchdam \| grep -i ffmpeg` won't show a startup log the way exiftool/ffprobe do (`Prober` resolves it silently, same as the other two); confirm with `docker compose exec branchdam ffmpeg -version`. |
| Thumbnails never appear | `PENDING` can mean the worker is disabled, waiting for the retry deadline or unable to claim the node because of its lifecycle state or storage tier. `UNSUPPORTED` means no usable decoder, embedded preview or video poster was available. `FAILED` means generation exhausted its attempts. | For `PENDING`, check `thumbnails.enabled`, the worker startup log and whether the file is available to the server. For `FAILED`, check that the file is readable at its indexed path. After correcting the cause, use **Settings → Processing & performance → Retry failed thumbnails**. A restart also retries both terminal states after the decoder capability version or availability of `ffmpeg` or `exiftool` changes. |
| A node reads `thumb_state = 'READY'` but `GET /api/v1/assets/{id}/thumbnail` 404s | `branchdam.db` was restored from backup without `/data/thumbs` alongside it (or the cache dir was otherwise wiped) — `thumb_state` lives in the database and comes back `READY`, but the cached JPEG it points to is gone | Nothing to do manually for a still-live node (`lifecycle_state` `ACTIVE`/`HIDDEN`): `handleThumbnail` (`internal/httpapi/thumbnail.go`) self-heals a read miss by calling `InvalidateThumbnail`, resetting the node to `PENDING` so `internal/thumbs.Worker.ProcessPending` reclaims and regenerates it on its next pass. An `ARCHIVED`/`MISSING` node's stale `READY` state is left as-is on a read miss — there's no live file to regenerate a thumbnail from, and `ListPendingThumbnails` would never reclaim it either. If thumbnails still don't reappear for a live node after that, treat it as the `PENDING` case above (worker disabled/not started). |
| Existing `READY` thumbnails are still sideways or use old generation rules after an upgrade | Releases that bump `thumbs.GenerationVersion` regenerate stale `READY` thumbnails automatically in the background (at lower priority than `PENDING` work, keeping each existing JPEG servable until replaced). Likewise, releases that bump `smartsearch.EmbedVersion` re-embed stale smart-search vectors automatically in the background while keeping existing vectors searchable until replaced. Pre-upgrade `phash` values refresh on the next full/touched scan; pre-upgrade face crops/embeddings were also derived from unrotated frames and are not automatically recomputed for already-indexed nodes | For thumbnails, no manual action is needed after an upgrade that bumps `thumbs.GenerationVersion`; pre-migration `READY` rows are stamped `'1'`, so thumbnails that were already stale before this release are not regenerated until a future bump (or until you remove their cached JPEGs under `/data/thumbs`, or reset `thumb_state = 'PENDING'` in bulk). If you need to force a single node manually, remove its cached JPEG under `/data/thumbs` (so `handleThumbnail` calls `InvalidateThumbnail` on the next read miss). For smart-search vectors, no manual action is needed after an upgrade that bumps `smartsearch.EmbedVersion`; pre-migration `clip_scan_state` rows are stamped `'1'`, so vectors that were already stale before that release are not re-embedded until a future bump (no manual rescan endpoint exists; monitor progress with `GET /api/v1/smart-search/status`). For faces, call `POST /api/v1/faces/rescan` (admin; `assetId: 0` rescans every asset). |
| Existing files miss metadata fixes or newly installed `exiftool`/`ffprobe` | A probe extraction change or newly installed tool applies to existing unchanged files | A probe change (bumped `probe.Version`) or a change in `exiftool`/`ffprobe` availability (`probe_fingerprint` mismatch) is picked up in the background by the probe re-read worker on every active non-virtual location, whatever its `sweep`/`watch` settings, and by the next differential sweep; no full scan is needed. Tool availability is detected once at startup, so installing `exiftool`/`ffprobe` requires a server restart before the fingerprint updates. |
| Existing `UNLINKED` DJI `.srt` sidecars without a GPS fix stay unpaired after an upgrade | Earlier versions required a non-zero GPS fix before pairing `.srt` telemetry with its video, and differential sweeps skip unchanged files | Run a manual full scan (`POST /api/v1/scan` with `differential` omitted/`false`, or **Scan** in the UI with the **Differential** toggle off) on the storage location; full scans re-run edge resolution for every indexed file without re-hashing unchanged Tier-3 files. |
