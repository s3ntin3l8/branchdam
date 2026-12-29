# Smart search

Smart search finds footage by what it shows. Type "red car on a bridge" or "sunset at the
beach" and get the clips whose frames look like that, even if no file name, tag or metadata
says so. It is opt-in (`smartSearch.enabled`, default off).

It uses a CLIP model: images and text are embedded into the same vector space, so a text
query can be scored against frames. Code: `internal/smartsearch` (worker, index, tag rules),
`internal/immichml` (the service client), `GET /api/v1/assets?smart=` (`internal/httpapi`).
The same vectors drive [tag rules](#tag-rules), which tag footage from text prompts.

## Pipeline

1. **Engine.** The `immich-machine-learning` container that face recognition uses also serves
   CLIP, at the same URL (`faces.mlUrl`, compose profile `faces`, see [deploy.md](deploy.md)).
   branchDAM sends `POST /predict` with `entries={"clip":{"visual":{"modelName":M}}}` and a
   JPEG frame, or `{"clip":{"textual":{"modelName":M}}}` and a `text` field, and gets back a
   512-value vector. The request and response shapes are pinned against responses recorded
   from the image tag in `compose.yaml` (`internal/immichml/testdata`).
2. **Candidates.** Live images and videos on every tier: masters **and** exports. Proxies
   (targets of an active, accepted `PROXY_OF` edge) are not embedded; a proxy is scored with
   its master's vectors at query time. A RAW with a camera JPEG/HEIC is not embedded either:
   it is scored with the still's vectors, carries the still's quality rows and gets the still's rule tags ([people.md](people.md#rawjpeg-pairs)).
   A node is rescanned when its file changes (`mtime:size`
   stamp), the model changes, an upgrade bumps `smartsearch.EmbedVersion`, or (videos only) the
   frame sampling it was embedded with differs from `frameIntervalSec` and `maxFramesPerClip`. A `FAILED` scan is retried up to 3 times;
   changing `faces.mlUrl` (or installing `ffmpeg` and restarting) resets `FAILED`
   items' `attempts` to `0` at the start of the next usable pass (via
   `worker_fingerprints`). If the ML service is unreachable, nothing is recorded; a per-file
   timeout or engine error (5xx) from a service that still answers its health check counts as
   a failed attempt. A node is also
   listed while its `quality:version` is stale (see "Quality scores" below).
   Of a timelapse or panorama set only the first frame is embedded, so a search still finds
   the set and it has one quality score. The other frames (targets of an active `FRAME_OF`
   edge that is not `REJECTED`) are skipped. A frame embedded before its set formed loses
   its vectors, scan state, quality scores and `auto` tags on the worker's next pass; a
   frame rejected from its set is embedded again.
   **Uploads go first:** the worker starts no new file while one is being uploaded, until 60
   seconds after the last upload activity, for at most 30 minutes per hold (see
   [people.md](people.md) "How it works"). Held files stay "to do". Search and the tag rules
   keep working.
3. **Frames.** One frame every `frameIntervalSec` (5 s), at most `maxFramesPerClip` (360) per
   clip (a ceiling for very long clips, which are sampled evenly over their length). A still is one frame. ffmpeg
   and the thumbnail decoder read media through `storage.Guard`, as for faces.
   ffmpeg extracts video frames at no more than 512 px on the long edge (the size the quality
   metrics use), and each is scaled to 448 px for the model. Each frame is measured and encoded
   before the next is extracted, so memory per clip does not grow with the source resolution:
   one small decoded frame, plus a vector and a few numbers per sampled frame.
4. **Storage.** All ffmpeg and HTTP work happens outside any transaction; one short writer
   transaction per node then replaces its rows in `node_clip_frames` (float32, normalised) and
   records `clip_scan_state` ([schema.md](schema.md)). If the service is down, nothing is
   written and the worker waits for its next pass (5 minutes, or a settings change).
