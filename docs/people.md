# People: who is in the footage

branchDAM knows who appears in an asset from three sources, all stored in `node_people`
(see [schema.md](schema.md) "People" and "Faces"):

| `source` | Where it comes from |
|---|---|
| `immich` | Named people Immich recognised on an **export** ([integrations.md](integrations.md) "Recognised people import") |
| `lineage` | Copied from an export back to its single source |
| `faces`, `faces_proxy` | branchDAM's own face recognition on **originals**, and copied to their proxies (this page) |
| `user` | Reserved for people a person adds by hand |

Search with `GET /api/v1/assets?person=Anna`, the `q` full-text search, or MCP
`search_assets {person}`. Removing a person from an asset (`DELETE
/api/v1/assets/{id}/people/{name}`) is remembered: no source adds them to that asset again.

## Decision (2026-11-29, #672)

Immich only sees the end products that are exported to it, and it detects faces on **one
frame per video** (its preview image). Camera originals never reach it. So branchDAM runs its
own recognition on originals, sampling many frames per clip. It does not ship a model.
Detection and face fingerprints come from **Immich's machine-learning service**
(`immich-machine-learning`), called over HTTP. That service is maintained, has CPU and GPU
builds, and can be the one an existing Immich already runs.

- **Scope:** originals only, meaning live images and videos that are not on a `TIER2_EXPORTS`
  location and are not the target of an accepted `PROXY_OF` or `FINAL_EXPORT` edge.
  - A `FINAL_EXPORT` edge from the `frame_set_result` resolver does not count: a timelapse or
    panorama's rendered result is a camera original, so it is scanned.
  - Proxies get their master's people (`faces_proxy`).
  - Exports keep the Immich import.
  - A RAW with a camera JPEG/HEIC is not scanned (see "RAW+JPEG pairs").
- **Assignment:** a face is tagged automatically when it is very similar to a named person.
  Borderline matches wait in the review queue, and a person's "not this person" or removal
  sticks.
- **Opt-in:** `faces.enabled` is off by default. Face fingerprints are biometric data.

## RAW+JPEG pairs

A camera that writes RAW+JPEG records one picture twice, so only the still is analysed. A RAW
is left out of face recognition, smart search and on-screen text while all of these hold:

- it is the **source** of an active `CAMERA_PAIR` edge that is `AUTO_ACCEPTED` or `CONFIRMED`,
  to a `jpg`/`jpeg`/`heic`/`heif`;
- the still is live (`ACTIVE` or `HIDDEN`, not superseded);
- that worker analyses the still itself (for example, faces never scans a still on an exports
  location, so such a pair leaves the RAW scanned);
- the still's current file version was not skipped as unreadable and has not failed three times.
  A JPEG or HEIC that cannot be analysed leaves the RAW to be analysed itself. For on-screen text,
  a JPEG with no text counts as read.

With several such stills, the one with the lowest node id is used. The RAW shows the still's
people (`faces_proxy`), text and search results wherever a proxy shows its master's, and so do
the RAW's own proxies. It takes the still's quality values.

A face moved into an unnamed group through the API is recorded from migration 00147 on
(`face_appearances.moved_by_hand`); an earlier such move left no trace and cannot be told apart
from the matcher's own grouping.

**A RAW analysed before it was paired** keeps its own results until the still has been
analysed with the current settings. The worker's next pass then removes them in small batches:

- automatic faces, and the RAW's OCR lines, frame vectors and scan states, are removed;
- faces a person confirmed, assigned, moved, rejected or answered a suggestion for are kept, as is
  the last face of a named, hidden or "not the same person" cluster;
- people added by hand or imported from Immich, and slate proposals, are not touched.

If the pair is rejected, or the still is trashed or goes missing, the RAW is analysed again.
The rule does not change thumbnails, perceptual hashes, transcripts, pruning, publishing,
retiring or graph status.

## How it works

