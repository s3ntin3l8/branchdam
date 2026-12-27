# Integrations & Manifests Guide

Comprehensive guide to branchDAM's ecosystem integrations, project manifests, NLE timeline parsers, and external catalog synchronizations.

---

## 1. DaVinci Resolve & Project Manifests (`.dam.json`)

The `.dam.json` manifest is branchDAM's native project manifest format, and any tool may write it. It allows video editing workflows to explicitly document source media references, proxy relationships, and rendered deliverable exports.

### Manifest Properties & Invariants
- **Filename convention:** The filename must end with `.dam.json` (e.g. `commercial_spot_final.dam.json`). Plain `.json` files are not ingested as manifests.
- **Lineage rating:** Resulting edges are classified as **Tier 1 (Deterministic)** with **Confidence 1.00** and relationship `PROJECT_SIDECAR`.
- **Directionality:** Source references listed in `media_references` become *parents* of the manifest/render node. Listing a rendered deliverable under `role: "export"` asserts the source media are parents of the render.

A manifest beside a video that arrives in the inbox also files that video as a **final** (below).

### JSON Schema Specification
```json
{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "title": "DAMProjectManifest",
  "type": "object",
  "properties": {
    "version": {
      "type": "string",
      "example": "1.0"
    },
    "project_name": {
      "type": "string",
      "example": "Commercial Spot 2026"
    },
    "film_date": {
      "type": "string",
      "format": "date",
      "description": "Finals only. Calendar day (YYYY-MM-DD, no time zone) of the finals folder.",
      "example": "2026-08-14"
    },
    "film_id": {
      "type": "string",
      "description": "Says which films are versions of one film. Not read by the server."
    },
    "version_label": {
      "type": "string",
      "description": "Names this version of the film. Not read by the server.",
      "example": "vertical"
    },
    "media_references": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "raw_path": {
            "type": "string",
            "example": "D:\\Footage\\CameraA\\A001_C001.mov"
          },
          "path": {
            "type": "string",
            "description": "Accepted fallback if raw_path is absent."
          },
          "role": {
            "type": "string",
            "enum": ["media", "proxy", "export", "audio"],
            "default": "media"
          }
        },
        "required": ["raw_path"]
      }
    }
  },
  "required": ["version", "project_name", "media_references"]
}
```