5. **Index.** At start (first pass) the worker loads the stored vectors of the configured
   model for every live (`ACTIVE`/`HIDDEN`, not superseded) asset into memory, int8-quantised (one byte per value plus a scale per frame), and updates
   it after each commit. Only the worker writes it. The index only ever holds one model's
   vectors: on a model change it drops them, reloads the new model's (none at first) and the
   worker re-embeds everything; after an upgrade that bumps `smartsearch.EmbedVersion`, existing
   vectors keep serving search while the worker rebuilds them in the background.
   `GET /api/v1/smart-search/status` reports progress; its `reachable` (what the status card
   shows) is cached for up to 30 seconds, and checked at once after a URL or model change.
   An asset that is trashed (or goes missing, is archived or superseded) leaves the index on
   the worker's next pass, so it has no similar assets and no frame scores while it is out.
   Its stored vectors are kept: once restored, it returns to the index on the next pass with
   no re-embedding. A proxy is scored with its master's vectors, so while the master is out of
   the index a still-live proxy of it has no smart search results either.
6. **Query.** `GET /api/v1/assets?smart=<text>` encodes the text (outside any transaction;
   recent queries are cached by text and model), then scores it by brute-force dot product
   against the frames. An asset's score is its best frame's, and the response says which
   frame (`smartMatch.frameMs`). Matches below `minScorePercent` are dropped and at most
   `maxResults` are kept, best first. The list query then shows them, ordered by relevance
   by default.

## Search API

`GET /api/v1/assets?smart=...` (also MCP `search_assets` `smart`):

- **Other filters still apply.** The ids the other filters let through (`q`, `tag`, `person`,
  `location`, `cameraModel`, `lifecycleState`, ...) are listed first and only those are
  scored, so `smart=beach&person=Anna` ranks all of Anna's clips rather than intersecting a
  global top-N with hers. With no other filter, every live asset is scored.
- **Sort.** `relevance` (score descending, ties newest first) is the default with `smart`;
  any other sort orders the matched set. Without `smart`, `relevance` is `newest`.
- **Result.** Each asset carries `smartMatch: {score, frameMs}`. `total` counts the matches
  the list shows.
- **The `maxResults` cap.** A smart search returns at most `smartSearch.maxResults` (2000)
  assets. Paging past that returns nothing more; narrow the search with a filter instead.
- **Errors.** `503` while smart search is off, while the service is unreachable, or while the
  index still holds another model's vectors after a model change. Once the worker resets it,
  searches see a partial index until the reload finishes. Lists without `smart` are
  unaffected.

## Per-asset status

`GET /api/v1/assets/{id}/enrichment` reports whether an asset's vectors were computed
(`smartSearch`: `done`, `failed`, `skipped`, `pending`, `notApplicable` for a proxy, a RAW covered by its JPEG or a
file type the worker skips, or `disabled` while smart search is off). See
[transcription.md](transcription.md#per-asset-status).

## Frame scores

MCP `find_moments` (`id`, `smart`) returns every sampled frame's score for a text query on
one clip, as `frames [{ms, score}]` in time order with `sampledFrames` and
`durationSeconds`, so an agent can see which stretches of a long clip match. Search keeps
only the best frame per asset; this does not.

- **Samples, not coverage.** Frames come from the worker's sampling (one per
  `smartSearch.frameIntervalSec`, at most `smartSearch.maxFramesPerClip`); a gap between two
  frames is unseen, not empty.
- **Scores.** The same int8 cosine as search, with no `minScore` filter or result cap. Read
  them relative to each other within the clip. A proxy scores as its best master; an asset
  with no vectors yet returns an empty list.
- **Same gates as text search.** The query goes through the text-query cache; smart search
  off or the ML service unreachable is the same error. Only timestamps and scores leave
  the server, never vectors. It takes the index read lock once, as `Search` does.

## Similar assets

`GET /api/v1/assets/{id}/similar?mode=semantic` (also MCP `find_similar` `mode: "semantic"`)
finds assets that look like a given one by their frame vectors rather than by perceptual
hash. `mode` defaults to `perceptual`, which is unchanged (`docs/schema.md` "Similar
assets").

- **Scoring.** The source's frame vectors (a proxy's: its master's; a paired RAW's: its
  JPEG's) are compared with
  every live (`ACTIVE`/`HIDDEN`), non-companion asset's. An asset's score is the best cosine over every
  pair of a source frame and one of its frames; `smartMatch.frameMs` is the asset's frame of
  that pair. A candidate proxy scores as its master, as in text search. Scoring runs on the
  in-memory index with no transaction open; nothing calls the Immich ML service.
- **Excluded.** The source itself, its masters and every proxy of either (the same
  footage), companions, folded or orphaned (`companion_nodes`: set frames, `.lrf`/`.srt`/`.xmp`/`.aac`),
  and — when the source is a folded frame — its own set's first frame (its active,
  accepted `FRAME_OF` parent); other sets' first frames remain candidates.
  `TRASHED`, `MISSING` and `ARCHIVED` assets are never candidates.