1. **Candidates.** `faces.Worker` picks originals that have no scan yet or whose file changed
   (`mtime:size`). A scan that failed is retried up to 3 times; changing `faces.mlUrl`
   (or installing `ffmpeg` and restarting) resets `FAILED` items' `attempts` to
   `0` at the start of the next usable pass (via `worker_fingerprints`).
   - If the ML service is unreachable, nothing is recorded and the asset is tried again next pass.
     A per-file timeout or engine error (5xx) from a service that still answers its health check
     counts as a failed attempt.
   - Only a completed scan replaces an asset's faces. A failed or skipped one (unreadable
     file, missing ffmpeg, the engine refusing the frame) keeps what the last good scan found.
   - The worker re-reads `faces.enabled`, `mlUrl` and `model` before every asset, so turning
     faces off stops a running pass.
   - **Uploads go first.** The worker starts no new file while one is being uploaded, and waits
     until 60 seconds after the last upload activity (agent, browser and resumable uploads,
     including the inbox route). A file already being scanned finishes. Uploads less than 60
     seconds apart count as one hold, and after 30 minutes of it the worker runs anyway; only an
     upload after a 60 second quiet period holds it again. Held files stay "to do" (no attempt
     is counted), and a manual rescan waits too. Smart search and on-screen text recognition
     hold the same way.
   - **Timelapse and panorama sets are skipped whole**: the first frame and every frame joined
     to it by an active `FRAME_OF` edge that is not `REJECTED`. A frame scanned before its set
     formed loses its automatic faces (with fingerprints and crops) and scan state on the
     worker's next pass. Faces a person named, confirmed, moved to a person or said are not
     someone are kept and logged at `INFO`; faces the matcher assigned on its own are removed,
     even to a named person. A frame rejected from its set is scanned again, and that scan (like
     any later one of a file that has been in a set) keeps those faces.
2. **Frames.** No transaction is open while this runs.
   - **Videos:** a frame every `faces.frameIntervalSec` seconds (default 3), at most
     `faces.maxFramesPerClip` (default 200) spread evenly over the clip. Each frame is one
     ffmpeg seek. A clip shorter than the interval gets one frame, so a person in it has one
     point in time instead of a range. The scan records its sampling (`face_scan_state.sampling`,
     `<scan version>:<interval>:<cap>`, e.g. `2:3:200`); a video whose recorded sampling differs
     from the current one is scanned again in the background, once, after you change either
     setting (and once after upgrading from a version that recorded none). Until then its faces
     stay as they are. Still images are not rescanned for a sampling change. The scan version
     (`faces.ScanVersion`) is bumped when a change to what a scan stores should rescan videos.
   - **Stills:** decoded like thumbnails, including RAW embedded previews; HEIC/HEIF through ffmpeg.
     A photo is shrunk to the size the worker needs first and turned upright (EXIF orientation)
     last, so a rotated photo costs no more memory than an unrotated one. Smart search and
     on-screen text recognition read stills the same way.
   - Frames are scaled to `faces.frameMaxPx` (video frames by ffmpeg as they are extracted)
     and sent to `POST /predict` (faces at or above `faces.minScorePercent`).
   - **Memory per clip.** Frames are detected one at a time and then dropped. The scan keeps each
     frame's detections and fingerprints and one small crop per appearance, so memory does not
     grow with the source resolution.
   - `faces.maxFramesPerClip` is limited to 1–200 in the settings. A stored setting above that is
     ignored with a warning, and the `config.yaml` or default value applies. `config.yaml` itself
     is not checked.
3. **Tracks.** Within one clip, faces that look alike (cosine ≥ 0.5) across frames become one
   *appearance*. Two faces in the same frame are never merged. An appearance keeps:
   - the mean fingerprint;
   - the best face (time and box) and a 256 px crop;
   - the first and last time seen;
   - every sampled time the face was found (`face_appearance_frames`: time, box and detection
     score, one row per sampled frame; a still has one row at 0 ms), written in the same
     transaction as the appearance and deleted with it. The assistant API reports them as
     `seenMs` with `sampleStepMs`, the spacing between the clip's sampled frames
     (`face_scan_state.sample_step_ms`). They are samples: a gap between two times is unseen,
     not absent. Videos scanned before this was recorded gain the times when the background
     rescan (scan version 2) reaches them; until then the fields are omitted. The web UI does
     not show them.
