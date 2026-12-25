# Asset list

The list has a table and a grid view, see "Asset list views" below.

## Filtering by when assets were added

`GET /api/v1/assets` (and bulk, groups, stacks, map points, MCP `search_assets`,
and saved collections) accept `addedFrom` and `addedTo` as RFC 3339 instants
bounding `media_nodes.created_at` (`indexedAtUnix`) as a half-open range
`[addedFrom, addedTo)`.

`GET /api/v1/assets/latest-ingest` returns `{from, to, count}` for the newest
ingest burst: starting at the newest `created_at` among live nodes that are not
folded companions (`companion_nodes`), it walks back while the gap to the next
older node is at most 30 minutes (`latestIngestMaxGap`). When no assets exist,
it returns `{count: 0}` rather than an error. The **Latest ingest** button in
the asset list's filter bar applies that window as `addedFrom` / `addedTo`.

## Filtering by where a file came from

`origin` keeps assets whose file came from a kind of source: `mobile`, `agent`
(the desktop agent), `browser`, `scan` or `inbox`. `device` keeps assets a
paired device created, by agent id. Repeat either for any-of; both together
must match. Saved collections store them like any other filter. In the web app
they are under **+ Filter** as Origin and Device, with each device shown by its
pairing label. `GET /api/v1/assets/facets` returns the `origin` and `device`
counts. See [`schema.md`](schema.md) "Node origins".

## Finals

`final=true` keeps finished films (the `finals` table, [`schema.md`](schema.md) "Finals and `USED_IN`"). Saved
collections store it like any other filter, so a publishing collection with it publishes films without their clips.

## Filtering by publish state

`published` keeps assets by whether they are in Immich: `yes`, `no`, `pending`
(a copy still being written or removed, or a manual choice not evaluated yet)
or `conflict`. Repeat it for any-of. Rows carry `publishState` unless the
state is `no`. Saved filters and ordinary collections can use it; a publishing
collection refuses it, since a rule cannot depend on its own result. In the web
app it is under **+ Filter** as Publish state. See
[`curation.md`](curation.md) 7.

## Fields per asset

Besides the asset's own record, each entry of `GET /api/v1/assets` (and of
`GET /api/v1/collections/{id}/assets`, which shares the response) carries:

| Field | Value |
|---|---|
| `durationSeconds` | ffprobe's duration of a video or audio file; `null` for a still or when unknown |
| `rating`, `label` | the effective values (a person's, else an assistant's, else the file's own), as strings, as `GET /api/v1/assets/{id}/fields` returns them; omitted when no source has one |
| `tags` | the asset's tag names, sorted |
| `place` | `city, country` of the asset's location; empty when it has none |
| `width`, `height` | the size as shown (orientation and rotation applied), same as `displayWidth` and `displayHeight`; omitted when unknown |
| `fps` | a video's frame rate; omitted when unknown |
| `lensModel` | the lens's name; omitted when unknown |
| `previewNodeId` | the live (`ACTIVE`/`HIDDEN`) video child over a `CONFIRMED` or `AUTO_ACCEPTED` `PROXY_OF` edge, such as a DJI `.LRF`; the lowest id of several. A preview plays it instead of the original. Omitted when there is none |

`durationSec`, `displayWidth` and `displayHeight` are also present where known.
Single-asset and graph responses do not carry the fields in the table. Each is
read with one query per page, so the cost does not grow with the page size.

Every asset response, single-asset and graph ones included, carries
`previewClip`: `true` when the server has a preview clip for the video
([configuration](configuration.md#preview-clips)) and the asset is not
`ARCHIVED`. It is omitted otherwise.

## Frame sets

A timelapse or panorama set's first frame also carries
`frameSet: {kind, frameCount, foldedCount}`, here, on `GET /api/v1/assets/{id}`,
and on nodes of `GET /api/v1/assets/{id}/lineage` (which omits `FRAME_OF`
children from a set's first frame; querying a frame still includes its own
`FRAME_OF` edge to its parent (the first frame, or the intermediate frame of a
chain the resolver keeps), and `GET /api/v1/assets/{id}/graph` follows the same
rule).
`frameCount` is the first frame plus the frames that trashing it (or, once
trashed, restoring it) moves with it, so frames under an unreviewed `FRAME_OF`
edge, missing frames and frames trashed on their own are not counted. Nor is a
frame that another live parent still holds: the set is decided in the order the
trash walks it, so a parent trashed earlier in that walk no longer holds one.
`foldedCount` is the frames that `companionCount` includes, whether or not the
trash would move them; the grid subtracts it to count the other companions.

`GET /api/v1/assets/{id}/frames?limit&offset` lists those frames, the first
frame included, in frame-number order with RAW before its JPG: `id`,
`fileName`, `thumbnailUrl`, `capturedAtUnix` and the `total`. It answers 404
for any other asset.

## Sorting

The Sort menu and the table headers share the current order in the URL. Click
File name or Camera to sort A–Z, Captured or Indexed to show the newest first, or
Size to show the largest first. Click again to reverse the order. The File name
column displays the full path and sorts by its file name. The Camera column
displays and sorts by camera model, leaving assets with no model at the end.
The optional Quality column sorts best first in one direction. Indexed shows
`indexedAtUnix`, the time the asset record was created.

`GET /api/v1/assets` and `GET /api/v1/collections/{id}/assets` accept these
`sort` values:

| Values | Order |
|---|---|
| `newest` | newest record ID first |
| `relevance` | semantic search relevance |
| `name_asc`, `name_desc` | file name, case-insensitive |
| `created_asc`, `created_desc` | index time |
| `captured_asc`, `captured_desc` | corrected capture time, missing values last |
| `size_asc`, `size_desc` | file size in bytes, newest record ID first for equal sizes |
| `camera_asc`, `camera_desc` | camera model, case-insensitive, empty and missing models last, newest record ID first for ties |
| `quality` | quality score, best first, unscored assets last |

## Grouping

`GET /api/v1/assets` accepts `groupBy` = `day`, `month`, `year`, `place` or
`camera`. The list is then ordered by group first, so a client that loads it
page by page can split it into sections. `GET /api/v1/assets/groups` returns
the summary of those sections. `GET /api/v1/assets/groups` also takes
`groupBy=person`, which the list does not: see "Person groups".

### List order

| `groupBy` | Groups | Within a group |
|---|---|---|
| `day`, `month`, `year` | by capture time, newest first; oldest first with `sort=captured_asc` | the same order |
| `place` | by country, then city, ascending | newest capture first |
| `camera` | by camera name (make and model), ascending | newest capture first |

- The group without a value (no capture time, no location, no camera) is
  always last.
- Every other `sort`, and the relevance order a `q=` search has by default,
  is replaced by the order above.
- `groupBy` with `smart=` or `sort=relevance` is a 422: a relevance order
  cannot be grouped.
- A location with neither a country code nor a city counts as no location. A
  `place` group is one country and city, so two cities of the same name in
  different regions of one country share a group.
- The capture time is the corrected one (`captured_at_corrected_unix`). A
  value outside the years 1 to 9999 (a device that sent milliseconds, say)
  counts as no capture time for the date groups.
- Without `groupBy` the order is unchanged.

### Time zone

Day, month and year boundaries follow the place of each shot: an asset with a
recorded local capture offset (`captureUtcOffsetMin`, see
[schema.md](schema.md#local-capture-offset)) is bucketed by it, so footage shot
at sunrise in UTC+7 lands on that day for a viewer anywhere. An asset without
one uses the caller's zone, given as `tzOffsetMin`, its current UTC offset in
minutes (-840 to 840, default 0), applied as one offset to all such assets. A
trip that crosses a daylight-saving change therefore uses one offset for all
its offset-less days. With `groupBy` the list orders by the group first, then
newest or oldest first within it, so a group is a contiguous run.

### `GET /api/v1/assets/groups`

Takes the list's filter parameters (including `collection`), a required
`groupBy`, and `tzOffsetMin`. `limit` and `offset` are ignored.

```json
{
  "groups": [
    { "key": "2026-08-16", "label": "2026-08-16", "count": 12, "offset": 0, "place": "Lisbon, Portugal" },
    { "key": "none", "label": "none", "count": 3, "offset": 12 }
  ]
}
```

- Groups come in list order.
- `key` is `2026-08-16`, `2026-08`, `2026`, `PT/Lisbon`, the camera name, or
  `none`. Keys are unique: if one country code and city is stored under two
  spellings (old and new geocoder names, say), each is its own group and the
  later ones are numbered, `PT/Lisbon~2`.
- `label` is for display: `city, country` for a place, otherwise the key (the
  browser formats dates).
- `offset` is the position of the group's first asset in the list with the same
  filters and `groupBy`, so a client can fetch a group with `?offset=`.
- `place` is only on day groups: the most common `city, country` among the
  day's assets, omitted when none has a location.
- At most 5000 groups are returned; `truncated: true` says there are more.

### Person groups

`groupBy=person` on `GET /api/v1/assets/groups` (a 422 on the list itself)
returns one group per named person, from the faces tables (`docs/people.md`),
who appears in at least one matching asset. A hidden person counts as nobody.

```json
{
  "groups": [
    { "key": "7", "label": "Anna", "count": 2 },
    { "key": "9", "label": "Ben", "count": 1 },
    { "key": "none", "label": "none", "count": 1 }
  ],
  "total": 3
}
```

- Groups are ordered by `count` descending, then name. `key` is the person's
  id and `label` the name. The last group, `none`, holds the assets without a
  named person, and is left out when there are none. An unnamed face cluster
  is not a group, and its assets are in `none` unless they show a named person.
- An asset shows several people, so it is in several groups: the counts add up
  to more than the list, and `total` is the number of distinct assets. A
  group has no `offset`, because no position in one ordered list describes it.
- Load a group with the list's filters plus `personId` (the group's `key`):
  `GET /api/v1/assets?…&personId=7&offset=…`. `personId=none` is the `none`
  group, and an id that no longer names a person matches nothing. `personId`
  replaces `person`. Face-cluster names are unique (naming a cluster with a
  taken name merges the two), so the id is a stable alias for the name filter.
  Collections and bulk filters don't store it. A group request with `smart` or
  `sort=relevance` is refused with 422, like every other `groupBy`.

## Asset list views

The asset list (`/assets` and `/`) and the map (`/map`) use the full width of the
main pane; every other page in the app shell (including asset detail, Ingest Jobs,
and Storage Health) is capped at 1536 px (`max-w-screen-2xl`) and centred.

The asset list has two views of the same list, a table and a grid. Filters,
sort and selection are shared, and switching views keeps them.

### Remembered filters

- The list remembers its current query string (filters, `page`, `sort`,
  `view`, `sections`, `stack`, `collection`) per tab in `sessionStorage`, except while
  editing a collection (`?edit=1`).
- The sidebar **Assets** link and the detail page's **Back to assets** link
  return to that remembered query; clicking **Assets** while already on the
  list keeps the current filters.
- An explicit link with its own query (such as `/assets?person=…` or a
  collection) opens as linked without merging, and becomes the remembered
  query.
- **Clear filters** clears the remembered filters (`sort`, `view`,
  `sections` and `stack` stay), and signing out clears the remembered query entirely.

### Compact sticky filter toolbar

Once the filter card scrolls out of view, a one-line sticky toolbar pins to the
top of the list. It holds the search field (bound to the same state), up to two
active-filter chips with overflow shown as `+N`, a **Filters** button that
opens the More filters panel as a dropdown under the bar, and the sort and view
controls. The dropdown also lists every active filter with its remove button
(and **Clear all** when more than one is active), so filters hidden behind `+N`
or on narrow screens can still be cleared. Below 640 px wide, only the search
field and the **Filters** button are shown. When assets are selected, the bulk
selection bar sits in the same sticky container directly below the toolbar.

The bar's metadata actions call `POST /api/v1/assets/bulk` with a list of
`nodeIds` or a `filter` ("select all matching"). The `operations` object takes
`addTags`, `removeTags`, `rating`, `label`, `title`, `caption`, `creator`,
`copyright`, `location` and `inheritMetadata`. A text field set to an empty
string clears the user's value. **Edit text fields** opens one dialog for title,
caption, creator and copyright: a field is sent only when you type in it or tick
its **Clear** box, and the dialog names the changed fields and the asset count
before you confirm. Creator and copyright reach the XMP sidecar like a
single-asset edit.

### Version stacks

The table and the grid show one row or tile per original: its versions are
folded into it ([schema.md](schema.md) "Version stacks"). A "+N versions" button in the
table, or a stack-icon "+N" badge in the grid tile's bottom-right badge row,
expands them as indented rows below, or as tinted tiles right after the
original in the grid (the **V** key does the same on the focused tile). The
"Stack versions" checkbox turns this off and writes `stack=false` to the URL.
The trash view always lists every asset.
"Select all on this page" covers the rows, not the versions under them, while
"Select all N matching" covers every matching asset, folded or not.

### Which view

- `?view=grid` or `?view=table` names the view, so a shared link or a
  collection opens in the same view.
- Without it, the browser's last choice applies (`localStorage`), then the
  server setting `assetList.defaultView` (default: the table).

### Server defaults

Settings -> Asset list, or `config.yaml`'s
[`assetList`](configuration.md#assetlist). Each value is used only where
nothing more specific is set:

| What | Order of precedence |
|---|---|
| View | `?view=`, the browser's last choice, `assetList.defaultView` |
| Sections | `?sections=`, `assetList.defaultSections` |
| Row height | the browser's stored value, `assetList.defaultRowHeightPx` |

Changing a setting doesn't override a browser's stored choice. Sections are
not stored per browser, so a new default applies to every link without
`?sections=`. A page that needs a default loads its list once the server's
configuration has arrived.

### Grid layout

- Justified rows at each asset's real aspect ratio
  (`web/src/lib/justifiedLayout.ts`). Every row fills the width, its height
  scaled to fit, within about 25 % of the target. Only the last row is
  left-aligned at the target height (with sections, the last row of each
  section).
  A row is never taller than 1.25 times the target: where the next asset is
  too wide to join it, the row is capped and its tiles are cropped to fill
  the width. A row holding very wide assets can still come out shorter
  than that; it is not capped from below.
- Aspect ratios are clamped to 1:3 to 3:1; a wider panorama is cropped.
  An asset without a known size is laid out as 3:2.
- Below 640 px wide: a fixed 3-column square grid.
- The layout uses `displayWidth` and `displayHeight` from the list response,
  so it doesn't move when thumbnails load.
- Expanded placement (see "Expanded tile"): the
  expanded tile takes a band two target rows tall in place of its row, and the
  rows above don't move. It keeps its aspect ratio and starts where it was
  (when another tile was expanded, where the clicked tile was on screen, and
  the band keeps the middle of that tile over it), moved left to fit, or sideways by up to the target height where that fits the
  tiles before it better. Loading another page doesn't move it once its old row
  is full, except once when it completes its band (below). The tiles beside it keep reading order: the ones before it to its left in
  the top half, then top right, bottom left and bottom right, cropped by up to
  about a third (or down to a 1:2 shape in a narrow space) so that each space
  is filled edge to edge while assets remain. A space narrower than half the
  target height is closed by widening the expanded tile over it. Those before
  it that don't fit on its left flow on in the same order, so they can end up to
  its right or below it. Where no count of tiles fills a space within that limit
  (a thin tile followed by a panorama) and items follow the band, the grid
  prefers density: the expanded tile first moves sideways by up to one target
  height (never right of the left edge when nothing comes before it in the
  band), then grows by up to 15 % of its natural width (cropped with
  `object-cover`), then the tiles of that space are stretched up to twice their
  width or squeezed, the wider ones the most and none narrower than half the
  row height. A strip stays in about one band in a thousand, under half a row
  height once two rows follow the band; with only one row after it, a wider
  strip can stay until the next page loads. After the last loaded asset the
  band never moves or widens the tile. So an open
  preview within a row or so of the last loaded asset can shift sideways or
  grow once, by up to a few hundred pixels, when the next page arrives. A tile too wide to leave that
  much takes the full width. On the square grid it takes 2 x 2 cells from its own
  column (the last two in the last column). Up and down arrows go to the
  nearest tile in the next row or half of the band.

### Tile size

Only in the grid view: a row-height slider with minus and plus buttons, 100 to 400 px in steps of
20. It is stored per browser, not in the URL; until a browser stores one, the
server setting `assetList.defaultRowHeightPx` applies (default 180). Large rows can look soft, see
"Thumbnail size".

### Thumbnail size

Thumbnails are 512 px on the long edge by default. For a 3:2 photo on a 2x screen, that is sharp
up to a row height of about 170 px; larger rows look soft. To keep them sharp, raise
`thumbnails.maxEdgePx` (Settings -> Processing & performance, for example to 1024) and restart. Existing
thumbnails are regenerated in the background, at roughly 3-4x the disk space of 512
(see [configuration.md](configuration.md#thumbnail-size)).

### Tiles

- Always: a duration badge on video and audio (`m:ss` or `h:mm:ss`), problem
  markers (`MISSING`, `NEEDS_REVIEW`, metadata conflict) and a companion
  count. The list response carries `hasMetadataConflicts` and
  `companionCount` for this; trashed and archived companions aren't counted.
- On hover or focus: file name, capture time, quality score and the selection
  checkbox, plus the preview button (see "Expanded tile"). Screens without hover show
  the checkbox and the button always.
- During a search: a one-line strip with the table's match snippet.

### Expanded tile

In the grid, a preview is the tile itself, grown two rows tall ("Grid layout"
says where the other tiles go). The grid stays unbroken and nothing plays in a
tile until it is expanded. The table uses the popover instead, see "Peek".

**Opening.**

- A plain click (or tap) on a tile when nothing is selected. Clicking another
  tile moves the expansion to it, opening it where that tile was on screen;
  clicking the same tile closes it.
  Double-clicking a tile, pressing `Enter` on a focused tile, or following
  "Open details" opens the asset page; Ctrl/Cmd-click and middle-click open it
  in a new tab. Hovering opens nothing.
- The button on the tile: ▶ on videos and frame sets, ⓘ on everything else.
- `P` on a focused tile.

**Content.** The media at the tile's size: a video plays muted and looping, and
a frame set flips through its frames (the same sources, start time and frames
as "Peek" describes), anything else shows its thumbnail. A strip along the
bottom has the file name, capture time, camera, an "Open details" link and a
close button. With reduced motion a frame set shows previous and next buttons
instead of flipping. Stepping by hand stops the flipping.

**Keys** while the expanded tile, or a control on it, has the focus:

| Key | Action |
|---|---|
| Left, Right | Expand the previous or next asset in reading order and focus it |
| `,`, `.` | Previous or next frame of a frame set |
| Escape, P | Close; the tile keeps the focus. A second Escape clears a selection |

**Scrolling.** Opening a tile, also with Left and Right, scrolls only as far as
needed: down until the whole tile shows, with 8 px to spare, or up until it
clears the sticky filter toolbar, bulk bar and section header. A tile taller
than the space below them is lined up just under them. The scroll is smooth,
and instant with reduced motion. Switching from another open tile, by click
or Left and Right, first scrolls so the new tile's top is where the clicked
tile's top was, then by the above if it still doesn't fit. Closing never
scrolls.

**Moving.** Tiles whose place changes slide there in 200 ms, except with
reduced motion.

**Closing.** Besides the above and the close button: selecting a tile, and any
filter, sort or sections change. Loading more keeps the tile expanded. The
expanded tile is not saved, so coming back from an asset page restores the
scroll position with nothing expanded. It stays the same `gridcell`, with
`aria-expanded="true"`.

### Peek

One popover, the same at every row height, plays an asset's preview and shows
its key details in the table.

**Opening.**

- A plain click (or tap) on a table thumbnail. Clicking another thumbnail moves
  the peek to it; clicking the same one closes it.
- The button on the thumbnail: ▶ on videos and frame sets, ⓘ on everything
  else.
- `P` with the focus in a table row, outside its text fields. Focus alone never
  opens it.

**Closing.** An open peek takes the focus and closes on Escape, a click
outside, `P` or the trigger or button again, and gives the focus back. Every
peek closes on scroll and on a change of the list's URL. Only one is open at a
time.

**Size and place.** The media area is 540 px tall and follows the asset's
aspect ratio (3:2 when unknown) up to 960 px wide; the whole peek fits 90 % of
the viewport's width and 70 % of its height. It sits right of, left of, below
or above its trigger, whichever holds it, else over the middle of the list, and
doesn't move while open.

**Media.** A video plays muted and looping from the proxy (`previewNodeId`),
else the server's preview clip (`previewClip`, see
[configuration](configuration.md#preview-clips)), else the original if the
browser can play its format, else the thumbnail is shown. A proxy or original
starts at the smart-search or transcript match, else 10 % in; a preview clip
plays from its start.
Nothing is requested from `/stream` before the peek opens, and closing it
cancels the download. Images and other types show the thumbnail: with the
default 512 px thumbnails photos are slightly soft in the peek (more so on 2x
screens); `thumbnails.maxEdgePx: 1024` keeps them sharp.

**Frame sets.** A timelapse or panorama set's first frame flips through the
set's thumbnails, looping: a timelapse at 10 frames per second, a panorama,
whose frames are overlapping views, at 4. Of more than 60 frames it uses 60
evenly spaced ones, with the first and the last. The first frame shows with a
progress ring until all of them have loaded, then flipping starts; a thumbnail
that fails to load is left out. Closing the peek stops it and releases the
images. With reduced motion nothing flips by itself: previous and next buttons,
and ← / → while the peek has the focus, step through the same frames.

**Details.** Up to three lines: file name, capture time and place; camera and
lens, size, duration, frame rate and file size; rating, label, quality,
people, tags (five, then "+N"), lineage state (linked, needs review, missing),
companion count and an "Open details" link. Missing fields are left out. A frame set's
second line starts with "Timelapse · 240 frames" or "Panorama · 12 frames" and
the time from the first to the last frame's capture ("spanning 20:00"), and its
companion count leaves the frames out.

### Paging and scrolling

- The grid scrolls endlessly, loading 100 assets at a time. The table keeps
  its pages.
- Only the rows near the viewport are mounted.
- A live update (or any other refresh of the list) requests only the first
  page and the pages holding mounted rows, so its cost doesn't grow with how
  far the grid has been scrolled. The other loaded pages are marked stale and
  requested when their rows are mounted, at most five until the next refresh
  or scroll: after many assets were added, each request can bring the next
  stale page into view. A change event doesn't cancel a
  refresh already running; one more follows it.
- Until its stale pages are requested again, the grid can lag behind after
  assets were added or removed: the loaded total and the positions of
  off-screen rows catch up as they are scrolled to. An asset on two pages is
  shown once.
- A filter, sort or sections change starts at the top. Browser back from an asset
  restores the scroll position and the loaded pages, and refreshes them the
  same way.
- **Back to list** from an asset opened in the list returns the grid to that
  asset's tile. The link carries the asset's id and its position in the list in
  router state, not in the URL. The flat grid loads pages until the one holding
  the position is there, and the sectioned grid requests the chunk holding it;
  the tile is then scrolled to just below the sticky toolbar (and the section
  header). The tile is found by id, and the position only says what to load: if
  the asset left the list (a rating moved it out of a filter, say), the grid
  scrolls to its old position, limited to the end of the list, with no error.
  It happens once per navigation: the user scrolling, or a wheel, touch, key or
  pointer press, before the tile has loaded cancels it, and a refresh or
  Back/Forward to the entry uses the saved position instead. The table still
  opens on the page holding the asset.
  Only the loaded pages (or chunks) are searched for the id: if new assets
  arrived while the asset was open and pushed it past the page it was on, the
  grid goes to the old position instead of loading further.

### Sections

A "Sections" control in the grid offers Day, Month, Year, Place, Camera, Person
and None, kept in the URL as `?sections=`. Without it, the server setting
`assetList.defaultSections` applies (default Day). The table has no sections.

- **Relevance order** has no sections: during a "Describe it" search, with the
  relevance sort, and during a `q=` search until a capture order is picked in
  the Sort select (relevance is that search's default order). The control is
  then disabled.
- **Sort:** with date sections it offers only "Captured (newest)" and
  "Captured (oldest)"; with Place or Camera it is disabled. The `?sort=` of the
  table is not rewritten by sectioning the grid.
- **Headers** stick below the bulk bar while their section scrolls. A day shows
  its date, top place and count, formatted in the browser's locale; the group
  without a value is "No date", "No location" or "Unknown camera".
- **Select / Deselect** on a header reads the section's assets from the grouped
  list (500 per request), loaded or not, and adds or removes the ids of those
  that can be selected. The groups are read before and after, so a section that
  moved meanwhile is read again. It is disabled while "select all matching" is
  on. A selection above the bulk edit or purge request limit is sent in several
  requests.
- **Loading:** `/assets/groups` comes first and every section is placed at
  once; an asset not loaded yet takes the average shape of the first ones
  loaded. Assets are requested 100 at a time for the rows near the viewport,
  starting at a section's offset; one request also fills the small sections it
  covers. The scroll position is corrected when heights above it change.
- **Live updates** refetch the groups and only the requests holding mounted
  rows; the others are refetched when their rows are mounted again.
- **Timeline scrubber:** date sections have a rail on the right at widths of
  1024 px and up. Years, and the largest months where there is room, are placed
  by the count of assets before them. Click or drag to jump; it is a slider,
  with Up/Left and Down/Right stepping one section and Home/End jumping to the
  ends.
- Past 5000 sections the grid shows the first 5000 and says so.
- **Person:** one section per named person and a last one, "No named person".
  The option is offered when face recognition is on or any person exists, and a
  link with `?sections=person` keeps it. An asset showing two people is in both
  sections. Selection is by id, so selecting one copy shows both selected, and
  a header's Select adds that person's assets. Each section loads by
  `personId` (see "Person groups") from its own start, and the sections are
  numbered one after another for placement, so no request spans two of them.
  The sort is fixed at newest capture first, there is no scrubber, and an
  asset's page has no previous and next within the sections, as it is in several.

### Grouping by collection

The grid is not split by collection, and it is not planned. A collection is a
saved filter plus hand-picked assets, so sections by collection would run every
collection's filter per asset and repeat assets across sections. Open a
collection instead (`?collection=`), which lists it in either view.

### Selection

The grid uses the table's selection, bulk bar and "select all matching", which
means everything that matches, not only the loaded tiles. A checkbox toggles a
tile; once something is selected, a click on a tile toggles it instead of
opening it.

A shift-click on a tile or its checkbox selects the range from the anchor to
that tile in list order in both the flat and sectioned grids, crossing
section boundaries. The anchor is the last tile that was clicked or toggled.
A range from the same anchor replaces the previous range and leaves the rest
of the selection alone. Assets that can't be selected are skipped, and
nothing changes while "select all matching" is on.

### Keyboard

The grid is one tab stop: Tab enters the last focused tile, or the first. The
focused tile has a focus ring and shows the same details as on hover. Section
Select and Deselect buttons have their own tab stops before the tile grid.

| Key | Action |
|---|---|
| Left, Right | Previous or next tile in list order, across rows and sections |
| Up, Down | The tile in the row above or below whose horizontal centre is nearest, across sections |
| Home, End | First or last loaded tile |
| PageUp, PageDown | One screen up or down |
| Space | Select or deselect the focused tile |
| Enter | Open the asset; toggle it when something is already selected |
| Shift + a key that moves | Extend the selection from the anchor |
| Ctrl+A, Cmd+A | Select all matching |
| P | Expand the focused tile, or close it |
| Escape | Close the expanded tile; else clear the selection |

The keys of an expanded tile are listed under "Expanded tile".

Moving the focus scrolls the tile into view. If the destination is unloaded
in the sectioned grid, the current tile keeps focus until the destination
loads. End focuses the last loaded tile and requests more at the end.

Shift with a navigation key also selects across section boundaries in list
order. A range that includes unloaded tiles selects only loaded
assets and shows the note “Only loaded assets are selected.” in the bulk bar.
Where "select all matching" isn't offered (the trash, a collection with
hand-picked assets), Ctrl/Cmd+A selects the loaded assets, with the same note
while there are more.

### Screen readers

The grid has `role="grid"` with one `row` per justified row, not a `listbox`:
a tile holds a link and a checkbox, which an `option` may not contain. The
roving `tabindex` is on the cell; the link and checkbox are out of the tab
order; an expanded tile's "Open details" link and close button are in it. A cell's accessible name is the file name, capture time and selection
state; its description adds what the name leaves out (quality score, problem
markers, frame set badge, companion count, duration and match text). The
focused tile's row stays mounted however far the grid is scrolled, so the
focus survives. In a sectioned grid, the tile rows are grouped by section.
The section headings and selection buttons sit outside the grid.

### Planned

- Grouping by person, later. No grouping by collection: a collection is a
  saved filter, so grouping by it would run every filter per asset and repeat
  assets across sections.