- **Result.** The best `limit` (default 20, maximum 100), best first, ties by id; only
  those `limit` are kept while scoring. Each asset
  carries `smartMatch: {score, frameMs}` and no `distance`; `maxDistance` is ignored.
  `minScorePercent` and `maxResults` do not apply: they are tuned for text-to-image scores,
  and image-to-image scores run much higher.
- **No vectors.** A source the worker has not embedded (yet), or one it skipped, returns an
  empty `assets` list and `reason` `no_smart_vectors`.
- **Errors.** `503` while smart search is off or the index still holds another model's
  vectors after a model change. Once the worker resets it, requests see a partial index (a
  partial ranking, or `no_smart_vectors`) until the reload finishes.

### Narrowing and result fields

Both modes (`perceptual` too) take optional filters that narrow the candidates **before**
ranking and `limit`. They run through the asset list's own filter query, so they mean what
they mean there:

- `mediaType`: `photo` or `video` (repeatable on the route, any-of). As on the asset list,
  `photo` leaves out both ends of an accepted `FRAME_OF` edge.
- `capturedFrom`, `capturedTo`: RFC 3339, from inclusive, to exclusive, on the corrected
  capture time. An asset with no capture time matches no range.
- `location`: city, region, country (name or ISO code) or named place, case-insensitive
  (repeatable on the route, any-of).

With any filter set, a superseded asset is not a candidate, as it is not on the list. An
invalid media type or range is a `422` (a tool error over MCP).

Each result also carries `mediaType`, `capturedAtUnix`, `captureUtcOffsetMin`,
`durationSeconds`, `width`, `height` (the size as shown) and `location`, omitted when
unknown, read for the whole page in one query. `location` has `get_asset`'s `lat`, `lon`,
`source`, `countryCode`, `country`, `admin1`, `city`, `estimated` and `places`; the
altitudes, source and basis node ids, author and update time need `get_asset`.

## Lineage proposals

With `graph.clipLineage.enabled` (off by default) the frame vectors also propose lineage
for an export the deterministic resolvers could not link: renamed, re-encoded, XMP dropped,
sometimes re-timed (`graph.ClipSimilarityResolver`, `internal/graph/clip.go`).

- **When.** For a node still `UNLINKED` after Tiers 1–3: at the end of every resolve (scan,
  upload, agent) and right after the worker indexes the node's vectors. Only while smart
  search is usable and the index holds vectors for both nodes. Scoring runs on the reader
  and the in-memory index with no transaction open; the proposals are then upserted in one
  short writer transaction that re-checks the child is still `UNLINKED` and the pair still
  unrelated.
- **Existing library.** Turning the setting on (or lowering `minScore`) proposes nothing for
  assets already indexed until they are resolved again: run a full scan.
- **Not a dead end.** A node whose only open edges are CLIP proposals still counts as
  unlinked for the reverse-lineage pass, so a master arriving later still links it by
  filename, XMP or project reference.
- **Child.** An export-role file (`jpg`, `jpeg`, `mp4`, `mov`) that is not a RAW, a camera
  original, a proxy, or on a Tier-3 master archive.
- **Candidates.** Live masters (still or camera RAW, or anything on a Tier-3 master archive)
  captured no later than the child (the child's corrected capture time, else its file
  mtime; a master without a capture time passes), at least 90 percent of the child's
  duration (an unknown duration passes), and with no edge at all to or from the child, of
  any relationship type or review state: a `REJECTED` pair is never proposed again. The best
  `maxCandidates` (k, default 5) by best frame-to-frame cosine at or above `minScore`
  (default 90 percent) are proposed.