4. **Match.** Each appearance is compared with every known person (*cluster*), both by their
   average fingerprint and by their closest examples (the mean of the three most similar faces),
   whichever scores higher. Merging or assigning faces therefore widens what a person matches:
   a second look, such as a profile or sunglasses, is recognised once it is part of them.
   Proposals still waiting for review are not examples. On a rescan, an asset's own
   auto-assigned or unnamed faces are ignored unless they are the person's only faces,
   while user-assigned faces (named, merged from an unnamed cluster, moved, or confirmed) stay as examples.
   - **Named, similarity ≥ `faces.autoAssignPercent`:** tagged (`ASSIGNED`, by `auto`).
   - **Unnamed or hidden, ≥ 0.5:** joins that cluster (`UNNAMED`).
   - **Named, 0.45 up to the auto-assign threshold:** a proposal (`NEEDS_REVIEW`).
   - **Otherwise:** a new unnamed cluster.

   **Someone already seen in the clip.** A person who leaves a clip and comes back looking
   different (in profile, further away) starts a new appearance, which may not reach 0.45
   against the library. So a face that matches no named person is also compared with the faces
   assigned (by `auto` or a person) to named, visible people in the same asset. From a
   similarity of 0.35 to one of them, it is proposed (`NEEDS_REVIEW`) for the most similar such
   person, with that similarity. It is never assigned this way.
   - This applies to a face that would start a new unnamed cluster, or is in or would join an
     unnamed, visible cluster whose faces are all from this asset. A cluster with faces from
     other assets is left alone.
   - A person is skipped when the face was rejected for them, or when they have an assigned or
     proposed face in the same frame. Of two faces in one frame that qualify for one person,
     only the more similar one is proposed.
   - A face without stored sampled times is left alone, and so is a person who has such a
     face in the clip. All faces of a still share one time, so photos are not affected.
   - A scan applies this after all appearances of the clip are matched, so a person recognised
     late in the clip helps earlier faces too.

   **One person per frame.** Two faces visible in the same frame are two people, so only one of
   them is assigned to a named person automatically. The more similar one keeps the name (a tie
   goes to the earlier appearance); the others become proposals (`NEEDS_REVIEW`) for that
   person, since they may really be there twice (a mirror, a photo on a wall, a collage).
   "Visible in the same frame" means that two appearances share a sampled time
   (`face_appearance_frames`; an appearance without rows counts as seen at its best frame only,
   and a still has one time, so all its faces are visible together). A face a person assigned is
   never changed and always keeps the name. On a rescan, one old user-assigned face is carried
   to at most one of several appearances of the same frame, the most similar one. Hidden people
   and unnamed clusters are not affected, and naming, merging, moving or confirming by a person
   may still put two faces of one frame into the same person.
5. **Tags.** Each named, visible person with an assigned appearance gets a `faces` row on that
   asset, and its accepted `PROXY_OF` children get a `faces_proxy` row. A name the asset
   already has from Immich keeps its Immich row.

A person then works with the results:

- **Name** an unnamed cluster. Its faces become that person's, and every asset is tagged.
  Using a name another cluster already has merges the two.
- **Merge** two clusters. Merging a named person into an unnamed one goes the other way, so
  the name is kept. A plain merge of two people with different names is refused, so a name
  never silently disappears; renaming one to the other's name merges them deliberately.
- **Hide** a cluster: for someone who is often in the footage but should not be named. It
  tags nothing, but still absorbs that person's faces (as theirs) so they don't show up again
  as "new". Hiding a visible cluster also collects the faces of them already seen once: an
  unnamed face that is the only face of a visible, unnamed cluster joins it when its
  similarity is at least 0.5. It stays where it is if it was rejected for this person or
  for another collected face, one of this person's faces was rejected for it, it was marked
  **Not the same** as this cluster or as another matching face's, it shares
  a frame with one of their faces, its asset is archived, trashed or superseded, or is more similar to a named, visible person or to
  another cluster with two or more faces. Each face is compared with the cluster as it was
  when you hid it, so a collected face pulls in no other. The page says how many were
  collected, offers **Unhide**, and the activity log records the number. Clusters with two or
  more faces are never collected, and hiding an already hidden cluster collects nothing.
  Unhiding shows the cluster with the collected faces and tags all of them if it is named.
- **Forget** a cluster. Its faces, fingerprints, crops and tags are deleted. Faces that were
  only proposed for that person may be someone else, so they are kept, each as a new
  unnamed cluster. If the forgotten person appears in new footage, they show up again as a
  new unnamed cluster; to stop seeing them, use **Hide** instead.
- **Confirm** or **reject** a proposal, or **reject** an assigned face ("not this person"). A
  rejected face becomes its own unnamed cluster and is never proposed for that person again.
- **Move** a face to another person.

### Probably the same person

Matching compares new faces with groups, never two existing groups, so one person can end up
in several unnamed ones (with and without sunglasses, say). `GET /api/v1/faces/same-person`
lists such pairs (`limit`, `offset`, `total`), most similar first. Nothing is merged
automatically, because two people can look alike.

