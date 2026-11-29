# Smart search

Smart search finds footage by what it shows. Type "red car on a bridge" or "sunset at the
beach" and get the clips whose frames look like that, even if no file name, tag or metadata
says so. It is opt-in (`smartSearch.enabled`, default off).

It uses a CLIP model: images and text are embedded into the same vector space, so a text
query can be scored against frames. Code: `internal/smartsearch` (worker, index),
`internal/immichml` (the service client), `GET /api/v1/assets?smart=` (`internal/httpapi`).

## Pipeline

1. **Engine.** The `immich-machine-learning` container that face recognition uses also serves
   CLIP, at the same URL (`faces.mlUrl`, compose profile `faces`, see [deploy.md](deploy.md)).
   branchDAM sends `POST /predict` with `entries={"clip":{"visual":{"modelName":M}}}` and a
   JPEG frame, or `{"clip":{"textual":{"modelName":M}}}` and a `text` field, and gets back a
   512-value vector. The request and response shapes are pinned against responses recorded
   from the image tag in `compose.yaml` (`internal/immichml/testdata`).
2. **Candidates.** Live images and videos on every tier: masters **and** exports. Proxies
   (targets of an active, accepted `PROXY_OF` edge) are not embedded; a proxy is scored with
   its master's vectors at query time. A node is rescanned when its file changes (`mtime:size`
   stamp) or the model changes. A `FAILED` scan is retried up to 3 times.
3. **Frames.** One frame every `frameIntervalSec` (10 s), at most `maxFramesPerClip` (8) per
   clip spread evenly over it, scaled to 448 px on the long edge. A still is one frame. ffmpeg
   and the thumbnail decoder read media through `storage.Guard`, as for faces.
4. **Storage.** All ffmpeg and HTTP work happens outside any transaction; one short writer
   transaction per node then replaces its rows in `node_clip_frames` (float32, normalised) and
   records `clip_scan_state` ([schema.md](schema.md)). If the service is down, nothing is
   written and the worker waits for its next pass (5 minutes, or a settings change).
5. **Index.** At start (first pass) the worker loads every stored vector of the configured
   model into memory, int8-quantised (one byte per value plus a scale per frame), and updates
   it after each commit. Only the worker writes it. The index only ever holds one model's
   vectors: on a model change it drops them, reloads the new model's (none at first) and the
   worker re-embeds everything. `GET /api/v1/smart-search/status` reports progress.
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
  index is loading after a model change. Lists without `smart` are unaffected.

## Model and licence

The default model is `ViT-B-32__openai` (OpenAI CLIP ViT-B/32, MIT licence, as packaged by
Immich): 512 dimensions, **English only**. The vectors come back L2-normalised, so a dot
product is the cosine similarity; branchDAM normalises again anyway.

## Privacy

Everything runs locally. Frames and queries go only to the machine-learning service at
`faces.mlUrl`, which has no authentication: keep it on the deployment's private network (the
compose profile publishes no port). Vectors are stored in the branchDAM database and held in
its memory; no API response carries one.

## Tuning

- **`minScorePercent`** (18). Text-to-image similarity is low in absolute terms: a good match
  is roughly 0.20–0.35. Raise it for fewer, surer results; lower it to see more.
- **`maxResults`** (2000). The cap on one search's results.
- **`frameIntervalSec`, `maxFramesPerClip`** (10, 8). More frames find short moments in long
  clips at the cost of scan time and memory. Changing them affects new and changed assets
  only.
- **`concurrency`** (1, restart). Assets encoded at once; CPU-only services rarely gain from
  more.
- **Memory.** The index costs about 520 bytes per frame (512 int8 values plus overhead):
  100,000 clips at 8 frames is roughly 400 MB.
- **Model.** Changing `smartSearch.model` re-embeds the whole library; until a node is
  re-embedded it does not match. Stored vectors of the old model are replaced node by node.