- **Confidence.** The cosine maps linearly from `minScore`..1 onto 0.50..0.75; agreement adds
  bonuses (same camera model +0.03, pHash within 10 bits +0.04 or within 20 bits +0.02,
  durations within 5 percent +0.02). It is hard-capped at 0.84, below the Tier-3
  auto-accept threshold of 0.85, so every edge is `NEEDS_REVIEW`, Tier 3, resolver
  `clip_similarity`, and never a prune path until a human confirms it.
- **Evidence.** `{"clip_similarity": {"score", "frameMs", "cand_frameMs", ...}}`: the cosine,
  the child's and the master's frame of the best pair, and each bonus that fired. The review
  queue shows it with a "visually similar" label.
- **Tuning.** Image-to-image cosines run much higher than text-to-image ones. The default
  of 90 percent is a conservative starting point, not a value measured on a real library:
  tune it on yours, lowering it to see more, weaker proposals.

## Quality scores

Culling signals for finding the sharp, well-exposed takes of a shoot. The smart-search
worker measures them on the frames it already samples (no extra decode or ffmpeg call;
before the 448 px CLIP resize; a still is measured as decoded, before it is turned upright,
because the metrics do not meaningfully depend on rotation), so they exist only while smart search is enabled and the
machine-learning service is reachable. Code: `internal/quality` (pure functions on an
`image.Image`), `internal/smartsearch/worker.go` (storage).

- **Per frame.** The frame is reduced to Rec. 601 luma (0–255), box-averaged down to 512 px
  on the long edge.
  - *Sharpness*: the variance of the 4-neighbour Laplacian. Higher is sharper; a blurred or
    out-of-focus frame scores far lower.
  - *Exposure*: mean luminance (0 black to 1 white), and the percentage of pixels that are
    clipped highlights (luma ≥ 250) or crushed shadows (luma ≤ 5).
- **Per node.** Stored as `node_metadata` rows, source `internal`:

  | Key | Value |
  |---|---|
  | `quality:sharpness` | best sharpness over the frames (one sharp frame makes a usable take) |
  | `quality:exposure_mean` | median mean luminance over the frames, 0–1 |
  | `quality:clipped_pct` | median clipped-highlight plus crushed-shadow percentage, 0–100 |
  | `quality:face_score` | only when the node has face appearances: best detection score × the face box's share of the frame area |
  | `quality:score` | the combined score, 0–100 |
  | `quality:version` | the `quality.Version` the scores were computed with |

- **Combined score.** With `S = min(1, ln(1 + sharpness) / ln(501))`,
  `E = 0.5 · (1 − 2·|exposure_mean − 0.5|) + 0.5 · max(0, 1 − clipped_pct / 30)` and
  `F = min(1, face_score / 0.05)`:
  `score = 100 · (0.6·S + 0.4·E)` without faces, `100 · (0.5·S + 0.3·E + 0.2·F)` with faces.
  A sharpness of 500 counts as fully sharp; a 0.8-confidence face covering 6.25 % of the frame
  counts as a full-weight face.
- **Faces.** Face recognition runs on its own schedule. Each pass first brings
  `quality:face_score` and `quality:score` up to date for nodes whose face appearances
  were added or changed since their quality scan, from the stored metrics alone (no
  decode). A node whose faces all went away keeps its face score until its next quality
  scan (a file change or a version bump).
- **Backfill and versioning.** A node is a candidate while its `quality:version` row differs
  from `quality.Version`. Existing nodes are scored on the worker's next pass, and bumping the
  version (any change to the metrics, the formula or the frames measured) recomputes every score.
  Version 2 measures video frames that ffmpeg has already scaled. When the node's
  CLIP scan is settled for its file, model and embed version (`DONE`, `SKIPPED`, or `FAILED` with no retries
  left), only the quality scores are recomputed: frames are sampled and measured, nothing is
  re-encoded, and `node_clip_frames`, `clip_scan_state` and the index stay as they are.
  These nodes count in the status `backlog`. A scan that decodes no frame keeps any earlier
  scores but is still stamped, so it is not retried every pass; the exception is a `DONE`
  node that yields no frame during a quality-only recompute (a storage blip, an ffmpeg
  timeout), which stays unstamped and is retried on the next pass, up to 3 times in a row
  (counted in `quality:attempts`); after that it is stamped with its earlier scores.