- A pair is two **unnamed** groups with at least two faces on live assets each, whose average
  fingerprints have a cosine of at least 0.5.
- One of the two may be hidden, so a stray group can be merged into a person who is already
  hidden. Two hidden groups are not listed.
- Groups with faces in the same frame of one asset are two people and are left out.
- **Not the same** (`POST /api/v1/faces/same-person/dismiss` with `clusterId` and
  `otherClusterId`) remembers that they are different people. It stays when either group is
  merged into another, or collected by **Hide**, and goes when the group does. The matcher does
  not use it.

Merging a visible unnamed group with a hidden unnamed one keeps the hidden group, whichever
way round it is asked for.

In the web UI this is the page `/people/same`, linked from the People page as **Same person?
(N)** while there is at least one pair. Each row shows the two groups side by side (cover
face, number of faces, whether it is hidden, and a link to the group) and how similar they
are. **Same person** merges the smaller group into the larger one and **Not the same**
dismisses the pair, both without asking first; the list is then fetched again, since a merge
changes other pairs too. The page shows 50 pairs at a time. It is also the way to join two
groups of someone you don't want to name, as **Merge into…** only offers named people.

Both routes need a person; assistants are refused.

Naming, merging, moving a face into a person, or confirming a proposal also re-checks
existing unnamed faces (excluding hidden clusters) against the affected person, assigning
or proposing matches without waiting for a rescan. Admins can also trigger
`POST /api/v1/faces/rematch` (Settings → Faces → **Re-match faces**) to re-match all
existing unnamed faces against every named, visible person using the current
`faces.autoAssignPercent` threshold.

Both kinds of re-match then apply the clip rule (step 4) to the faces still unnamed, with the
people being re-matched as candidates; these count as `proposed`. So existing faces are covered
without a rescan.

Every re-match keeps to one person per frame: a face that would be assigned to a person who
already has an assigned face in the same frame is proposed instead. The admin's **Re-match faces**
also turns existing automatic assignments that break the rule into proposals (counted in
`proposed`); the re-check after naming, merging, moving or confirming leaves existing
assignments as they are.

A person whose last face you reject or move away is removed, name included. With no
fingerprint left they could never be matched again, and the removal is logged as
`face.forgotten` with the reason "no faces left". A rescan never removes a named person: if
it stops finding their face (a changed file, a stricter `minScorePercent`), they stay on the
people page with 0 faces until you forget them (under "Show hidden" if they are hidden). Either way, when they turn up again they
start as a new unnamed person. Naming that person with the old name joins it to the empty
one.

Renaming a person to a name another person already has merges the two. Putting a face back
into a person you had ruled out ("move", "confirm") clears that earlier rejection.

The people page lists every named person, but an unnamed person only once they have been
seen at least twice (`minAppearances`, default 2), so one-off strangers in the background
don't crowd it. The page says how many people it left out that way
(`belowMinAppearances` on `GET /api/v1/faces/clusters`) and "Show people seen once" lists
them too. Of those, an unnamed person whose only face is less than 5% of the picture height
(a stranger far in the background) stays off the list: the page sends `hideSmall=true`, and
"Include small background faces" lists them as well (`smallSeenOnce` in the response counts
them). They are still stored and matched. "Show hidden" adds the hidden people after all the visible ones
(`includeHidden=true`), and hidden people seen once are counted, and listed, once it is on.
The page shows 100 people at a time (`limit` and `offset`; the response's `total` counts
everyone listed), and keeps the page and the checkboxes in the URL. A face is one appearance per clip, so in a small library most people start out
seen once.

Counts and covers on the people page include live assets only (not archived, trashed or
superseded). Crops of a trashed asset's faces are not served until it is restored.

## Per-asset status

