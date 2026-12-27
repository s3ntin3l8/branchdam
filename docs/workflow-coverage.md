# Workflow Coverage: SD Card to Immich

This document walks one specific real-world deployment shape — SD card ingest on a Windows
workstation and a MacBook, local NVMe editing in DaVinci Resolve and Luminar, a Tier-3 master
archive on a NAS, Tier-2 exports and Immich on a separate host — against what branchDAM's server
actually does today, as opposed to what the spec describes as eventually landing. It is
a coverage audit, not a tutorial; see [`deploy.md`](deploy.md) for bring-up steps and
[`deploy.md` §9](deploy.md) for a specific multi-host layout.

## 1. Summary

The server half of this workflow is complete: scanning, hashing, all three resolver tiers, the
audit queue, multi-hop lineage, EXIF/XMP inheritance, thumbnails, the Immich scan trigger, the
pruning engine, and the full `/api/v1/agent/*` contract with its `event_queue` drainer are wired
at boot (`cmd/branchdam/main.go`). **This repo's own `cmd/` still contains exactly one binary** —
but the client that talks to that contract now exists, shipped as phase 10 in the separate
`s3ntin3l8/branchdam-agent` repo (v1.0.1+): SD-card ingest, an offline queue, a DaVinci Resolve
project database sync, and a Luminar catalog reader are all landed there. What follows describes what
this repo's own build does end-to-end when the agent isn't in the picture, and what the agent
adds when it is.

Three things follow from that:

1. **Without the agent, getting a new master into the graph still means an operator-triggered
   scan** — Tier 3 is deliberately excluded from the always-on background sweeper (§4), so there
   is no automatic pickup absent an ingest client. As of #226, that manual scan no longer has to
   be a full BLAKE3 re-hash of every file already on the archive: `POST /api/v1/scan
   {differential: true}` reuses the same touch-only fast path the background sweeper uses for
   other tiers, so only new or changed files are opened and hashed. This is a meaningful cost
   reduction for a multi-terabyte archive, but it's still a manual step unless the agent's
   `ingest` subcommand is doing the work instead (see §4).
2. **DaVinci Resolve needs no plugin.** The agent reads Resolve's project databases and links
   timelines to the clips they use. It does not link a rendered film to its clips; a `.dam.json`
   manifest beside the render does, if a tool writes one — see §5.
3. **Local editing does not break lineage, provided the local copy mirrors the archive's folder
   structure.** See §3.

## 2. Step-by-step coverage