- **API.** `GET /api/v1/assets?sort=quality` lists the best score first, with unscored assets
  last (newest first among them). `minQuality` (1–100) keeps assets scoring at least that;
  unscored assets never match. Both combine with every other filter, work in smart
  collections (`minQuality` is stored, the sort is not) and in MCP `search_assets`.
  `GET /api/v1/assets` and `GET /api/v1/assets/{id}` (so also MCP `search_assets` and
  `get_asset`) carry each asset's `qualityScore` (0–100, the `quality:score` row); it is
  omitted for an unscored asset.
  Proxies are not scanned, so they have no score of their own.

## Tag rules

A tag rule turns a text prompt into a dynamic tag: "tag `beach` when frames match *a photo
of a beach* with a score of at least 0.24". Footage that matches gets the tag as soon as it
is indexed, and loses it when it stops matching. Code: `internal/smartsearch/rules.go`,
`internal/tags` (`SetAutoTx`), `/api/v1/tag-rules` (`internal/httpapi/tag_rules.go`).

- **Rule.** `tag` (normalised like any asset tag), `prompt` (1 to 256 characters),
  `threshold` (0 to 1, compared with the asset's best-frame score) and `enabled`. Several rules
  may assign the same tag (say *a beach* and *the seaside*); an asset holds it when any of
  them matches, with the best score. Stored in `tag_rules` ([schema.md](schema.md)).
- **Assignment.** A matching asset gets an `asset_tags` row with source `auto`, `confidence`
  = the score and `model` = the CLIP model. Scores come from the same in-memory index the
  search uses, so a score exactly at the threshold matches. Prompts are encoded outside any
  transaction and cached by prompt and model.
  - **New footage.** Right after the worker commits an asset's frames, it scores the asset
    against every enabled rule and updates its `auto` rows in one short transaction.
  - **Sweep.** Creating, changing or deleting a rule (and every start, and a model change)
    re-applies all enabled rules to every indexed asset in the background, in transactions of
    200 assets. A disabled or deleted rule, or a raised threshold, removes the tag from
    assets that no longer match. An asset with no vectors for the current model (not embedded
    yet) keeps the `auto` tags an enabled rule still assigns and loses the rest. The sweep
    runs before the worker embeds new footage and between its batches, so a rule change does
    not wait for the backlog. Scoring needs the ML service: while smart search is off or the
    service is down, only removals happen (a deleted or disabled rule's tag goes from every
    asset no other enabled rule with that tag covers); new matches and a raised threshold
    wait for the service.
  - **Unencodable prompts.** When the service refuses one rule's prompt (or returns a vector
    that does not fit the index), that rule scores nothing but is not treated as deleted:
    every `auto` row carrying its tag stays as it is, on new footage and in the sweep, while
    the other rules apply normally. The worker retries a refused prompt on each pass and
    sweeps again, with no rule change, once it encodes; a vector that does not fit waits for
    the next rule change, start or model change.
  - **Archived and trashed assets.** They leave the index (see "Index" above), after which
    rules do not score them. Like any asset without vectors, they keep the `auto` tags an enabled
    rule still assigns and lose the rest; a restored asset is scored again by a sweep on the
    worker's next pass. A preview's `count` and `matches` cover live assets only.
  - **Assistant removals.** An assistant removing or reverting a tag hides nothing, so a tag
    an enabled rule assigns comes back as `auto` with the sweep that removal starts.
  - **Proxies.** Proxies are never embedded, so they are not scored. An `auto` tag on a master
    reaches its proxies (and renders and exports) as a `lineage` copy, like any other tag
    ([schema.md](schema.md) "Tags and annotations").
- **Precedence and removed tags.** `auto` ranks below `user`, `assistant`, `catalog` and `embedded` and
  above `lineage`. A rule never touches a tag a person, an assistant, a catalog or the file's keywords
  already set on the asset, and removing the rule leaves those rows alone. When a person
  removes an auto tag from an asset, the tag is hidden there (`asset_tags_hidden`): no rule
  adds it back, and lineage does not copy it to that asset or below it. Adding the tag by
  hand again lifts that.