`GET /api/v1/assets/{id}/enrichment` reports the face scan of an asset (`faces`: `done`,
`failed`, `skipped`, `pending`, `notApplicable` for proxies, exports, a RAW covered by its
JPEG and other files the worker leaves out, or `disabled` while face recognition is off). See
[transcription.md](transcription.md#per-asset-status).

## Assistant name suggestions

An assistant with `mcp:review` (admins only, see [mcp.md](mcp.md)) can propose a name for an unnamed face group. In
**Audit queue → Faces**, each suggestion shows the proposed name, the appearance
and any rationale the assistant supplied.

- **Accept** names the group using the same operation as naming it on the People page.
  All appearances in that group are affected. If the name already exists, the groups merge.
- **Dismiss** hides the suggestion and remembers the dismissal for that name and appearance.

A suggestion stops appearing if the group is named or hidden, the face moves to another
group, or the asset leaves the live library. A rescan that replaces the appearance,
forgetting the face, or wiping face data removes its suggestions.

## Privacy

- **Off by default.** Nothing is scanned or stored until `faces.enabled` is on.
- **Fingerprints stay in the database.** They are stored in `face_appearances.embedding` and
  `face_clusters.embedding_sum`, and are never in any API or MCP response. Crops are files on
  the `/data` volume (`<thumbnails.cacheDir>/faces/`), served only to signed-in users.
- **The engine has no authentication.** Sampled frames are sent to `faces.mlUrl`
  unauthenticated, so keep that service on a private network:
  - the shipped compose file puts it on a private network with no published port;
  - do not expose it through a reverse proxy.
- **Forget and wipe.**
  - Forgetting a person deletes their data.
  - `DELETE /api/v1/faces` (admin) wipes all face data: appearances, clusters, rejections,
    "not the same" decisions, scan state, face tags and crops. Turn `faces.enabled` off first, or scanning starts over.
- **Writes need a person.** Assistants (MCP tokens, OAuth sessions) can read names and times
  and queue name suggestions. Naming, merging, hiding, forgetting, confirming, rejecting,
  deciding suggestions, and listing or dismissing probably-same-person pairs require a person. Those decisions are in the activity log
  (`face.*` events).
- **What assistants see.** They don't get face crops or the names of hidden people.
- **Crop cleanup.** A crop is served only while its face exists, and crop files without a
  face are removed when the server starts.
- **Model licence.** The InsightFace models Immich uses (e.g. `buffalo_l`) are published for
  non-commercial research use. That fits a personal library; check the licence before
  commercial use.

## Setup

```sh
docker compose --profile faces up -d     # starts immich-machine-learning (pinned tag)
```

Then set the following in `config.yaml` or Settings → Faces:

```yaml
faces:
  enabled: true
  mlUrl: http://immich-machine-learning:3003
```

- **First start:** the service downloads its models on first use, which takes a few hundred
  MB.
- **Reusing an existing Immich:** `mlUrl` can point at the `immich-machine-learning` service
  an Immich already runs, as long as branchDAM can reach it on a private network.
- **CPU defaults:** a frame takes roughly 0.2–1 s, so a large backlog takes days in the
  background. Settings → Faces shows progress, the review count and how many originals are
  still to scan (`GET /api/v1/faces/status`: `scans`, `backlog`, `review`); videos waiting for a
  rescan after a sampling change count in `backlog`. Whether the ML service is shown as
  reachable is cached for up to 30 seconds; a new `mlUrl` is checked at once.
- **With a GPU:** use a `-cuda`/`-openvino`/`-rocm`/`-armnn` image tag, and raise
  `faces.maxFramesPerClip` and `faces.concurrency`.

## Limits

- **Exports are not scanned**; their people come from Immich.
- **Codecs ffmpeg cannot decode** (e.g. BRAW, R3D) are `SKIPPED` with a reason. Scan their
  proxies' masters, or transcode.
- **Missing tools.** If ffmpeg is not installed, videos fail with that reason and are retried
  (up to 3 times). After installing it later, `POST /api/v1/faces/rescan` starts over. RAW
  stills need exiftool for their embedded preview, HEIC/HEIF stills need ffmpeg 7.1 or newer (and exiftool to
  read their orientation).
- **Faces between sampled frames** can be missed. Lower `faces.frameIntervalSec` for short
  appearances.
- **Rejections and rescans.** A rescan (file changed, admin rescan) replaces an asset's
  appearances. A "not this person" is carried over to the new face that is the same person
  on that asset (similarity ≥ 0.5). So is a face a person assigned (moved to a person, named,
  or a confirmed proposal): the new face that is the same person stays in that cluster,
  `ASSIGNED` by `user`, never auto, a proposal or a new unnamed person. An assigned face no
  new face matches is not kept. A named person is never removed by a rescan.
- **Switching models means starting over.** Fingerprints from two models cannot be compared.
  While face data from another model exists, the worker scans nothing, and Settings → Faces
  says so (`modelMismatch`). To switch: wipe face data (`DELETE /api/v1/faces`), change
  `faces.model`, and name people again.
- **The engine's API is internal to Immich.** branchDAM's client is pinned and tested against
  the image tag in `compose.yaml`; check the contract test before changing that tag.