### DaVinci Resolve Project Database Sync
The [workstation agent](https://github.com/s3ntin3l8/branchdam-agent) reads Resolve's project databases and
links each timeline to the clips it uses, through
[`POST /api/v1/agent/resolve-snapshot`](agent-api.md#21-resolve-snapshot-post-apiv1agentresolve-snapshot).
An agent that also sends Resolve's finished render jobs (`resolveRenders`) lets branchDAM record a rendered film
and link it to its clips ([agent API §2.1](agent-api.md#21-resolve-snapshot-post-apiv1agentresolve-snapshot)).

### Finals: render into the inbox

Set the render target to the inbox folder (the storage location with `inbox: true`), or to the desktop
agent's folder. What happens next depends on whether a `<name>.dam.json` manifest is beside the render.

**With a manifest**, written by any tool, branchDAM:

1. files the video under `finals/yyyy/yyyy-mm-dd/` in the archive, dated by the manifest's `film_date`, or
   without one by the render's file time (UTC), with the manifest beside it;
2. links each clip the manifest names to the film with `USED_IN` ("Used in" on a clip, "Made from" on the film).
   Workstation paths go through `pathRewrites`; a clip that is not indexed yet links when it arrives.

Either file may arrive first. The agent folder must upload both. A manifest whose video never arrives stays
held as `render_missing`.

**Without a manifest**, which is the case for a film rendered in Resolve alone:

1. The video is held on the **Inbox** page. (Like any export, it is filed as an edit instead if it
   [matches exactly one original](curation.md#53-edits).)
2. An admin presses **This is a final** (`POST /api/v1/inbox/{id}/file` with `{"as": "final"}`). The film is
   filed under `finals/`, dated by its file time (UTC).
3. If the agent sent the render job, its clips are linked at the next snapshot. Else link them by hand with
   **Manual Link Edge** on the **Audit Queue** page: the clip is the source, the film is the target and the type
   is `USED_IN`.

A film is not a version of its clips, so trashing one leaves the others, and a publishing
collection with `final=true` publishes films only.

#### Film date and versions

- **`film_date`** (optional, `YYYY-MM-DD`): the day of the `finals/` folder, for example the last day of the
  trip the film shows. A value that is not a real date in that format is a malformed manifest: the video's
  inbox item is `FAILED` with `filing_failed`, nothing is filed, and a corrected manifest gets another try.
  It sets only the folder. The capture date shown by branchDAM and Immich comes from the video file's own
  metadata, so a tool that sets `film_date` should write the same day there.
- **`film_id`** and **`version_label`** (optional strings): say which films are versions of one film, such as
  a 16:9 and a vertical cut. Each version is a film of its own with its own manifest. The server does not
  read these fields yet; they stay in the archived manifest.

---

## 2. NLE Timelines & Path Rewrites

branchDAM includes native timeline parsers that inspect project files directly:
- **DaVinci Resolve Projects (`.drp`)**
- **Final Cut Pro XML (`.fcpxml`)**
- **Edit Decision Lists (`.edl`)**

### Workstation-to-Container Path Rewriting
Project files reference media using host workstation paths (e.g. Windows `D:\Footage\Clip01.mov` or macOS `/Volumes/Video/Clip01.mov`). When the server container indexes these projects, it maps host paths to container paths using a 4-step resolution process:

1. **Exact Container Match:** If the referenced path already matches a live node's `file_path` inside the container storage mounts.
2. **Operator Prefix Rewrites (`pathRewrites` in `config.yaml`):**
   ```yaml
   pathRewrites:
     - from: "D:\\Footage\\"
       to: "/storage/projects/Footage/"
     - from: "/Volumes/Video/"
       to: "/storage/projects/Video/"
     - from: "/Users/editor/Movies/"
       to: "/storage/projects/Movies/"
   ```
   - Converts backslashes to forward slashes.
   - Evaluates prefix replacements in order.
3. **Previous-Path History (`node_path_history`):** If steps 1 and 2 miss, searches live nodes whose recorded path history contains the rewritten path, then the raw path. For each candidate path, matches when exactly one live node (other than the project file itself) is found, or logs a warning if multiple live nodes previously lived at that path; if either candidate path was ambiguous and neither yielded a unique match, skips the reference instead of falling back to basename matching. A live node currently at the exact path wins (step 1 stays first), except a published copy for a render manifest.
4. **Basename Fallback:** If previous-path lookup yields no match, searches live nodes by exact file name and matches only when there is exactly one candidate (other than the project file itself).

**Published copies** (the target of an active, not rejected `immich_export` edge, or a `published_copies.copy_node_id`) usually share their source's file name. For a render manifest (`render_manifest`), a copy is never a candidate in any step. For project files (`project_sidecar`) and evidence references (`evidence_reference`), steps 3 and 4 drop copies when a file that is not a copy also matches, while an exact path or a match made only of copies still resolves.

---

## 3. Skylum Luminar Neo

Non-destructive photo editing in Skylum Luminar Neo is indexed via `branchdam-agent luminar-sync`:
- Opens the local SQLite catalog file (`catalog.db`) with `?mode=ro` (safe for concurrent access).
- Reads edit operations and links exported derivative files back to their source camera RAW masters.
- Emits `EVENT_EDGE_ATTACHED` edges at **Tier 2 (Confidence: 0.89)** into branchDAM's Audit Queue.
  Unless the agent itself created the child node (the edited export), the server stores the edge
  `NEEDS_REVIEW` for a human to confirm, whatever its confidence -- see
  [`agent-api.md` §3.2](agent-api.md#32-event_edge_attached). The same applies to the Resolve
  `PROJECT_SIDECAR` edges the agent emits.

See the [Luminar Catalog Schema Reference](https://github.com/s3ntin3l8/branchdam-agent/blob/main/docs/luminar-catalog.md) for query mappings.

---

## 4. Immich (External Library Push)

branchDAM integrates with self-hosted [Immich](https://immich.app) instances to automatically trigger external library rescans upon discovering newly exported deliverables.

### Architecture
- **External Library Mount:** Immich is configured with an **External Library** pointed at branchDAM's Tier-2 exports directory (`/storage/exports`).
- **Rescan Trigger:** When branchDAM discovers new exported files in Tier 2, its sync worker triggers `POST /api/libraries/{id}/scan` to update Immich immediately. The publish reconciler triggers the same scan after a pass that changed exports.
- **Supervisor Safety:** The Immich sync worker supports live settings reload (`PUT /api/v1/settings`) and joins cleanly during graceful server shutdown.

### What gets into the exports folder

There are two behaviours, and an admin switches from the first to the second once ([`curation.md` §9](curation.md#9-turning-it-on)):

- **Before publishing is turned on:** with `immich.autoExport` (default `true`), eligible uploads are
  exported automatically. Anything else you save into the exports folder is picked up as it is.
- **After:** uploads export nothing by themselves. A manual "publish" or a collection with "Publish to
  Immich" decides what appears; the publish reconciler writes and removes those copies. Files already
  exported are adopted and kept until **Apply rules to existing exports**. Files branchDAM did not
  write are left alone by the reconciler, so whatever you save there still reaches Immich.

Turn it on under **Settings → Connections → Publishing**, which previews the effect first. Replacing a
published original with an edit currently loses that photo's albums and favourite in Immich
([`curation.md` §4.5](curation.md#45-replacing-an-original-with-an-edit)).

### Prerequisites & caveats
- **Immich must use an external library, not a managed one.** An Immich library that is managed
  (internal ingest) rather than external is invisible to branchDAM permanently. The integration triggers `POST /api/libraries/{library_id}/scan` against an **external** library
  and reads recognised people and their asset paths; it transfers no media bytes. Existing managed-library assets do not appear in branchDAM's graph and
  never will without a separate migration; only assets that later land in the export path and get
  indexed via a new external library are covered.
- **Mount paths:** `immich.exportPath` is the export directory as branchDAM sees it.
  Set `immich.libraryPathPrefix` to that directory's mount path inside Immich if it differs.
  Empty means the two paths are identical. For example, `/photos/exports/sub/a.jpg` with
  `libraryPathPrefix: /photos/exports` and `exportPath: /storage/exports` maps to
  `/storage/exports/sub/a.jpg`. Only exact live paths match; unmatched assets are counted
  at debug level and skipped, with no filename guessing.
- **The sync worker is all-or-nothing.** An empty or unresolved `immich.apiUrl` or
  `immich.libraryId` disables it entirely (logged once at startup). An empty library ID would
  otherwise call `POST /api/libraries//scan` and 404 forever.

### Keeping albums when an edit replaces an original

With publishing on, the albums, favourite, shared links and stack of a replaced original are copied
to its edit ([curation](curation.md) 4.5). Besides the library scan, the API key needs
**`asset.read` and `asset.copy`**. Without `asset.copy` the original stays beside the edit and the
publishing problems list says why.

### Recognised people import

This covers exports only. For camera originals, see branchDAM's own face recognition in
[people.md](people.md); both write `node_people`, and a name from either is searchable.

The API key needs **`person.read` and `asset.read`**, in addition to the library scan
permission. Every six hours branchDAM reads named, non-hidden people from `GET /api/people`
(trimming surrounding name whitespace) and paginates `POST /api/search/metadata` with `personIds`, `page` and `size: 250`.
An administrator can queue a pass immediately with **Sync people now** under Settings >
Connections, or with `POST /api/v1/immich/people/sync`.
`GET /api/v1/immich/people/status` (administrators only) reports the current or last pass:
`configured`, `running` (also true while a queued pass waits to start), `lastStartedAt` and
`lastFinishedAt` (unix seconds, 0 when there is none), `lastError` (empty when the last pass
worked), `imported` (people with at least one file tagged) and `unmatched` (Immich assets with
no matching live file). The same block on the Connections page shows this result. It is held
in memory, so a restart clears it.
The worker stages all network pages before writing batches of 200 nodes. Failed fetches
leave the previous snapshot intact. Settings reload cancels the old fetch, and shutdown
joins the worker before closing the database.

Imports follow Immich renames and removals, preserve `source='user'` rows, and respect
per-node hidden-person records. `DELETE /api/v1/assets/{id}/people/{name}` removes only
that name from that node and prevents subsequent imports or lineage from restoring it.
It does not delete a face or rename a person in Immich.

For an export with exactly one accepted (`AUTO_ACCEPTED` or `CONFIRMED`)
`FINAL_EXPORT`, `DERIVED_FROM` or `PROXY_OF` parent, people are also copied back to that
source with `source='lineage'`. Multi-source edits copy nothing. Edge changes recompute
these rows. The asset page shows people chips; `GET /api/v1/people` returns names and
live-asset counts, and `GET /api/v1/assets?person=Alice` filters by an exact name.

For the field-level `config.yaml` reference for `immich.*`, see [`configuration.md`](configuration.md).

---

## 5. Workstation Companion Agent

The [`branchdam-agent`](https://github.com/s3ntin3l8/branchdam-agent) companion CLI and menu bar application runs directly on ingestion workstations:
- **Bit-for-Bit Dual Ingest:** Reads camera SD cards once and streams simultaneously to local edit SSDs and the remote NAS master archive.
- **Cache-Busting Verification:** Performs unbuffered re-reads (`O_DIRECT` on Linux, `F_NOCACHE` on macOS, `FILE_FLAG_NO_BUFFERING` on Windows) before signaling safe card ejection.
- **Offline Field Mode:** Persists ingest records locally in `queue.db` when disconnected from LAN, draining and rebasing paths (`POST /api/v1/agent/rebase`) once reconnected.

For the mobile companion app (a separate agent), see [`mobile.md`](mobile.md).

---

## 6. Google Photos (no-go spike)

Google Photos sync was investigated as research spike issue #56. The verdict is **no-go**, with
two reasons:

1. **branchDAM's sync layer has no byte-transfer capability** — the Immich integration triggers a
   library rescan rather than uploading bytes (`integrations.md` §4 above), and there is no path
   to push media bytes to Google Photos from the server.
2. **No way to integrity-verify a Google Photos copy against `full_hash`** — Google Photos'
   re-encoding would invalidate any BLAKE3 comparison, and the platform offers no verifiable
   round-trip.

The push direction survived Google's 2025-04-01 Photos Library API cuts (quota is ample, OAuth
has a workable path pending confirmation), but the above two constraints make it impractical
for branchDAM's architecture.

For the full research spike, including the OAuth workaround, quota analysis, and a pending
8-day refresh-token test, see [`google-photos.md`](google-photos.md).
