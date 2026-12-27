# Curate, publish and retire

> **Status: implemented**, except what is marked **Not built**: writing a pick or reject back to the
> sidecar (§2.1, #1553).
> Publishing takes effect only once an admin has turned it on; until then uploads are still exported
> automatically (§9).

## 1. The model

- **The archive (Tier 3) is the truth.** Originals, edits and finals live there permanently.
- **Exports (Tier 2) is a view of it.** It holds what Immich should show, and what branchDAM
  published there can be rebuilt from the archive. Files that branchDAM did not put there are left
  alone, unless an admin moves one to the archive (§5.4).
- **The inbox is the way back in.** Edits and renders arrive there, get filed in the archive, and
  are published from the archive.
- **Nothing is published because it was uploaded.** A person or a rule has to say so.
- **Nothing in the archive is trashed by default** without a person choosing it.

```text
phone, card, browser, scan ──► ARCHIVE ──► publish decision ──► EXPORTS ──► Immich
                                 ▲  │
editor / Resolve ──► INBOX ──────┘  └──► review list ──► keep | remove from Immich | trash
```

### Terms

| Term | Meaning |
|---|---|
| **Original** | The root file of a group: a photo, a clip, or a RAW with its camera JPEG. |
| **Edit** | A file derived from exactly one original, filed next to it. |
| **Final** | A render filed under `finals/`, usually cut from many clips. |
| **Group** | An original and its edits. Publishing is decided per group (§3.1). |
| **Published copy** | A file in exports that the reconciler created and recorded. |
| **Unmanaged file** | Any other file in exports, such as a render saved straight there. |

## 2. Signals

### 2.1 Pick and reject

An `asset_fields` field, `pick`, with the values `pick`, `reject` and `none`.

- **Precedence** is the existing one: user > catalog > assistant > embedded.
- **`none`** is a stored user value, so a person can clear a catalog's reject. Deleting the user
  row instead falls back to the next source.
- **Embedded:** `lc:flag` maps directly (`pick`, `reject`; `none` stores no row). Without `lc:flag`,
  `xmp:Rating = -1` means `reject`. The rating field itself keeps the file's value.
- **Catalog:** projected from `catalog_annotations.pick`, like rating and label.
- **Filter:** the asset list's `pick` filter reads the effective field instead of
  `catalog_annotations`. Its parameter and values do not change.
- **Tags:** the projected `pick` and `reject` catalog tags stay, so saved filters keep working.
- **Not built** (#1553): sidecar write-back does not write `pick`. A pick set in branchDAM stays in
  its database.

### 2.2 Where a file came from

Table `node_origins`, one row per node, written when the node is created:

| Column | Values |
|---|---|
| `kind` | `mobile`, `agent`, `browser`, `scan`, `inbox`; NULL when a device's kind is unknown |
| `agent_id` | The device, NULL for `browser` and `scan` |

- Both values come from the authenticated principal, never from the payload.
- The first writer wins. A later scan does not change the origin.
- **Backfill:** nodes in `node_creators` get a row with their device. `kind` comes from
  `device_pairing_kind` (00099): `PHONE` becomes `mobile`, `WORKSTATION` becomes `agent`.
- **Unknown kind:** `device_pairing_kind` has a row only once a device has sent telemetry. Without one,
  `kind` is NULL, both in the backfill and for new uploads: the `device` filter matches the node, the
  `origin` filter does not. The device's first telemetry post fills in its NULL rows.
- Nodes without a `node_creators` row get no origin row and match neither filter. `node_creators`
  stays the authority for ownership checks.
- List and collection filters: `origin` and `device`, both any-of.

### 2.3 Finals

The list and collection filter `final=true`: files recorded as finals (§5.4). It lets a rule publish
finished films without publishing every clip.

## 3. The publish decision

### 3.1 Groups

A group is an original plus every live node reached from it through active, `AUTO_ACCEPTED` or
`CONFIRMED` edges of type `DERIVED_FROM`, `FINAL_EXPORT` or `CAMERA_PAIR`. A re-saved file keeps its
group: the new version also counts the edges of the versions it superseded. A rejection of the same
relationship between the same two files on another version drops a resolver's link and any older
confirmation. These exceptions apply:

- **Published copies** are not members.
- **Finals** are their own group. They link to their clips with `USED_IN` (§5.4).
- **A node with more than one root**, such as a stitched panorama, is its own group.
- **Companions** (`.srt`, `.lrf`, `.xmp`, `.aac`, frame-set frames) are not members and are never published.
- **A video derived from a still** is the motion half of a Live Photo, not an edit. It is published
  and removed with its still.

`NEEDS_REVIEW` edges never join a group: a guess must not replace an original in Immich.

### 3.2 Which signal wins

For each file, the first line that applies decides:

1. **Manual choice on this file:** publish or unpublish.
2. **Unpublish on the original:** hides the whole group.
3. **Reject on this file or on the original, or an open device-delete candidate on this file** (§6.3):
   hidden.
4. **Publish on the original:** the group is published.
5. **A publish rule matches** any member that is not rejected: the group is published.
6. **Otherwise** it is not published.

Two things are applied after that:

- A used clip listed with `hide_and_review` (§8.2) is hidden unless it was published by hand.
- An adopted export (§9) stays published unless a person's unpublish, a reject, a device delete, the
  hiding above or a trash says otherwise.

- **Rejecting or unpublishing an edit** hides only that edit.
- **Rejecting an original** hides the whole group. A manual "publish" on a file still wins.
- **Unpublishing an original** also clears manual "publish" choices on its edits, in the same
  transaction, so line 1 cannot keep one of them visible.

### 3.3 Which files of a published group appear

1. **The latest version of each edit** (§5.3). A hidden latest version hides that edit; it does not
   bring back an older version. Trashing the latest version does.
2. **The original**, if no edit is shown, or if it is **pinned**.
3. **A RAW is never published itself.** In its place: its camera JPEG, else a JPEG made from its
   embedded preview with EXIF date, camera and GPS. A preview whose long edge is below
   `publish.minPreviewEdge` is not published; the group shows "awaiting export".

A preview is rewritten at the same path when its capture date, camera or location is corrected.
Those corrections do not mark the group dirty, so the rewrite can wait for the daily full pass (§3.5).

**Awaiting export:** a file with develop settings or catalog edits but no exported edit publishes
its original and is marked "awaiting export". The mark clears when an edit arrives. An export older
than the latest settings change is marked "outdated". Sources are `catalog_annotations.edited_at`
and `lc:settings` in the XMP sidecar, dated by the sidecar's mtime: any later write to that
sidecar, a rating included, counts as a settings change.

### 3.4 Rules

A rule is a collection with "Publish to Immich" switched on (on the Collections page).

- **Admins only.** Only an admin can switch it on or off, change the filters or hand-picked items of
  a publishing collection, or delete it. All rules write to one shared Immich library.
- **Shared.** Switching it on makes the collection shared, so everyone can see why a file is public.
- **Several rules** add up: a file is published while any rule matches.
- **Refused filters (422):**
  - `smart`: results are capped and fail when the ML service is down, which would unpublish files.
  - `lifecycleState`: only `ACTIVE` files are ever published.
  - `published`: a rule cannot depend on its own result.
- **Videos** are published only when a rule matches them. The web form suggests photos by default.
- **Dry run first.** Every change to a rule is previewed (§7.2) and applied only with that preview's token.
- **Who may edit.** While a collection publishes, any admin who can see it may change it, and its owner
  only if they are an admin.

### 3.5 Re-evaluation

- A write that can change a decision (pick, rating, label, tag, edge review, lifecycle, item, override,
  origin) adds its group to `publish_dirty` in the same transaction.
- The commit wakes the reconciler, which waits for a burst of writes to settle and makes one pass.
- While publishing is off the marks are dropped; the first pass after it is turned on is a full one.
- The reconciler evaluates dirty groups only, by running each rule's list query limited to those node ids.
- A changed rule is evaluated over the whole library once.
- A daily full pass catches signals that do not mark groups dirty, such as faces, places and transcripts.
- If a rule query fails, the group stays dirty and its published files stay as they are.
  `GET /assets/{id}/publish` gives such a file the reason `rule_error` and the state that is published.

## 4. The reconciler

A background worker that makes exports match the decisions. It joins on shutdown like the Immich supervisor.

### 4.1 Paths

- Path: `<immich.exportPath>/yyyy/yyyy-mm-dd/<archive file name>`, from the corrected capture time in
  UTC, as `ingest.namingTemplate` does.
- It is rendered once, at first publish, and stored. A later rename, re-path or date correction in the
  archive does not move it, because Immich ties albums and favourites to the path.
- On a name collision: `_2`, `_3` and so on, checked against stored paths and against disk.
- Unpublishing keeps the stored path reserved. Publishing again reuses it.

### 4.2 Publishing

1. Reserve the path in `published_copies` as `PENDING` (transaction).
2. Hardlink through `storage.Guard`. If that fails because the filesystems differ, make a staged
   copy and log it. No filesystem call runs inside a transaction.
3. Mark it `PUBLISHED`, insert or re-activate the copy's node, and add its `FINAL_EXPORT` edge with
   resolver `immich_export` from the file it copies (transaction).
4. Trigger the Immich library scan, once per batch.

A crash between steps leaves a `PENDING` row, which the next pass completes or cleans up.

### 4.3 Removing

A file is removed only if it has a `published_copies` row **and** what is on disk is still what the
reconciler wrote: the same inode as the source for a hardlink, else the recorded size, mtime and
hash. Otherwise the row becomes `CONFLICT`, the file stays, and the UI shows it.

- The copy's node becomes `ARCHIVED`. It cannot be restored by hand; only the reconciler re-activates it.
- Trashing a source marks its group dirty, and the reconciler removes the copy. `TrashAssetQueueRemovals` no longer
  moves reconciler copies into `.trash/`. Restoring the source publishes it again at the same path.
- Unmanaged exports keep today's trash cascade.

### 4.4 Stale copies

Writing metadata into an archive file replaces the file, so a hardlink in exports keeps the old
bytes. `published_copies.source_hash` detects this and the copy is replaced at the same path.

### 4.5 Replacing an original with an edit

The edit has a new path, so Immich sees a new asset. The reconciler publishes the edit and removes
the original's copy.

Immich ties albums and favourites to its asset id, so they are copied to the edit before the
original's copy is removed. The same applies when a newer version replaces an older edit, and the video
of a Live Photo is removed after its photo.

1. Publish the edit and trigger the library scan.
2. Find the original and the edit in Immich by path (`POST /api/search/metadata`, mapped with
   `immich.libraryPathPrefix`), polling with backoff until the edit is listed.
3. `PUT /api/assets/copy` with `albums`, `favorite` and `sharedLinks`. Repeating these is safe.
   Repeating `stack` deletes the whole stack, so the edit is read before every attempt and `stack` is
   sent only while it has none. `sidecar` is never sent: Immich would write into the exports folder.
4. Remove the original's copy.

Until the copy succeeded, **both stay visible**. `published_copies.handover_note` says what the
original's row waits for, so a restart continues; a failed call, or a wait of about half an hour, is
also in `error`, which the publishing problems list shows. With two edits shown, both get the albums
and favourite, and one of them the stack.

The original is removed at once, with a note that albums were not carried over, only when no Immich
API URL and key are configured, or when Immich has no copy route.
It is also removed at once when the edit goes on the review list before the wait began, as then
there is no published edit to copy to.

**Not carried over:** people, and descriptions and ratings entered in Immich. The key needs the
`asset.read` and `asset.copy` permissions ([integrations](integrations.md) 4). Pin the original to
keep it beside its edits.

## 5. Inbox, edits and finals

### 5.1 The inbox

- **Configuration:** `inbox: true` on one writable storage location of tier `TIER1_LOCAL_SCRATCH`.
  Tier 0 cannot be used: it is virtual and refuses writes. The location is not scanned, watched, swept or pruned.
- **Network share:** mount it over SMB or NFS and export into it. The server polls it, because file
  events are unreliable on network mounts. A file is taken once its size and mtime are unchanged
  across two polls.
- **Agent folder:** the desktop agent watches a local folder and uploads new files into the same
  inbox. It works offline through its queue and never deletes local files.
- **Filing:** copy to a staged file in the archive, hash it, move it into place, commit, then remove
  the inbox file. If anything fails, the inbox file stays.
- **Duplicates:** a file whose hash matches a node's `full_hash` or `ingest_full_hash` is not filed
  again. It is removed from the inbox once the archived copy has been read to prove it, else held.

Each file has an `inbox_items` row:

| State | Meaning |
|---|---|
| `WAITING` | Still being written, or being processed |
| `HELD` | Needs a person: no match, several matches, too many candidates to list, or a video without a manifest |
| `FILED` | In the archive |
| `DISMISSED` | A person said not to file it; the file stays in the inbox |
| `FAILED` | Error, with a reason; retryable |

### 5.2 Edit or final?

| Arrives | Filed as |
|---|---|
| A video with a `<name>.dam.json` manifest | Final |
| A still or video with exactly one match | Edit |
| A still or video with no match | `HELD`; the person picks an original, or for a video "This is a final" |
| A manifest whose video is not there | `HELD` |
| Anything ambiguous | `HELD` |

A manifest that arrives after its render re-evaluates the held video.

### 5.3 Edits

- **Matching:** XMP document ids first, then filename stem plus capture time plus camera model.
  A free suffix after the original's full stem is allowed (`IMG_1_bw` matches `IMG_1`), because
  capture time and camera must match too. Exactly one candidate is needed. branchDAM never guesses.
  A candidate query that fills its page (500 rows) is held too: the originals among those rows are
  listed (`several_matches`), or the reason is `too_many_candidates` when there are none.
- **Why a stem match may auto-accept here:** the stem resolver caps index-suffix matches below
  auto-accept (skill §5, #132), because a stem alone is weak evidence. `edit_inbox` does not lift
  that cap. It is a separate resolver that accepts a stem match only when capture time **and**
  camera model also match, and holds the file if either is missing.
- **One original:** a RAW and its linked camera JPEG (`CAMERA_PAIR`) count as one candidate, the RAW.
  A match on an edit filed earlier stands for that edit's original.
- **Name:** `<original stem>_edit_N<ext>` in the original's folder, with the next free N. The original
  is never modified and nothing is overwritten.
- **Lineage:** an `AUTO_ACCEPTED` `DERIVED_FROM` edge with resolver `edit_inbox`, or `CONFIRMED` when a
  person picked the original. `xmpMM:DerivedFrom` and `xmpMM:OriginalDocumentID` are written into the
  staged copy before hashing. The hash of the file as it arrived is kept in `ingest_full_hash`, so
  sending it again does not create another edit.
- **Versions:** an edit is identified by its original and its inbox filename (case-insensitive).
  Exporting to the same name again files a new version, and the newest is published. A different
  name is a separate edit.

| Exported as | Filed as | In Immich |
|---|---|---|
| `IMG_1.jpg` | `IMG_1_edit_1.jpg` | `_edit_1` |
| `IMG_1.jpg` again | `IMG_1_edit_2.jpg` | `_edit_2`; `_edit_1` stays in the archive |
| `IMG_1_bw.jpg` | `IMG_1_edit_3.jpg` | `_edit_2` and `_edit_3` |

Edits saved straight into the archive over the LAN have no inbox name, so each one is a separate
edit. The opt-in `sweepEdits` sweep finds them ([configuration](configuration.md#edits-saved-straight-into-the-archive)).

### 5.4 Finals

- **Path:** `finals/yyyy/yyyy-mm-dd/<render name>` in the archive, dated by the manifest's
  `film_date`, or without one by the render's file time (UTC). On a name collision: `_2`, `_3` and so
  on. The manifest is filed beside it.
- **`film_date`:** an optional `YYYY-MM-DD` day without a time zone
  ([integrations](integrations.md#film-date-and-versions)). Anything else makes the filing fail like a
  malformed manifest. It sets only the folder: the capture date shown by branchDAM and Immich comes
  from the video file's own metadata, so a tool should write the same day there.
- **`film_id`, `version_label`:** optional strings that say which films are versions of one film. The
  server does not read them yet; they stay in the archived manifest.
- **Links to clips:** each clip in the manifest gets an edge clip → final of a **new relationship
  type, `USED_IN`**, `AUTO_ACCEPTED` at confidence 1.00. A person can add more by hand.
- **Resolve render jobs:** the desktop agent sends the finished jobs of Resolve's render queue with its timeline
  snapshot. When a video in branchDAM has a job's fast hash, size and length, it is recorded as a film where it
  is (it is not moved into `finals/`), and the clips of the rendered range are linked with `USED_IN`, resolver
  `resolve_render`. Only clips whose timeline link is accepted or confirmed are linked; rejecting that link
  removes the unreviewed film link at the next snapshot. A clip exported on its own is shorter than the job and
  is not a film. See [the agent API](agent-api.md#21-resolve-snapshot-post-apiv1agentresolve-snapshot).
- **Film found by name:** a film without a render job, rendered earlier or no longer in Resolve's queue, usually
  has the name of its timeline. When exactly one timeline and one video share a name, the server suggests one
  `USED_IN` edge from the timeline to the video (`NEEDS_REVIEW`, shown in the audit queue). Nothing else happens
  until a person confirms it. The next snapshot then marks the video as a film and links the clips of the
  timeline, once. A rejected suggestion is not made again. The rules are in
  [the agent API](agent-api.md#21-resolve-snapshot-post-apiv1agentresolve-snapshot).
- **Unknown clips:** the final is filed anyway. Unresolved references stay in `node_references` and
  link when the clip arrives. Workstation paths are translated by `pathRewrites`.

**Why a new type:** today a manifest links the clips to the *manifest*, not to the render. Reusing
`DERIVED_FROM` or `FINAL_EXPORT` would fold a film under its first clip as a "version", and
trashing a RAW source could take the film with it. `USED_IN` never stacks, never cascades a trash
and never authorises pruning.

**A film rendered in Resolve** has no manifest unless another tool writes one. Its clips come from the render job
(above), with no script or Resolve Studio. Render into the inbox or the agent's folder: without a manifest the film
is held (unless it matches exactly one original, §5.3) and a person files it with **This is a final**; its clips are
linked at the next snapshot. Without a job, a person adds them by hand as "Used in" links
([integrations](integrations.md#finals-render-into-the-inbox)).

**Renders already in exports** stay untouched until an admin chooses "Move to archive" on the asset
page (`POST /assets/{id}/move-to-archive`), which files one as a final or as an edit of a chosen
original. It works on a live photo or video in a writable exports location that publishing does not
manage, needs `publish.enabled`, and answers 409 otherwise. A RAW file is not a render: it is published
as a JPEG preview, so it cannot be moved.

- **Filing** is that of finals (§5.4) and edits (§5.3): stage, verify, move into place, commit. A
  `.dam.json` beside the render is taken along.
- **Carried over:** tags, descriptions and notes, fields, people, collection membership and origin.
- **Published** by a manual "publish" choice on the archive copy.
- **Removal** is stored in `archive_moves`, so it survives a restart. The reconciler removes the
  exports file only when the new copy is `PUBLISHED`, the archive and published files hold the
  verified bytes, and the old file still has its size, mtime and hash. A changed file is left there.
  A manifest another video shares stays too.

## 6. The review list

### 6.1 Rejected and used are separate

| | Rejected | Used in a final | Deleted on a device |
|---|---|---|---|
| Meaning | Bad shot | Good footage Immich no longer needs | Someone removed it on a phone |
| In Immich | Hidden at once | Still visible | Hidden at once |
| Batch actions | Keep, move to trash | Keep, remove from Immich | Keep, remove from Immich, move to trash |
| Archive file | Trashed after confirmation | **Always kept** | Trashed after confirmation |

- The server refuses "move to trash" for a used-in-final candidate. A single clip can still be
  trashed from its own page.
- **Rejected and used in a final:** "used" wins. The file is flagged and left out of batch trash.
- **RAW+JPEG:** rejecting one half lists that half. The page shows the other half, not selected.

Actions:

- **Keep** closes the candidate. For a device delete, the file returns to Immich if a rule or manual
  choice publishes it. A rejected file stays hidden until its flag is cleared. A kept file is listed
  again only on new evidence: a new reject, another final, or another device delete.
- **Remove from Immich** sets a manual unpublish on that file.
- **Move to trash** runs the trash flow, companions included, and moves archive files (§6.5). The
  camera JPEG of a RAW is such a companion. A file with a companion or export used in a film is refused,
  and nothing is moved.

### 6.2 When a file is listed

- **Rejected:** its effective `pick` becomes `reject`.
- **Used in a final,** when all of these hold:
  - the final is `ACTIVE` in the archive with a server-verified `full_hash`;
  - the clip's `USED_IN` edge is `AUTO_ACCEPTED` or `CONFIRMED`;
  - the clip is published;
  - it is not a still RAW or camera-raw video;
  - it is not picked, rated, pinned or manually published.
- **Deleted on a device:** §6.3.

If the reason goes away (the flag is cleared, the link rejected, the final trashed, the photo
restored), an open candidate is withdrawn.

The pass runs after each publish reconciler pass, so only while publishing is on; while it is off
`GET /retire` returns nothing and every action is refused. A device delete is listed by the event
itself and the pass never withdraws it: while the file is trashed or archived it is not shown,
and it is listed again once the file is back. A delete of an archived file that no version
replaced is only audited.

### 6.3 Device deletes

The default stays **ask**, as decided in #1247. One option is added per device: **hide and review**.

- `EVENT_NODE_DELETED` gains the scope `review`: hide the file from Immich and list it. As with
  `everywhere`, the device need not own the node.
- `EVENT_NODE_RESTORED` from the same device withdraws the open candidate.
- **Older apps** do not know the new option. The handshake gets a new field `deleteAction` with the
  full value, while `deleteDefault` keeps sending only `ignore`, `trash` or `ask`, and sends `ask`
  for a device set to "hide and review". An older app therefore keeps asking.
- A delete without a scope from a device set to "hide and review" is treated as `review`, for nodes that device created.
- The hide covers that file only: an edit of it stays visible, unlike with a reject on an original,
  which hides the whole group (§3.2).
- A `review` received while publishing is off is kept, and takes effect once publishing is on.

### 6.4 Guards no setting can override

1. Nothing is purged directly. The most any action does is trash.
2. Used-in-final never trashes, and never lists RAWs.
3. A picked, rated or pinned file is never trashed automatically.
4. Every guard is re-checked on the writer when the action runs, not only when the file was listed.
   Files that fail are reported one by one; the rest of the batch continues.

### 6.5 What "trash" does to an archive file

Trashing an archive file normally only marks it `TRASHED`: the bytes stay at their path,
retention never deletes them, and no disk space is freed.

"Move to trash" on the review page moves the bytes of archive files into the archive's
`.trash/`. They are deleted after `trash.retentionDays` (30 by default) and can be restored until then.

- Only a batch a person confirmed on the review page does this. Every other archive trash (single
  asset, device, automatic) stays logical.
- On a read-only archive it stays logical too, and the page says that no space is freed.
- No purge deletes a file that is the only verified copy of a file pruned from local scratch. It stays in
  `.trash/` and the server log names it.
- The confirmation states how many files will be deleted, and when.

## 7. API

Browser routes, all under `/api/v1`. The publish and inbox routes and `POST /retire/actions` are for
a signed-in admin: never a device, never an assistant. `GET /retire` is not restricted that way: any
authenticated principal can read it, assistants included. Writes are audited and broadcast over SSE.

### 7.1 Publish state

| Route | Purpose |
|---|---|
| `POST /publish/overrides` | `{ids or filter, action}`; action is `publish`, `unpublish`, `pin`, `unpin` or `clear` |
| `GET /assets/{id}/publish` | State, the deciding reason, matching rules, copies, "awaiting export" |
| `GET /publish/status` | Counts, pending work, conflicts, errors |

The asset list has a `published` filter (`yes`, `no`, `pending`, `conflict`), and its rows carry a publish badge. The filters `editedNotExported` and `editOutdated` find the files
marked "awaiting export" and "outdated" (§3.3).

Any signed-in person can already set fields, so any of them can reject a file and thereby hide it
from Immich. Trashing still needs an admin, unless an admin sets `retire.onReject` to `trash` (§8.2): that setting
deliberately lets every such reject, a paired device's included, trash the file under the §6.4 guards.

### 7.2 Rules and activation (admin)

| Route | Purpose |
|---|---|
| `POST /publish/preview` | Body: exactly one of a rule change `{collectionId, enabled?, query?, add?, remove?}`, `{activate: {photosRule?}}` or `{applyRules: true}`. Returns `{toPublish, toUnpublish, byReason, token}`; an activation preview adds `activation: {rejected, adopted, photosRuleOffered}` |
| `GET /publish/preview/assets` | `?set=published\|removed\|rejected&token=&photosRule=&limit=&offset=`: the files behind one count of an activation preview, as `{assets, total}`. 409 if the library no longer gives that token |
| `PUT /collections/{id}/publish` | `{enabled, token}` |
| `POST /publish/activate` | `{token, photosRule?}`: turns publishing on (§9). 409 if it is on |
| `POST /publish/apply-rules` | `{token}`: applies the rules to adopted exports (§9) |

The token covers the proposed change and the resulting file set. If the library has changed so that the set
differs, applying returns 409 and the person previews again. Editing the filters or items of a
publishing collection needs a token too.

### 7.3 Inbox (admin)

| Route | Purpose |
|---|---|
| `GET /inbox` | Items by state, with match candidates |
| `POST /inbox/{id}/file` | `{as: "edit", originalId}` or `{as: "final"}` |
| `POST /inbox/{id}/dismiss`, `POST /inbox/{id}/retry` | |
| `POST /assets/{id}/move-to-archive` | `{as: "final"}` or `{as: "edit", originalId}`, for unmanaged exports (§5.4) |

### 7.4 Review list

| Route | Purpose |
|---|---|
| `GET /retire` | Candidates, filtered by trigger and state |
| `POST /retire/actions` | `{ids, action, dryRun?}`; action is `keep`, `unpublish` or `trash`. Returns a result per item. A `trash` also returns the number of files, their bytes and `deleteAfter`; with `dryRun` it only reports them |

### 7.5 Agent API

| Change | Detail |
|---|---|
| `POST /agent/inbox` | Streams a file into the inbox. The device comes from the key. Returns the item id and state |
| `GET /agent/inbox` | This device's items, so the agent can show held ones |
| `EVENT_NODE_DELETED` | New scope `review` |
| Handshake | New field `deleteAction`; new flag saying whether an inbox is configured |
| New error code | `INBOX_NOT_CONFIGURED` |

Picks, ratings and edit state already arrive through `POST /agent/catalog-snapshot`. Sending XMP
changes from local edit copies (agent#433) adds an app to that endpoint's allow-list instead of a new route.

## 8. Data model and settings

### 8.1 Tables

Every foreign key is `RESTRICT`. No triggers, no `CASCADE`.

| Table | Key columns |
|---|---|
| `node_origins` | `node_id` PK, `kind`, `agent_id`, `created_at` |
| `publish_overrides` | `node_id` PK, `action` (`PUBLISH`, `UNPUBLISH`, NULL), `pinned`, `user_id`, `updated_at` |
| `published_copies` | `id`, `source_node_id` UNIQUE, `copy_node_id`, `adopted`, `path` UNIQUE, `method` (`LINK`, `COPY`, `PREVIEW`), `source_hash`, `input_hash`, `size_bytes`, `mtime_unix`, `state` (`PENDING`, `PUBLISHED`, `REMOVING`, `REMOVED`, `CONFLICT`, `FAILED`), `error`, retry columns |
| `publish_dirty` | `node_id` PK, `generation`, `created_at` |
| `inbox_items` | `id`, `file_name`, `path`, `origin_kind`, `agent_id`, `size_bytes`, `mtime_ns`, `full_hash`, `state`, `reason`, `candidates_json`, `filed_node_id` |
| `edit_versions` | `node_id` PK, `original_node_id`, `export_name`, `sequence`; UNIQUE (`original_node_id`, `export_name`, `sequence`) |
| `archive_moves` | `id`, `source_node_id`, `archive_node_id`, `path`, size, mtime and hash of the exports file and its manifest, `state` (`PENDING`, `REMOVED`, `KEPT`) |
| `finals` | `node_id` PK, `rendered_at`, `manifest_node_id` |
| `resolve_renders` | `id`, `agent_id`, `scope_id`, `job_id` (unique together), `timeline_id`, `timeline_node_id`, `fast_hash`, `size_bytes`, `rendered_at`, `duration_seconds`, `media_file_paths` |
| `retire_candidates` | `id`, `node_id`, `trigger` (`REJECTED`, `USED_IN_FINAL`, `DEVICE_DELETE`), `evidence_json`, `state` (`OPEN`, `KEPT`, `UNPUBLISHED`, `TRASHED`, `WITHDRAWN`), `resolved_by`, timestamps; one `OPEN` row per node and trigger |

Changed existing tables:

- `saved_searches`: `publish_enabled`; a CHECK requires `shared = 1` with it.
- `asset_fields`: `field` CHECK gains `pick` (table rebuild).
- `media_edges`: `relationship_type` CHECK gains `USED_IN` (table rebuild, recreating its views as 00114 did).
- `device_pairings`: `delete_default` CHECK gains `hide_and_review`.
- `storage_locations`: `inbox`.

When a node is superseded, its override, edit version and final rows are copied to its successor in the
same transaction, as collection items are today.

### 8.2 Settings

| Key | Default | Effect |
|---|---|---|
| `publish.enabled` | `false` | Set only by activation (§9) |
| `publish.minPreviewEdge` | `2000` | Smallest RAW preview worth publishing, in pixels |
| `retire.onReject` | `review` | `ignore` (hide only), `review`, or `trash` |
| `retire.onUsedInFinal` | `review` | `ignore`, `review`, or `hide_and_review` |
| `storageLocations[].inbox` | `false` | Marks the inbox location |
| `immich.autoExport` | `true` | Used only until publishing is turned on; read-only after that (§9) |

`retire.onReject = trash` obeys §6.4, skips files used in a final, and is a logical trash (§6.5). It runs when a file
is first listed: a file listed before, or restored from the trash, stays for review until its flag is cleared. A
manually published file is listed for review too. `hide_and_review` is recorded on the candidate when it is listed, so
a later change of the setting does not show or hide entries already open.
Device deletes are set per device on the Companion pairing page.

## 9. Turning it on

Until activation, `immich.autoExport` exports uploads as before, rules and manual choices are not
applied, and rejects hide and list nothing. The inbox, edits and finals work either way, but nothing
filed from the inbox reaches Immich before activation.

Activation is one admin action (Settings → Connections → Publishing, or
`POST /api/v1/publish/activate`) with a dry run over the whole library. The preview shows what would be
published, unpublished and listed, including the effect of **every reject already in the catalogs**.
These can be many: one real catalog had 484 rejects among 998 images.

- **Automatic export is off, no exports exist:** nothing is published until a rule or a manual choice says so.
- **Automatic export is on:** activation offers a rule "Photos to Immich", owned by the activating
  admin, so new photos keep appearing. New videos no longer do.
- **Existing automatic exports** (edge resolver `immich_export`) are adopted at their current paths as
  published and kept, whatever the rules say, until an admin chooses "Apply rules to existing
  exports", with its own dry run.
- **Every other file in exports** stays unmanaged.

**What adoption keeps.** "Kept, whatever the rules say" covers a file nothing selects and one an
edit would replace. A reject, a manual unpublish or a trash still removes it, and restoring brings
it back. While adopted, the file is not rewritten even if its original was. Only exports of a live
original are adopted: one whose original is already trashed or missing may be the only copy, so it
stays unmanaged. A rewritten original is followed to its latest version, and of two exports of one
file only one is adopted. Activation fails, changing nothing, if an export cannot be read or none
of them is on disk.

**What is verified.** An export is adopted as a copy only if it is a hardlink of its original or
holds the original's bytes (now, or as they arrived). Otherwise its row is a `CONFLICT`, and the
file is never removed or overwritten.

**Never both writers.** Activation waits for uploads that are exporting, holds new ones, and
commits the setting, the adopted rows and the photos rule in one transaction. It writes no file.

## 10. History

The design was approved in #871 and built in the sub-issues of epic #870, in migrations `00120` to
`00141`: the pick field and node origins first, then publishing, the inbox, edits and finals, and last
the review list and the `review` delete scope. #1553 is still open (see the status line).

## 11. Out of scope

- Reading changes back from Immich (#891).
- Rendering RAW files.
- Releasing local Mac or phone copies. It never touches exports or the archive (agent#434).
- More than one Immich library.