- **Choosing a threshold.** Text-to-image scores are low in absolute terms (see Tuning):
  0.20 to 0.30 is typical for a good match with `ViT-B-32__openai`. Preview a rule before
  saving it, and start high: a rule that is too loose tags many assets at once.

### Tag rules API

Signed-in users may list rules. Creating, changing, deleting and previewing them is for a
person in an admin group: assistants (MCP sessions, `mcp:*` tokens) and devices are refused.

- `GET /api/v1/tag-rules`: every rule.
- `POST /api/v1/tag-rules` `{tag, prompt, threshold, enabled?}` (`enabled` defaults to true),
  `PUT /api/v1/tag-rules/{id}` (same body; a missing `enabled` keeps the rule's current
  state, so a disabled rule stays disabled), `DELETE /api/v1/tag-rules/{id}`. Each one is
  audited (`tag_rule.created`, `tag_rule.updated`, `tag_rule.deleted`) and starts a sweep.
- `POST /api/v1/tag-rules/preview` `{prompt, threshold}` (an unsaved rule) and
  `POST /api/v1/tag-rules/{id}/preview` (a saved one, enabled or not) return `count` (how
  many assets would be tagged now), `model` and `matches` (the best 20:
  `assetId, nodeUuid, fileName, lifecycleState, score, frameMs`). A preview writes nothing
  and is not audited. It returns `503` while smart search is off, the service is unreachable
  or the index is loading, like a search.

### Tag rule suggestions

Admins need not guess which concepts occur in the library: a suggestion job scores a
built-in vocabulary and proposes rules worth adding. Code: `internal/smartsearch/suggest.go`,
`internal/httpapi/tag_rule_suggestions.go`; the Suggestions panel under the tag rules.

- **Vocabulary.** About 350 short concepts for photo and video libraries (scenes, subjects,
  activities, shot types such as *aerial shot*, *underwater*, *night city*), embedded as
  `internal/smartsearch/vocabulary.txt`: an English CLIP prompt and a German tag name per
  line. Prompts are lowercase ASCII (they travel in a URL path).