| # | Step | Status | Detail |
|---|---|---|---|
| 1–2 | SD card → one copy to the NAS archive, one to local NVMe for editing | Built, in `branchdam-agent` | Not in this repo — `branchdam-agent`'s `ingest` subcommand (dual-copy write, bit-for-bit verification, safe-eject signalling). A manual copy still works without the agent, but loses that verification and the automatic folder mirror between the two copies |
| 1b | Mobile companion → direct streaming ingest to Master Archive | Built (`branchdam-mobile` & `POST /api/v1/agent/upload`) | Direct binary streaming upload to `TIER3_MASTER_ARCHIVE` with server-evaluated naming templates (`ingest.namingTemplate`), single-pass BLAKE3 verification, Immich export (automatic until publishing is turned on, [§8](#8-publishing-edits-films-and-rejects)), and Safe Space device reclaim; see [`docs/mobile.md`](mobile.md) |
| 3 | Server learns about the new master | Automatic for streaming ingest; manual/differential for external mounts | Streaming ingest registers nodes instantly; for manual mounts `POST /api/v1/scan` (full) or `{differential: true}` (touch-only fast path for unchanged files, Tier-3 only) |
| 4 | Master indexed: fast/full hash, EXIF, pHash, promoted camera columns | Works | Requires `exiftool` and `ffprobe`; degrades gracefully (fast-hash only) if either is absent |
| 5 | Luminar: edit local copy → export to Tier 2 | Works via heuristics by default; confidence-1.00 available via `branchdam-agent` | Without the agent, falls back to Tier 2 (filename stem, `XMP:OriginalDocumentID`) and Tier 3 (camera serial + lens + ±2s + pHash Hamming ≤ 10 for a RAW original; for a phone HEIC/JPEG original with no serial, camera model + same second ±1s + pHash Hamming ≤ 12, when the export's `EXIF:Software`/`XMP:CreatorTool` names a photo editor such as Luminar and the original's does not, capped at 0.84 so it stays in the audit queue). `branchdam-agent`'s `luminar-sync` reads Luminar's `catalog.db` directly, though its schema mapping is unverified against a real catalog — see that repo's `docs/luminar-catalog.md` |
| 6 | DaVinci Resolve: edit local copy → render to Tier 2 | Timeline links built; render links need a manifest | `branchdam-agent`'s project database sync links timelines to their clips, not the render. A `.dam.json` beside the render, from any tool that writes one, yields confidence-1.00 edges — see §5 |
| 7 | Tier-2 export auto-detected | Works | `watch: true` (fsnotify, local disk) or `sweep: true` (differential mtime poll, for NFS/SMB) |
| 8 | Export linked to its source master | Works | Tier 1 (`.dam.json`/`.drp`/`.fcpxml`/`.edl`), Tier 2 (filename stem, `XMP:OriginalDocumentID`), Tier 3 (heuristic spatial-temporal; `panorama_frames` proposes the other source frames of a stitched panorama for review) |
| 9 | Low-confidence matches routed to the audit queue | Works | `GET /api/v1/edges/audit` (server-side `tier`/`resolver`/`relationshipType`/`minConfidence` filters); a human `CONFIRMED`/`REJECTED` decision is never overridden by a later resolver run -- only an admin can hand it back to the queue, via the audited `POST /api/v1/edges/{id}/reset-review`; confirm/reject decisions are themselves recorded in `actor_audit` (`edge.review_confirmed` / `edge.review_rejected`), as is a manual link's creation (`edge.review_confirmed`, `source: manual`) |
| 10 | Child export inherits parent EXIF/GPS | Works | Automatic by default (`metadata.autoInherit`, default `true`), and it **rewrites the child file in place**. It runs when a parent edge is auto-accepted during a scan, directory watch or upload (`resolveNodeEdges`; inbox filing and the edit sweep do not inherit), when a person confirms or creates the edge (`(*Server).autoInherit`), and when the geotag worker or a manual location re-resolves the child's place. `POST /api/v1/assets/{id}/inherit-metadata` (`handleInheritMetadata`) is the on-demand path. Exclusions: [`configuration.md`, `metadata`](configuration.md#metadata) |
| 11 | Immich indexes the export | Works, with prerequisites | Requires a new **external** library in Immich; see §6. What gets into the exports folder is in [§8](#8-publishing-edits-films-and-rejects) |
| 12 | Local scratch pruned once the master is verified | Built, agent-orchestrated (Option 3 / #266) | Ephemeral NLE render caches (`CacheClip/`) and proxies are pruned client-side by `branchdam-agent` once `POST /api/v1/agent/node-status` confirms Tier-3 masters are live and hash-verified. Camera originals on `LocalEditRoot` remain user-governed. Storage metrics are reported via `POST /api/v1/agent/telemetry` |
| 13 | 30-Day Trash Buffer & Gallery Deletion Sync | Built (`EVENT_NODE_DELETED`) | Each delete carries a scope: `here` is acknowledged and audited, `review` hides the file from Immich and puts it on the review list, `everywhere` trashes the master and linked Immich exports, triggers a rescan, and applies retention to files moved into `.trash/`. A delete without a scope follows the device's per-pairing default (`ignore`, `trash`, `ask` or `hide_and_review`, set on the Companion pairing page). [Mobile deletion behavior](mobile.md#3-deletion--30-day-trash-buffer) |
| 14 | Google Photos push | No-go by decision | See [`google-photos.md`](google-photos.md) — the sync layer carries no file path, so no byte transfer is possible without reshaping it |

## 3. The folder-mirror requirement

`ProjectSidecarResolver` resolves a project-file reference in four steps: exact container-path
match, an operator-declared prefix rewrite (`pathRewrites`), previous-path history
(`node_path_history`, rewritten path then raw path), then a basename fallback (see
[`integrations.md` §2](integrations.md#2-nle-timelines--path-rewrites)). There is no relative-path resolution against the
manifest or project file's own location, and there is no automatic path discovery beyond those
four steps.

If local scratch instead **mirrors** the archive's relative subtree, one `pathRewrites` rule per
workstation resolves every reference exactly:

```yaml
pathRewrites:
  - from: "D:\\scratch\\"
    to: "/storage/archive/"
  - from: "/Users/<user>/scratch/"
    to: "/storage/archive/"
```

This costs nothing in local editing performance — the recommendation is only that the copy step
preserve the archive's relative path instead of flattening it. `config.example.yaml` ships
`pathRewrites` commented out; a first deploy has it off by default. Verify the active rules with
`GET /api/v1/config/path-rewrites`.

**Late-arriving masters link automatically.** When a manifest, sidecar, or agent-created node lands before the master it references, its parsed references and `evidence_json` base names are indexed in `node_references`. When a new node is later inserted (via scan, watcher, upload, or agent), `graph.Engine.ResolveDependents` looks up live `UNLINKED` dependents — by referenced base name (capped per insert), filename stem, `XMP:OriginalDocumentID`, or camera and capture time (the Tier-3 spatial-temporal window; capped per insert) — and re-runs resolution for them without touching human-reviewed (`CONFIRMED`/`REJECTED`) edges. (If a manifest is already `LINKED` through an earlier edge and a second referenced master arrives later, rescan exports to pick up the additional edge. Migration `00065` creates `node_references` without backfilling existing rows: pre-existing project files populate it on their next location rescan, whereas pre-existing agent `evidence_json` rows were written at event time and are not re-derived on rescan.)

**What the resulting graph looks like:** `.dam.json` makes the manifest node a child of every
reference it lists — master and any render both connect through the sidecar node rather than to
each other directly (`role: media` for sources, `role: export` for a render). A direct
render→master edge, if one exists, comes from the Tier 2/3 resolvers independently.

## 4. Ingesting a new master without a full rescan

As of #226, `POST /api/v1/scan` accepts a `differential: true` option, permitted specifically
against `TIER3_MASTER_ARCHIVE` locations: it reuses the same touch-only fast path
(`internal/pipeline/sweep.go`'s `sweepUnchanged`/`touchBatcher`) the always-on background
sweeper already uses for other tiers — a file whose `(mtime, size)` still match its stored node
is touched, never reopened or re-hashed, so only a new or genuinely changed master pays the
BLAKE3 cost. This closes the "full re-hash of the entire archive on every pass" cost called out
in §1, but two things are unchanged: the walk itself (a cheap `Lstat` per file, not a hash) still
covers the whole archive, and the trigger is still manual, not automatic — Tier 3 stays
deliberately excluded from the always-on background `SweeperSupervisor`
(`cmd/branchdam/main.go`'s `sweptFromConfig` skips it even with `sweep: true`): masters there are
registered by an operator-triggered scan or an ingest client, and an automatic differential pass
would only add the `MISSING` sweep, which a manual scan already covers. The motivating cost
(re-hashing) is what #226 addresses directly. The one Tier-3 opt-in is `sweepEdits: true`, a separate
edit sweep with no `MISSING` pass.

The recommended way to record a master without an operator-triggered scan is the workstation agent
(`branchdam-agent ingest -card <path>`), which posts `EVENT_NODE_CREATED` directly over REST.

**A differential pass never computes a missing `full_hash`; the background backfill does.** `sweepUnchanged`
gates purely on `lifecycle_state = 'ACTIVE'` plus a matching `(mtime, size)` — it never looks at
`full_hash`/`indexing_status`, so a node that was never fully hashed (or whose hash failed) keeps a
NULL `full_hash` under a differential-only maintenance routine. That matters beyond integrity
verification: `ListPrunableNodes` requires a server-verified `full_hash` on the live Tier-3
ancestor before a Tier-1 cache copy is purge-eligible (see [`operations.md#pruning`](operations.md#pruning)).
`internal/hashbackfill` (#740) closes the gap: a background worker finds live nodes the full hash
policy covers (every Tier-3 master; every node under `always`; none under `never`) that have no
`full_hash`, reads each through `storage.Guard.OpenRead`, and stores the hash with
`full_hash_provenance` source `SERVER`. The file's size and mtime must match the node's row before
and after the read (and the path must still name the file read), otherwise nothing is stored and
the file is retried later. It reads one file at a time by default (`ingest.hashBackfillConcurrency`)
and pauses while a scan runs. Storage health shows the remaining backlog (`hashBackfillBacklog`).
A node whose bytes another live node already holds can never store the hash
(`ux_media_nodes_live_full_hash`), so it stays in that count while the other copy is live.
A full (non-differential) scan is still what re-verifies the hashes that already exist.

## 5. Render manifests need no dedicated `PROJECTS` tier

Because `ProjectSidecarResolver` selects its parser by file extension, not by the tier of the
location the file lives in, and `indexer.Walk` applies no extension filter, a `.dam.json`
manifest written into a Tier-2 exports location is parsed exactly the same as one written into a
dedicated projects tier. Combined with local project files being otherwise unreachable (see §7),
the practical consequence is that **no `PROJECTS` storage location is needed for this workflow at
all** — a tool that writes `render_name.dam.json` alongside its export into the already-scanned
exports directory is sufficient on its own. Without a manifest, a render gets only what the
resolvers can infer from the file itself (step 8).

## 6. Immich integration

The integration prerequisites and operational caveats (external-library-only, matching
`exportPath`, all-or-nothing worker) are documented in [`integrations.md` §4](integrations.md#4-immich-external-library-push).

The full step-by-step wiring of "render to Tier-2 → Immich picks it up" is step 11 of the
coverage table in [§1](#1-summary).

## 7. What local-only project files mean for lineage

Because Resolve/Luminar project files and catalogs live only on the editing workstation:

- `.drp`/`.fcpxml`/`.edl` introspection cannot fire — `ProjectSidecarResolver` opens the project
  file directly (`os.Open`), which requires a path the server itself can read. A workstation-local
  project file is never reachable this way. For the `pathRewrites` configuration that closes
  this gap, see [`integrations.md` §2](integrations.md#2-nle-timelines--path-rewrites).
- The Luminar `catalog.db` reader is unaffected by this — it is workstation-side by
  design regardless of where the catalog lives; see [`integrations.md` §3](integrations.md#3-skylum-luminar-neo).
- `.dam.json` is unaffected, per §5 — it is written into an already-scanned Tier-2 location, not
  read from the workstation.

Do not configure a `PROJECTS` storage location for this setup; nothing would ever populate it.

## 8. Publishing, edits, films and rejects

Until an admin turns publishing on (**Settings → Connections → Publishing**, with a preview;
[`curation.md` §9](curation.md#9-turning-it-on)), uploads are exported automatically. After that,
nothing is published because it was uploaded: a manual choice or a collection with "Publish to
Immich" decides.

### 8.1 A phone photo to Immich

1. The phone uploads it, and the server files it in the archive under `ingest.namingTemplate`.
2. **Before activation:** with `immich.autoExport` (default `true`) it is exported into the exports
   location's `immich/` folder and the library scan runs.
3. **After activation:** it waits in the archive until you press **Publish** on it or a publish rule
   matches it. If `immich.autoExport` was on at activation, you can have the rule "Photos to Immich"
   created, so new photos keep appearing; new videos do not.
4. The publish reconciler writes `<immich.exportPath>/yyyy/yyyy-mm-dd/<name>` and triggers the scan.

A RAW is never published itself: its camera JPEG is, or a JPEG made from its embedded preview if
that is at least `publish.minPreviewEdge` (default 2000) pixels on the long edge.

### 8.2 Edit and re-export

This uses the [inbox](configuration.md#the-inbox), a location with `inbox: true`.

1. Export from the editor into the inbox. With exactly one possible original, the file is filed beside
   it as `<original stem>_edit_1`, with a `DERIVED_FROM` edge. Otherwise it waits on the **Inbox**
   page.
2. Export to the same name again: it is filed as `_edit_2`, the newer version. A different name is a
   separate edit.
3. **Before activation** the filed edit stays in the archive; it is not exported.
4. **After activation**, if the original's group is published, the latest version of each edit
   replaces the original in Immich. **Pin** the original to keep both. Replacing it currently loses
   its albums and favourite in Immich
   ([`curation.md` §4.5](curation.md#45-replacing-an-original-with-an-edit)).

A photo with develop settings or catalog edits and no export yet is marked "awaiting export", and one
whose settings changed after its newest export "outdated". The asset list can filter for both.

An export saved straight into Tier 2, as in step 5 of §2, still works: it is indexed and linked, and
Immich sees it where it is. Publishing does not manage it; **Move to archive** on its page files it
properly (needs publishing on). For edits saved straight into the archive, see
[`sweepEdits`](configuration.md#edits-saved-straight-into-the-archive).

### 8.3 A Resolve film

1. Set the render target to the inbox, or to the agent's folder.
2. Resolve writes no `.dam.json`, so the film is held on the **Inbox** page (unless it matches exactly
   one original, and is then filed as its edit). Press **This is a final**: it is filed under
   `finals/yyyy/yyyy-mm-dd/` in the archive. If the agent sent the render job, its clips are linked at the
   next snapshot; else add them by hand as "Used in" links
   ([`integrations.md`](integrations.md#finals-render-into-the-inbox)). If another
   tool writes a manifest beside the render, the film is filed and its clips are linked with `USED_IN`
   without these steps. Both work before and after activation.
3. **Before activation** the film does not reach Immich by itself.
4. **After activation**, publish it by hand, or with a publishing collection filtered to "Finals only".
5. A published clip that is used in the film, and is not picked, rated, pinned or published by hand,
   is listed on the **Review** page under "Used in a film". **Keep** leaves it, **Remove from Immich**
   unpublishes it. Its archive file is always kept. The film needs a server-verified `full_hash` first,
   and RAW stills and camera-raw video are never listed.

A film rendered into Tier 2 instead is a final only if the agent sent its render job, and its clips are not
listed while it is outside the archive. **Move to archive** on its page files it there as a final (needs
publishing on).

### 8.4 Clearing out bad shots

1. Mark them **Reject**, on the asset page or with bulk edit. A reject from a catalog or an embedded
   flag (`lc:flag`, or `xmp:Rating = -1`) counts too.
2. **Before activation** the reject is only recorded: nothing is hidden or listed.
3. **After activation** the file is hidden from Immich and listed on the **Review** page under
   "Rejected" (admins only). Activation lists the rejects you already have, and its preview counts them.
4. **Keep** closes the entry; the file stays hidden until the flag is cleared. **Move to trash** moves
   the files into `.trash/`, archive files included (unless the archive is read-only), and they are
   deleted after `trash.retentionDays` (default 30). A clip used in a film is never trashed this way.

What a reject does is `retire.onReject` (`review` by default; `ignore` or `trash`,
[`configuration.md`](configuration.md#retire)). Photos deleted on a phone set to "Hide and review"
are listed on the same page under "Deleted on a device".
