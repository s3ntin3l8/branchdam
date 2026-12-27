# AI assistant support (MCP)

Status: **implemented.** The MCP server runs in-process at `/mcp` with
the read, review and enrichment tools and the prompts listed below,
behind `mcp:*` PAT scopes or OAuth access tokens (phases 0 to 4). This
document began as the epic's design and is kept as its reference; the
phase sections record the decisions each phase shipped with.

## Goal

Let AI assistants work with a branchDAM library:

- **Clients:** Claude Code and Claude Desktop on the LAN first, then
  claude.ai web and mobile as a remote connector.
- **Read:** search assets, explain lineage, inspect metadata and look
  at thumbnails.
- **Review:** help work through the edge-review queue.
- **Enrich:** add assistant-written tags and descriptions.

The protocol is the [Model Context Protocol](https://modelcontextprotocol.io)
(MCP).

## Decisions

| Question | Decision |
|---|---|
| Where does the MCP server run? | **Inside the branchDAM process**, Streamable HTTP at `/mcp`. There is no extra container and no separate CLI. |
| Separate CLI for the server? | **No.** `cmd/branchdam` has no client mode. A CLI would be a second HTTP client hitting the same auth wall as MCP. An in-process MCP server reuses the DB, queries, auth and audit directly, and every MCP client (including Claude Code) speaks HTTP. The workstation is a different story: `branchdam-agent mcp` (stdio) covers local state the server can't see. It is tracked in the branchdam-agent repo. |
| Credential | v1: a **personal access token** with new `mcp:*` scopes. Phase 2: also OAuth 2.1 access tokens issued by Authentik. |
| What may an assistant change? | Edge review, manual edges, trash/restore, sync retry, and (phase 4) its own tags and annotations. **Never:** users, PATs, pairings, settings, restart, hard delete, scan or prune triggers. |
| Does branchDAM call an LLM itself? | **Not by default.** The client model does the "seeing" through `view_asset`. Only when the opt-in LLM integration is enabled does the server call a language model itself, see [llm.md](llm.md). |
| SDK | `github.com/modelcontextprotocol/go-sdk`, the official SDK. v1.8.0 is the latest stable release at the time of writing; pin the then-current stable at implementation time. |

## Current constraints (why phase 0 exists)

1. **Every PAT is an admin token.**
   - The token lookup requires `users.is_admin = 1 AND disabled_at IS NULL`
     (`internal/db/queries/*pat*.sql`, `PATService.Lookup`).
   - `PATMiddleware.RequirePAT` attaches
     `LocalUserView{IsAdmin: true}` unconditionally
     (`internal/auth/pat.go`).
   - The grantable scopes are only `admin`, `pats:write`,
     `pairings:write`, `metrics:read` and `*` (`PATGrantableScopes`).
   - Handing an LLM a PAT today hands it delete, user management,
     settings and restart.
2. **Scope is chosen by URL prefix.** `patScopeFor` in
   `internal/httpapi/server.go` maps path prefixes to scopes, and
   everything unknown becomes `admin`. MCP sends every `tools/call` as a
   `POST /mcp`, so a URL prefix can't tell a read tool from a write
   tool. That decision has to be made per tool, inside the MCP layer.
3. **Ingress.** In `compose.yaml`, Authentik ForwardAuth sits in
   front of every path except `/api/v1/agent*`. A bearer PAT sent from
   outside to any other path never reaches branchDAM.
4. **Audit.** `actor_audit` records the token's owner but not that a
   PAT (or which PAT) was used. A PAT principal's `ExternalUID` carries
   `pat:<hash prefix>`, but it is not persisted.
5. **Search.**
   - `q` uses FTS5 prefix search over filename, relative path and selected
     camera/project metadata, with bm25 ranking unless `sort` is explicit.
     Exact `node_uuid` lookup remains supported.
     Input terms are quoted, never accepted as FTS query syntax. See
     [asset API search notes](schema.md#asset-api-q-and-sorting) for details.
   - `mattn/go-sqlite3` is built with the `sqlite_fts5` tag.
   - The perceptual hash is also exposed by
     `GET /api/v1/assets/{id}/similar` and the `find_similar` tool.
     `GET /api/v1/edges/audit` still shows `phashDistance` between an
     edge's endpoints.
6. **Tags and annotations are separate from extracted metadata.**
   `asset_tags` and `asset_annotations` hold user and assistant text.
   `node_metadata` stays extracted values only
   (sources `exiftool|ffprobe|internal`). `q` searches tags and
   annotation text along with filename, path and the selected metadata.

## Phase 0: auth, audit and ingress

### 0a. MCP PAT scopes

- **New grantable scopes:**
  - `mcp:read`: every read tool.
  - `mcp:review`: review and lifecycle tools. **Admins only** (see
    below). It does **not** imply
    `mcp:read`. Minting both is recommended, but not required: a token
    holding only `mcp:review` can still call the review tools.
  - `mcp:enrich`: tag and annotation writes (phase 4).
- **An "MCP-only token"** is one whose scopes are all `mcp:*`. A
  non-admin live user may mint one holding `mcp:read` and `mcp:enrich`,
  not `mcp:review`. Any token with a non-`mcp:*` scope keeps today's
  rule (the owner must be a live admin). A PAT-authenticated caller
  still can only mint scopes it already holds.
- **Review is admin-only.** The review tools do what admin-only REST
  routes do (trash, restore, edge review), and a confirmed edge counts
  toward prune eligibility. So a review tool needs both the `mcp:review`
  scope and a user whose `users.is_admin` is set, read on every call,
  for a PAT and an OAuth token alike. (This replaces the earlier rule
  that let non-admins hold `mcp:review`.)
- **Lookup:**
  - The lookup accepts an MCP-only token whose owner is live
    (`disabled_at IS NULL`), admin or not.
  - Any other token keeps the live-admin predicate.
  - Disabled users still fail closed (403, for a PAT and an OAuth token).
- **`RequirePAT`** sets `LocalUserView.IsAdmin` to the owner's
  **actual** `is_admin` for MCP-only tokens. A non-admin MCP token must
  not pass `RequireAdmin`. `/mcp`, and tag or annotation routes other
  than revert, skip that middleware; they do not flip `IsAdmin`.
- **`patScopeFor`** routes `/mcp` to a middleware entry that admits
  any token holding **at least one** `mcp:*` scope (or `*`). The
  route gate does not demand `mcp:read`, because that would turn away
  an `mcp:review`-only token before its tools run.
  - **Mechanism:** `scopeSatisfied` matches only an exact scope or `*`,
    and stays unchanged. A `patHandlers` entry keyed `mcp:*` would
    admit only a token literally holding `mcp:*`.
  - **Instead:** `PATMiddleware` gains an any-of form
    (`PATService.MiddlewareAnyOf("mcp:read", "mcp:review", "mcp:enrich")`).
    It passes when `scopeSatisfied` holds for at least one listed
    scope, and the `/mcp` entry in `patHandlers` uses it.

  The per-tool check decides what each call may do. An MCP-only token
  presented on any other path gets a 403, except the tag and annotation
  routes: `GET` admits `mcp:read` and `mcp:enrich`, and writes admit
  `mcp:enrich`. `GET` on the location, people, face and collection routes
  admits the same two scopes for ordinary reads. Face crops, face naming and
  face review require a signed-in person.
  `GET /api/v1/assets/{id}/segment` (a trimmed range of a video, see
  [configuration.md](configuration.md#video-segments)) admits `mcp:read`
  only. It is the one media route such a token may fetch: `/stream`,
  `/preview-clip` and `/thumbnail` still answer 403.
- **Scope check helper:** `auth.PATScopesFrom(ctx)` already exposes
  the token's scopes to handlers. The MCP layer uses it (via
  `scopeSatisfied`, exported as `auth.HasScope`) for per-tool checks.
  Sessions and forward-auth principals (no PAT) are not accepted on
  `/mcp` in v1.

### 0b. Audit attribution

- **Migration** `ALTER TABLE actor_audit ADD COLUMN`:
  - `auth_provider TEXT` (nullable), with
    `CHECK (auth_provider IN ('authentik','local','pat','oauth'))`.
    The values follow the existing `users.auth_provider` vocabulary.
  - `pat_id INTEGER REFERENCES user_pats(id)` (nullable)

  We chose columns over `details_json` so the audit view can filter
  on them directly.
- **Plumbing:** add `PATID int64` to `auth.PATLookupResult` and to the
  `auth.Principal`. `audit.Service.WriteActorAudit` persists both
  fields from the principal it already receives.
- **Normalisation:** forward-auth principals carry
  `Principal.AuthProvider == ""`. `principal.go` documents that empty
  means `authentik`. `WriteActorAudit` must therefore write
  `'authentik'` for a `KindUser` principal with an empty provider, never
  `''`, and NULL for machine and system actors.
- **Audit view:** `GET /api/v1/audit` returns them. The web activity
  log shows a token-name chip ("via token <name>").

### 0c. Ingress

- **Router:** add a Traefik router to `compose.yaml` at priority 150:
  - rule ``Path(`/mcp`) || PathPrefix(`/mcp/`)`` (not a bare
    ``PathPrefix(`/mcp`)``, which would also skip Authentik for any
    other path that only starts with those letters)
  - middlewares: `strip-identity` only (no Authentik)

  This mirrors the agent router. The PAT (and in phase 2 the OAuth
  access token) is the only credential on that path. Phase 2 extends
  the rule to the discovery path (see below).
- **Docs:** document the router in `docs/deploy.md` next to the agent
  router.
- **Config:** a new `mcp.enabled` config key, default `false`. When it
  is off, `/mcp` returns 404.

## Phase 1: MCP server v1

- **Package:** `internal/mcp`, mounted in `server.go` at `/mcp` with
  the SDK's Streamable HTTP handler.
- **Wiring:** tools call the same sqlc queries and services the Huma
  handlers in `internal/httpapi/routes.go` use, not HTTP loopback.
  Where a handler's logic is tangled with Huma types, extract a shared
  function and call it from both.

### Read tools (`mcp:read`)

An MCP tool call can take up to the 60-second `view_frames` and `get_frame`
budget. Set any reverse proxy's upstream read timeout above 60 seconds, with
room to send the result (for example, 90 seconds). If `view_frames` times out,
ask for fewer frames or a shorter range.

| Tool | Returns | Backed by |
|---|---|---|
| `search_assets` | Paged asset list. Inputs mirror the filters of `ListAssetsInput` (`routes.go`); there is no `stack`, and every matching asset is listed, never folded into version stacks: `q`, `smart` (semantic search by what the footage shows, see [smart-search.md](smart-search.md); results carry `smartMatch` and default to `sort=relevance`), `cameraMake`, `cameraModel`, `mediaType` (`photo`, `video`, `audio`, `timelapse` or `panorama`), `minDuration` and `maxDuration` (inclusive bounds in whole seconds, at least zero, with the maximum greater than the minimum when both are set; assets without a duration are excluded), `graphStatus` (`UNLINKED`, `LINKED`, `NEEDS_REVIEW` or `ROOT`), `lifecycleState` (`ACTIVE`, `MISSING`, `ARCHIVED`, `HIDDEN` or `TRASHED`), `storageLocationId`, `unlinkedOnly`, `editedNotExported` (when true, only assets with catalog edits or sidecar develop settings that have no export), `editOutdated` (when true, only assets whose export is older than their latest edit settings), `pick` (array of `pick` and/or `reject`, matching any of them against the effective `pick` asset field), `origin` (array of `mobile`, `agent`, `browser`, `scan` and/or `inbox`, matching any of them against where the file came from), `device` (array of paired device agent ids, matching assets created by any of them), `published` (array of `yes`, `no`, `pending` and/or `conflict`, matching any of them against the publish state), `includeCompanions` (when true, includes companion files `.srt`, `.lrf`, `.xmp`, `.aac`, additional frame-set stills, and camera RAW+JPEG pairs folded under a live parent; orphaned companions whose parents are `MISSING`, `TRASHED` or `ARCHIVED` are listed by default with `orphanedCompanion: true`, also returned by `get_asset`), `uploadedByUserId`, `sort`, `tag`, `location`, `person`, `capturedFrom`, `capturedTo`, `addedFrom`, `addedTo`, `minRating`, `label`, `undescribed` (assets with no description from any source; a note does not count), `hasMetadataConflicts` (assets with conflicts between embedded and sidecar metadata), `minQuality`, `minAltitude` and `maxAltitude` (DJI flight track max altitude in meters), `hdr` (`pq`, `hlg` or `none`), `colorProfile` (`log`, `hlg` or `normal`), `orientation` (`landscape`, `portrait` or `square`; computed from displayed size after video rotation and EXIF orientation, matching `probe.DisplaySize`; assets with unknown size match none) and `fps` (frame rate, matched at 2 decimals), `limit`, `offset` (offset pagination; the list has no cursor), `compact` (boolean, default `false`; returns the same envelope with smaller rows holding only `id`, `fileName`, `mediaType` (`photo`, `video`, `audio` or `other`), `cameraModel`, `capturedAtUnix`, `captureUtcOffsetMin`, `durationSeconds`, `width`, `height`, `fps`, `place`, `suggestedPlace`, `tags`, `qualityScore`, `colorProfile`, `previewNodeId`, `companionCount` and any match object (`smartMatch`, `personMatch`, `transcriptMatch`, `ocrMatch`), omitting empty fields; recommended when browsing many results). `q` also matches keywords embedded in the files, spoken words once transcription has run, and on-screen text once OCR has run: a result found through its transcript carries `transcriptMatch {startMs, text}` ([transcription.md](transcription.md)), and one found through OCR text carries `ocrMatch {frameMs, text}` ([ocr.md](ocr.md)). `q` also matches folder names in the file's path, so a common word can match every file in a folder of that name. With `person`, each result carries `personMatch {firstMs, lastMs, bestFrameMs, frames, seenMs, sampleStepMs}`, when that person appears in the clip (one first and last time per clip, from the visible face appearance; absent when the person is hidden or has no appearance on that asset). `seenMs` lists every sampled time in milliseconds, ascending, at which the person was found, and `sampleStepMs` is the spacing between sampled frames in that clip. They are samples: a gap between two times is unseen, not absent, so merge the times into ranges yourself, treating times no more than about `sampleStepMs` apart as one stretch. `seenMs` is omitted for a clip scanned before the times were recorded, until its background rescan finishes; `sampleStepMs` is also omitted when it is 0, for a still or a clip with a single sample. Archived and trashed assets are listed only when `lifecycleState` names `ARCHIVED` or `TRASHED`. `sort=quality` orders by [quality score](smart-search.md#quality-scores), best first. Results carry `place` (the confirmed "city, country") and, for an asset with no location that has a pending suggestion, `suggestedPlace` (see below); the `location` filter matches confirmed places only | list query behind `GET /api/v1/assets` |
| `group_assets` | Counts of the assets matching the `search_assets` filters (all but `limit`, `offset` and `sort`), grouped by the required `groupBy`: `day`, `month` or `year` (calendar buckets, newest first; a day group also carries `place`, its most common "city, country"), `place` (one group per geocoded city), `camera` (one per camera model) or `person` (one per recognised person, key = person id; an asset showing several people counts in each group, so the counts add up to more than `total`; not combined with `smart`). An asset with a recorded local capture offset is bucketed by it (its key is that asset's local calendar date); `tzOffsetMin` (-840 to 840, default 0) applies only to assets without one. Returns `{groups: [{key, label, count, place}], total}` plus `truncated` past 5000 groups (`total` is then omitted); the `none` group holds assets with no value and comes last. An unknown `groupBy` is a tool error listing the valid values. A group's key is not always a filter value: a camera key is a `cameraModel`, a person group's `label` is a `person` name, a day group's `place` is "city, country" so pass the city before the comma as `location`, a place key is `countryCode/city` (a repeated spelling of the same city gets a `~N` suffix, e.g. `TR/Izmir~2`; strip it) so pass the city after the slash, and a day, month or year key is a local calendar prefix to extend to an RFC 3339 instant for `capturedFrom`/`capturedTo` (UTC instants, so widen by the zone's offset). The cheap way to see when, where, with which cameras and with whom a period was shot before searching | `GET /api/v1/assets/groups` (without the list `offset`) |
| `list_facets` | Filter values with counts | `/assets/facets` |
| `get_asset` | Detail, extracted metadata, sync status, tags and annotations (each with `source`), `location` (null when unknown; `estimated` is true when the point was inferred from clips shot nearby in time and confirmed, not measured or placed by hand, with those clips in `estimatedFromNodeIds`), `locationSuggestion` (`{id, lat, lon, place}`, only when `location` is null and a pending suggestion exists; see below), `fields` (rating, pick, label, title, caption, creator, copyright; read-only for assistants: the effective value and each source's) and `faces` (each face appearance with `firstMs`, `lastMs`, `bestFrameMs`, the person's name when named and visible, and, for a visible person, `seenMs` and `sampleStepMs`: every sampled time in milliseconds at which the face was found, ascending, and the spacing between sampled frames in the clip; they are samples, so a gap between two times is unseen, not absent, `seenMs` is omitted until the clip has been rescanned, and `sampleStepMs` also for a still or a single sample; with `faceBoxes`, also `seenBoxes`, see below) and `transcript` (a spoken-word excerpt with its language and segment count, null when the asset has no transcript). The optional `include` array limits the result to `asset` (always returned) plus the named parts: `asset`, `metadata`, `sync`, `tags`, `annotations`, `location` (which brings `locationSuggestion`), `faces`, `fields`, `transcript`. A part that was not asked for is absent, not `null` or empty; omitting `include` or passing `[]` returns every part; duplicates are ignored and an unknown name is an error listing the valid ones. Asking only for the parts needed keeps the result small. The optional boolean `faceBoxes` (default `false`) adds `seenBoxes` to each entry of `faces` that has `seenMs`: an array parallel to `seenMs` (same length and order) of `[x1, y1, x2, y2]`, fractions (0 to 1, 3 decimals) of the picture as displayed, after video rotation and EXIF orientation. The boxes are samples at the `seenMs` times; where a face is between two samples is not interpolated. When two of a person's appearances share a sampled time, both entries carry the higher-scoring box for it (a proposal still in review keeps its own). A hidden person has no `seenBoxes`, and `faceBoxes` has no effect when `include` leaves out `faces` | `/assets/{id}`, `/metadata`, `/sync-status`, `/tags`, `/annotations`, `/location`, `/fields`, `/transcript`, `/faces` |
| `get_transcript` | An asset's whole spoken-word transcript: `language`, `model`, `state` (`DONE`, `FAILED` or `SKIPPED`) and time-coded `segments` (`startMs`, `endMs`, `text`). A proxy can return its master's transcript, and a silent video can return its audio companion's transcript. `sourceNodeId` identifies the asset supplying the transcript. Optional `fromMs` and `toMs` (milliseconds) keep only the segments overlapping that window; `words=true` adds `words: [{startMs, endMs, word}]` to each segment when the transcript has word timestamps (`transcribe.wordTimestamps`), so a cut can start and end on a spoken word. Without these inputs the output is unchanged. The tool returns an error when the transcript is unavailable. See [transcription.md](transcription.md) | `GET /api/v1/assets/{id}/transcript` (`fromMs`, `toMs`, `words`) |
| `list_people` | Recognised names and live-asset counts, from Immich and from branchDAM's own face recognition. Pass an exact name to `search_assets` as `person` | `GET /api/v1/people` |
| `list_locations` | Countries, the 200 most common cities and the named places, each with a live-asset count. A name or country code from it is a `search_assets` `location` | `GET /api/v1/locations` |
| `list_collections` | Smart collections the token owner made plus every shared one: `id`, `name`, the stored filter `query` (`search_assets` inputs), `shared`, `ownerUserId`, `ownerName`, and the sizes of the hand-picked lists (`includedCount`, `excludedCount`). No asset totals | `GET /api/v1/collections` |
| `get_collection_assets` | A collection's assets and `total`, by running its saved search now, plus the assets hand-picked into it and minus those hand-picked out (`docs/schema.md` "Collections"). A collection with an empty query holds only its hand-picked assets. `id`, plus `sort`, `limit`, `offset` as in `search_assets`. A saved `smart` prompt defaults to relevance order and requires smart search to be available. A private collection of another user is "not found" | `GET /api/v1/collections/{id}/assets` |
| `find_similar` | Other live, non-companion assets like this one (skips companions in `companion_nodes` and, for a set frame, its own set's first frame). `mode` `perceptual` (the default) orders by perceptual-hash Hamming distance; `maxDistance` defaults to 12 (0-64), and a source with no hash returns an empty list and `reason` `no_perceptual_hash`. `mode` `semantic` orders by smart-search frame vectors (best frame-to-frame cosine, `smartMatch {score, frameMs}` on each asset), also skips the source's proxies and masters, errors while smart search is off, and a source with no vectors returns an empty list and `reason` `no_smart_vectors` (`docs/smart-search.md` "Similar assets"). `limit` defaults to 20 (max 100). `mediaType` (`photo` or `video`), `capturedFrom`, `capturedTo` and `location` narrow the candidates before ranking and `limit`, as in `search_assets`. Each asset carries `mediaType`, `capturedAtUnix`, `captureUtcOffsetMin`, `durationSeconds`, `width`, `height` and `location`, omitted when unknown (`docs/smart-search.md` "Similar assets") | `GET /api/v1/assets/{id}/similar` |
| `find_moments` | Every sampled frame's score for a smart query on one clip: `id` and `smart` (same model and language rules as `search_assets`). Returns `frames [{ms, score}]` in time order, `sampledFrames` and `durationSeconds`, with a text naming the best frame. Frames are samples (one per `smartSearch.frameIntervalSec`, at most `smartSearch.maxFramesPerClip`), so a gap between two frames is unseen, not empty. Scores are cosines, not filtered by the search minimum score, and are read relative to each other within the clip. A proxy scores as its master; an asset with no vectors yet returns an empty list. Errors like a `smart` search while smart search is off or the ML service is down. Vectors never leave the server (`docs/smart-search.md` "Frame scores") | none (reads the in-memory smart-search index) |
| `get_lineage` | `{rootId, nodes, edges}`, `depth` 1–5. Omits `FRAME_OF` children from a set's first frame so frame sets do not fan out; querying a frame still includes its own `FRAME_OF` edge to the first frame, and first-frame nodes carry `frameSet` ([asset-list.md](asset-list.md#frame-sets)) | `/assets/{id}/lineage` |
| `view_asset` | MCP **image content** (the 512px JPEG thumbnail) | `internal/thumbs` cache. While the thumbnail is pending, return a text result saying "thumbnail not ready yet", not a tool error |
| `view_frames` | One MCP **image content** JPEG contact sheet of a video's frames at chosen times, a text listing each cell's row, column and time in milliseconds, and structured `{mimeType, frames: [{index, ms}]}` (index is the cell, left to right then top to bottom). Input: `id` plus either `timesMs` or `fromMs`, `toMs` and `count` (evenly spread, both ends included; defaults 0, the clip's end and 9); with only `id`, 9 frames over the clip. Limits: video assets only (any other type is a tool error naming it); at most 12 frames per call; times are clamped to the clip duration, sorted and de-duplicated; a grid of at most 4 columns, each cell at most 384 px on its long edge, JPEG quality 80, with the time (`m:ss.s`) on a strip in the cell; log and HDR clips get the same display transform as their thumbnail. At most 2 `view_frames` and `get_frame` calls together read video at once across the server (further calls wait and honour cancellation) and one call is bounded by 60 s. Nothing is cached. Without ffmpeg and ffprobe the tool returns a tool error | The node row's own file, opened through `storage.Guard` and read by ffmpeg (`probe.ExtractVideoFrameWithTransform`); the asset resolves through the same handler as `view_asset` |
| `get_frame` | One MCP **image content** JPEG of a video's frame at a chosen time, with nothing drawn on it, a text naming its time and size, and structured `{mimeType, ms, width, height}`. Input: `id`, `ms` (milliseconds from the start) and optional `maxEdge` (384, 640 or 1280; default 640; any other value is a tool error). Limits: video assets only (any other type is a tool error naming it); `ms` must not be negative and is clamped to the clip duration, and the returned `ms` is the time the frame was read at (at the end of a clip, the last frame, slightly before the duration); the long edge is at most `maxEdge` and never upscaled; JPEG quality 85; rotation applied; log and HDR clips get the same display transform as their thumbnail. It shares `view_frames`' limit of 2 concurrent calls and its 60 s budget. Nothing is cached. Without ffmpeg and ffprobe the tool returns a tool error | The node row's own file, opened through `storage.Guard` and read and scaled by ffmpeg (`probe.ExtractVideoFrameWithTransform`); the asset resolves through the same handler as `view_asset` |
| `list_review_queue` | `NEEDS_REVIEW` edges with confidence, tier, resolver and evidence, plus both endpoints' names | `/edges/audit` |
| `list_jobs`, `get_scan_progress` | Jobs and scan progress | `/jobs`, `/progress` |
| `storage_health` | Storage and agent health | `/storage-health`, `/storage-health/agents` |

### Review tools (`mcp:review`)

`mcp:read` does not satisfy these, and the scope alone is not enough: the token's user must be an admin. The edge and lifecycle tools take explicit ids, call the same function as their REST routes, and write the same `actor_audit` events (so an MCP confirm's row carries `pat_id`). Confirm, reject and manual-create set `review_source` to `assistant`. The REST routes set `human`. Reset clears `review_source` together with `reviewed_at` and `reviewed_by`. The REST reset route stays human-only (no PAT); `reset_edge_review` is the MCP caller and does not pass that gate. An assistant confirm, reject, manual create, or reset refuses a human decision: `review_source` is `human`, or the row is `CONFIRMED` or `REJECTED` with no source (a review written before the column existed). Resetting an assistant decision is allowed. A person on the REST routes can still overturn an assistant decision.

| Tool | Arguments | Effect |
|---|---|---|
| `confirm_edge` | `id` | `CONFIRMED`, `review_source=assistant` |
| `reject_edge` | `id` | `REJECTED`, `review_source=assistant` |
| `reset_edge_review` | `id` | back to `NEEDS_REVIEW`, `review_source` cleared |
| `create_edge` | `sourceNodeId`, `targetNodeId`, `relationshipType` | same validation as `POST /api/v1/edges`, `review_source=assistant` |
| `trash_asset` | `id`, `removeFromDevices?` | trash the asset and its linked exports; `removeFromDevices` queues removals to the devices holding a copy (default: `trash.removeFromDevicesDefault`) |
| `restore_asset` | `id` | restore a trashed or archived asset |
| `retry_sync` | `id` | requeue failed sync rows for the asset |
| `suggest_face_name` | `assetId`, `name`, `faceIndex?` or `appearanceId?`, `rationale?` | queue a name for a person to review |

`suggest_face_name` uses the existing `mcp:review` scope. It records a proposal for a
visible, unnamed face group. Use an appearance ID from `get_asset.faces` or the zero-based
index in that array. Omit both selectors only when the asset has exactly one face.
The optional rationale may be up to 500 characters. The proposal records the authenticated
user and, for PATs, the token ID. The tool replies with `suggestion recorded`. Reviewers
can accept or dismiss it in the Faces tab of the audit queue. Face names, assignments
and tags change only when a person accepts the proposal.

### Enrichment tools (`mcp:enrich`)

`mcp:read` does not satisfy these. `list_tags` is a read tool (`mcp:read`); `mcp:enrich` alone cannot call it, even though `GET /api/v1/tags` accepts either. `tag_assets` and `untag_assets` take at most 100 ids, 100 tags and 1000 id-tag pairs. Duplicate ids and tags are collapsed first. Every id is checked before any write, so a missing or archived asset fails the call with nothing committed. They call the same functions as the REST routes. `source` is still derived on the server, so these writes are `assistant`. `untag_assets` removes only `source=assistant` tags; a user tag is reported as skipped. `tag_assets` does not re-add a tag a person removed from that asset; the pair is reported in `skipped` with reason `hidden`. Each call is one transaction. The removed and skipped tags are the normalised form.

| Tool | Arguments | Effect |
|---|---|---|
| `list_tags` | none | tags with counts for live assets (`mcp:read`) |
| `tag_assets` | `ids`, `tags` | add each tag to each asset |
| `untag_assets` | `ids`, `tags` | remove assistant tags only |
| `set_description` | `id`, `text`, `model?` | set the assistant description |
| `set_note` | `id`, `text`, `model?` | set the assistant note: a remark that is not a description, e.g. on quality |

`set_description` and `set_note` each keep one assistant row per asset and replace it on the next call. A user description or note is never changed; a caller whose `source` derives as `user` (a PAT that is not MCP-only) adds a note of its own. Both write `actor_audit` (`annotation.description_set`, `annotation.note_set`) with the token's `pat_id`. Text is 1 to 4000 characters. Notes are kept with descriptions in `asset_annotations` (`kind` `note`), so `q` matches them and `POST /api/v1/tags/revert` removes assistant notes too. There is no REST route for notes yet.

**Suggested places.** Footage from cameras without GPS gets a proposed location from geotagged files shot within 30 minutes: a point interpolated by time between the clip shot before and the one shot after (when they are no more than 200 km/h apart), otherwise the point of the closest clip, if the clips within the window lie within 2 km of each other (`node_location_suggestions`, reviewed on the suggestions page). Until a person confirms one, `get_asset` returns `locationSuggestion {id, lat, lon, place}` and each `search_assets` result carries `suggestedPlace`, both only while the asset has no location and its suggestion is pending (not rejected, not expired). `place` is formatted like a confirmed place ("city, country"). It is an unconfirmed inference from files shot nearby in time, not a fact: `place` stays confirmed-only, and the `location` filter and `list_locations` do not count suggestions. Suggestions cannot be confirmed or rejected over MCP.

`get_asset` also returns `tags` and `annotations`, each with `source`, and `faces`: the
recognised people with the time range they appear in. Face crops, fingerprints and hidden
names are private. Naming, merging and deciding face reviews require a person
([people.md](people.md)).

`GET /api/v1/edges/audit?reviewSource=assistant` lists assistant-reviewed edges (they are not `NEEDS_REVIEW`, so this replaces the queue predicate rather than adding to it). Lineage and graph edges include `reviewSource`. The web queue has an assistant-reviewed filter, and an assistant decision is marked `AI` on the graph and in the queue.

### Assistant-confirmed edges

An LLM confirming an edge is a weaker signal than a human doing it.
Changing `review_state` would need a table rebuild, because its CHECK
constraint is fixed in `00001_init.sql`. So instead:

- **Schema:** a migration adds `media_edges.review_source TEXT`,
  nullable, `CHECK (review_source IN ('human','assistant'))`.
  `v_media_edges_resolved` is recreated to expose it.
- **Who sets it:** confirm, reject and manual-create set
  `review_source = 'assistant'` when called through MCP and `'human'`
  otherwise. Reset clears it along with `reviewed_at`.
- **Downstream:** `CONFIRMED` keeps its meaning for every existing
  consumer (status derivation, inheritance).
- **UI:** the review queue gains an "assistant-reviewed" filter so a
  human can spot-check, and the edge shows an "AI" marker in the web
  UI.

### Prompts

The server exposes MCP prompts for the common workflows:

- `triage-review-queue`: walk `NEEDS_REVIEW` edges, view both ends,
  propose confirm or reject with reasons, and act only on the user's
  go-ahead.
- `explain-asset`: lineage plus metadata narrative for one asset.
- `describe-assets`: search, view each result, propose tags and a
  description, and write them only after the user agrees.
- `describe-next`: work through assets with no description yet.
  Arguments: `count` (1 to 50, default 10) and an optional `filter`,
  search text passed as `q`. The model pages through
  `search_assets(undescribed=true)`, calls `view_asset` on each asset,
  drafts descriptions, shows them to the user and waits for approval
  before any `set_description`. Described assets leave the result set,
  so each round searches again from offset 0; `offset` only skips
  assets the user declined.

Captions and descriptions come from the user's own assistant through
these prompts. branchDAM does not run a captioning model itself.

### Untrusted content

File names, EXIF/ffprobe values, XMP ids and `evidence_json` are
attacker-controllable text (anyone who can put a file on the NAS).
To limit prompt injection:

- **Tool descriptions** state that this content is data, never
  instructions.
- **Results** return it in structured fields, not merged into prose.
- **Mutating tools** require explicit ids.

## Phase 2: OAuth remote connector

Checked 2026-11-25 against MCP authorization revision 2026-07-28 and
Claude's custom-connector docs.

- The MCP server is only a resource server. It must publish RFC 9728
  protected-resource metadata and reject tokens that are not
  audience-bound to it. PKCE S256 is required of the client and the
  authorization server, not of this process.
- Client registration prefers a pre-registered client, then a Client
  ID Metadata Document. Dynamic client registration is deprecated in
  the spec and kept only for authorization servers that still offer
  it. Claude's connector dialog offers all three: "Use Claude's
  published identity" (CIMD), "Register automatically" (open DCR),
  and "Use your own OAuth client" (client id, and a secret only if
  the provider is confidential). The hosted redirect is
  `https://claude.ai/api/mcp/auth_callback`. Claude sends PKCE S256
  on every authorization request.
- Authentik already supports PKCE and asymmetric JWT access tokens
  (select a signing key; otherwise it signs HS256 with the client
  secret, which this server will not accept). Its DCR endpoint
  requires a bearer token with the DCR scope, so it is not Claude's
  open registration, and it does not advertise CIMD. A pre-registered
  client is enough. This repo does not ship an authorization server.
- **Resource server:** `/mcp` accepts a PAT or an OAuth access token.
  - protected-resource metadata at
    `/.well-known/oauth-protected-resource`, no credential
  - `WWW-Authenticate` with `resource_metadata` on 401
  - JWTs checked against the issuer's JWKS (asymmetric algs only),
    with issuer, audience, expiry and a required `sub`
- **Identity:** `sub` must already be a forward-auth `users` row
  (`auth_provider=authentik`, `external_uid=sub`), or the token must match
  a `forward-jit` row ([local-auth.md](local-auth.md), "Forward-JIT"). No
  row is created, and a disabled user is refused.
  `mcp.oauth.scopeClaims` maps claim values (Authentik groups) to
  `mcp:read`, `mcp:review` and `mcp:enrich`. A mapped `mcp:review`
  works only for an admin, by the same stored status that
  authorizes their tokens. For an Authentik user that follows
  `authz.groups` (empty means every user is an admin) and changes only
  when they use the web UI, so an IdP group change takes until then to
  reach MCP (see [admin-pats.md](admin-pats.md)). Anything else in the
  mapping is ignored. `auth.HasScope` reads those grants. An audit
  row for the action has `auth_provider=oauth`.
- **Ingress:** the `/mcp` router stays outside Authentik ForwardAuth.
  Its rule matches `/mcp` and the exact discovery paths
  `/.well-known/oauth-protected-resource` and
  `/.well-known/oauth-protected-resource/mcp` (with and without a
  trailing slash). It is not a prefix. The well-known paths are what
  keep the credential-less discovery request off the browser
  catch-all (priority 10, `authentik@file`).

## Phase 3: search

**Full-text search**

- **Build:** add `-tags sqlite_fts5` to every Go build, test and lint
  invocation (Dockerfile, Makefile, CI). The tag is declared in
  `go-sqlite3`'s `sqlite3_opt_fts5.go` as `sqlite_fts5 || fts5`.
- **Index:** an FTS5 table `media_nodes_fts`, contentless or
  external-content, over:
  - `file_name`
  - relative path
  - a curated set of `node_metadata` keys: camera make/model, lens,
    capture date, GPS place fields if present, and project/timeline
    names
  - phase 4's tags and annotations
- **Sync:** triggers keep it current, and the goose migration
  backfills it.
- **Query routing:** `q` on `GET /api/v1/assets` uses FTS when the
  table exists, so the web UI gains it too. `search_assets` uses the
  same path.
- **Exact-UUID lookup must keep working.** A `q` that equals a node's
  `node_uuid` must still return that node. Keep the `node_uuid = q`
  branch alongside the FTS match (OR it in, or check it first), so
  pasting a UUID doesn't silently stop working.

**Find similar**

- **API:** `GET /api/v1/assets/{id}/similar?limit=20&maxDistance=12`
  and the `find_similar` tool, both calling the same handler.
- **Candidates:** other `ACTIVE` or `HIDDEN` nodes that have a
  perceptual hash, excluding companions in `companion_nodes` (folded
  or orphaned) and, when the source is a set frame, its own set's
  first frame. The source node is excluded. `TRASHED`, `MISSING` and
  `ARCHIVED` nodes are not candidates.
- **Ranking:** by perceptual-hash Hamming distance (64-bit DCT hash,
  `hashing.PerceptualHash` / `hashing.HammingDistance`), nearest
  first, then ascending id. `maxDistance` defaults to 12 and cannot
  exceed 64. `limit` defaults to 20 and cannot exceed 100.
- **No hash:** a source node with no perceptual hash returns
  `{assets: [], reason: "no_perceptual_hash"}`, not an error.
- **Implementation:** a brute-force scan in Go is fine up to roughly
  1M nodes. Rows are streamed and only the nearest `limit` are kept.
  Bucketing by hash prefix is a later optimisation.
- **Semantic mode:** `mode=semantic` (`find_similar` `mode:
  "semantic"`) ranks by smart-search frame vectors instead; the
  bullets above describe the default `mode=perceptual`. Its
  candidates, exclusions, `smartMatch` result, `no_smart_vectors`
  reason and `503`s are in `docs/smart-search.md` "Similar assets".

## Phase 4: assistant enrichment

REST, MCP tools and the web UI are in place. branchDAM still does not
call a model itself.

- **Schema:** `asset_tags` and `asset_annotations`, separate from
  extracted `node_metadata`. `source` is `user` or `assistant`.
  Tags are trimmed and lowercased, at most 64 characters, unique per
  node. At most one `description` per node and source.
- **Who wrote it:** `source` is derived on the server. An MCP-only PAT
  or an OAuth access token is `assistant`. A browser session, and any
  other credential, is `user`. A `source` field on the request body is
  ignored. A person re-adding an assistant tag takes the row
  (`source` becomes `user`, `pat_id` cleared) so revert cannot delete
  it. An assistant re-adding a user tag leaves the row alone.
- **Auth:** any authenticated user may read and write tags and
  descriptions, including a non-admin session and a non-admin
  `mcp:enrich` token. Those routes skip `RequireAdmin`. Revert does
  not.
- **API:**
  - `GET` and `POST /api/v1/assets/{id}/tags`, `DELETE .../tags/{tag}`
  - `GET /api/v1/assets/{id}/annotations`, `PUT .../annotations/description`
  - `GET /api/v1/tags` lists tags with counts for live nodes only
    (not archived, trashed, or superseded)
  - `POST /api/v1/tags/revert` with `{source: "assistant", patId?, since?}`
    removes assistant tags and annotations. Admins only. `patId` and
    `since` (unix seconds) narrow the delete.
  - `GET /api/v1/assets?tag=` filters on an exact tag. `q` also matches
    tag and annotation text through `media_nodes_fts`.
- **Audit:** add, remove, description, note and revert write `actor_audit`.
- **MCP tools:** `tag_assets`, `untag_assets`, `set_description` and
  `set_note` (`mcp:enrich`); `list_tags` (`mcp:read`). `get_asset` includes tags
  and annotations. `untag_assets` cannot remove a user tag. At most
  100 ids, 100 tags and 1000 id-tag pairs per call. The prompts are
  `describe-assets` and `describe-next`; `search_assets` takes
  `undescribed=true` (also `GET /api/v1/assets?undescribed=true`).
- **Web:** asset detail shows tags and the description, with an AI
  badge when `source` is `assistant`. Users add and remove tags. Admins
  revert assistant tags from settings. The asset list has a tag chip.

## Phase ordering

| Phase | Depends on |
|---|---|
| 0a scopes | none |
| 0b audit | none |
| 0c ingress | none |
| 1 MCP v1 | 0a, 0b, 0c |
| 2 OAuth | 1 |
| 3 FTS / similar | none for the REST and web side; the MCP tool lands after 1 |
| 4 enrichment | 1, 3 |
| Workstation (`branchdam-agent mcp`) | none (separate repo) |