- **Job.** An admin starts it; it is a `scan_jobs` row of kind `TAG_SUGGESTIONS` in the jobs
  list (`filesSeen` = prompts scored, `filesFailed` = prompts the service refused). It
  encodes each prompt once per model (kept in memory for the next run, apart from the search
  cache), with no transaction open, and counts the indexed assets whose best frame scores at
  or above 0.24 (the editor's default threshold). Prompts that match between 0.5% and 30% of
  the indexed assets are proposed, most matches first; prompts any rule (enabled or not)
  already uses (ignoring case and surrounding spaces) are left out. The result replaces the
  stored proposals in one transaction.
  One job runs at a time; a refused prompt is skipped, while the service being down or the
  index changing model fails the job. A job cut short by shutdown ends `CANCELLED`.
- **Accept** creates the rule **disabled** (the proposal's prompt and German tag, threshold
  0.24) and removes the proposal: preview, tune and enable it in the editor. Nothing is ever
  enabled automatically. **Dismiss** hides a proposal in this browser only (local storage).

Every route is for an admin person, `GET` included; devices and assistants are refused.

- `GET /api/v1/tag-rules/suggestions`: `suggestions` (`prompt, tagName, matchCount,
  sampleNodeIds`: up to five asset ids, best first; prompts that gained a rule since the
  job ran are left out) and `job` (the latest suggestion job, absent before the first).
- `POST /api/v1/tag-rules/suggestions/run`: starts a job, returns `{jobId}`; audited as
  `tag_rule.suggestions_run`. `409` while one runs, `503` while smart search is off or the
  index is loading.
- `POST /api/v1/tag-rules/suggestions/{prompt}/accept` (`prompt` percent-encoded): returns
  the new rule; audited as `tag_rule.created` with `"suggested": true`. `404` for a prompt
  with no proposal, `409` when a rule already uses it (compared like the list:
  ignoring ASCII case and surrounding spaces).

## Model and licence

The default model is `ViT-B-32__openai` (OpenAI CLIP ViT-B/32, MIT licence, as packaged by
Immich): 512 dimensions, **English only**. The vectors come back L2-normalised, so a dot
product is the cosine similarity; branchDAM normalises again anyway.

## Languages

A smart query is understood only in the languages of the model's text encoder.
Settings → Smart search → CLIP Model offers:

| Model | Languages | Vectors | Service RAM | Download |
|---|---|---|---|---|
| `ViT-B-32__openai` (default) | English only | 512 | about 0.7 GB | about 1.5 GB |
| `XLM-Roberta-Large-Vit-B-16Plus` (recommended for German) | German, English and many more | 640 | about 2 GB | about 5.7 GB |
| Custom | any CLIP model name the service knows | | | |

Measured against the pinned `immich-machine-learning:v3.4.2` on CPU (resident memory of
the service with the model loaded, size in its model cache). With the default model a
German query still runs, but ranks unreliably: on sampled library footage
"Sonnenuntergang am Strand" ordered the clips differently from "sunset at the beach".
With `XLM-Roberta-Large-Vit-B-16Plus`,
"Sonnenuntergang am Strand" and "sunset at the beach" encode to nearly the same vector
(cosine 0.999) and rank the same footage, and "Blick aus dem Flugzeugfenster" finds the
same clip as "view from an airplane window", with about the same score (0.31). No query
is translated: the model reads both languages itself.

Immich's `nllb-clip-*-siglip` models are multilingual too, but their text encoder expects
the query's language as a hint and assumes English without one. branchDAM sends only the
model name, so a German query would be read as English; that is why the curated choice is
`XLM-Roberta-Large-Vit-B-16Plus`, which needs no hint.

Switching models:

- **Re-indexes everything.** Vectors of different models never mix (the index's model and
  dimension guard). Until a node is re-embedded with the new model it does not match.
- **First use downloads the model** into the service's cache, which takes a while. A
  request that times out meanwhile is treated as "service unavailable": nothing is recorded
  and the worker tries again.
- **The index grows** with the dimension: about 650 bytes per frame at 640 dimensions
  instead of 520 at 512.
- **Scores shift a little** between models; check `minScorePercent` after switching.

The default stays `ViT-B-32__openai`, so an upgrade never re-indexes a library on its own.
MCP's `search_assets` description names the active model and its languages, so an
assistant knows which language to write `smart` in.

## Privacy

Everything runs locally. Frames and queries go only to the machine-learning service at
`faces.mlUrl`, which has no authentication: keep it on the deployment's private network (the
compose profile publishes no port). Vectors are stored in the branchDAM database and held in
its memory; no API response carries one.

## Tuning

- **`minScorePercent`** (18). Text-to-image similarity is low in absolute terms: a good match
  is roughly 0.20–0.35. Raise it for fewer, surer results; lower it to see more.
- **`maxResults`** (2000). The cap on one search's results.
- **`frameIntervalSec`, `maxFramesPerClip`** (5, 360). The interval sets the density; the cap
  is a ceiling for very long clips (360 frames at 5 s covers 30 minutes, longer clips are
  sampled evenly). More frames find short moments in long clips at the cost of scan time and
  memory. The sampling a video was embedded with is recorded in `clip_scan_state.sampling`
  (`<interval>:<cap>`); changing either setting re-embeds every existing video in the
  background, replacing its frames in one writer transaction, and the old vectors keep
  answering searches until then. Still images are not re-embedded. Videos embedded before the
  upgrade that introduced the column have no recorded sampling and are re-embedded once. The
  status backlog counts videos waiting for re-embedding like any other pending item.
- **`concurrency`** (1, restart). Assets encoded at once; CPU-only services rarely gain from
  more.
- **Memory.** The index costs about 520 bytes per frame (512 int8 values plus overhead):
  100,000 clips at 120 frames (a 10-minute clip at the default 5 s interval) is roughly 6 GB
  (about 7.8 GB with a 640-dimension model). A clip costs at most `maxFramesPerClip` frames (about 190 KB at 360), which bounds the growth.
  Loading the index (at start and after a model change) reads the stored float32 vectors in
  pages of 64 assets, so they are never all held in memory at once; searches answer 503 and the
  status reports `reindexing` until the load has finished.
- **Model.** Changing `smartSearch.model` re-embeds the whole library; until a node is
  re-embedded it does not match. Stored vectors of the old model are replaced node by node.
