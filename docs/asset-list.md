# Asset list

The list has a table and a grid view, see "Asset list views" below.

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

`durationSec`, `displayWidth` and `displayHeight` are also present where known.
Single-asset and graph responses do not carry the fields in the table. Each is
read with one query per page, so the cost does not grow with the page size.

## Grouping

`GET /api/v1/assets` accepts `groupBy` = `day`, `month`, `year`, `place` or
`camera`. The list is then ordered by group first, so a client that loads it
page by page can split it into sections. `GET /api/v1/assets/groups` returns
the summary of those sections.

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

Day, month and year boundaries use the caller's zone, given as
`tzOffsetMin`, its current UTC offset in minutes (-840 to 840, default 0).
The server applies that one offset to every capture time. A trip that crosses
a daylight-saving change therefore uses one offset for all its days, and a
capture near midnight on the other side of the change can land on the
neighbouring day.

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

## Asset list views

The asset list has two views of the same list, a table and a grid. Filters,
sort and selection are shared, and switching views keeps them.

### Which view

- `?view=grid` or `?view=table` names the view, so a shared link or a
  collection opens in the same view.
- Without it, the browser's last choice applies (`localStorage`), then a
  server setting (`assetList.defaultView`, a follow-up), then the table.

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

### Tile size

A row-height slider with minus and plus buttons: 100 to 400 px in steps of
20, default 180. It is stored per browser, not in the URL; a server default
(`assetList.defaultRowHeightPx`) is a follow-up. Large rows can look soft, see
"Thumbnail size".

### Thumbnail size

Thumbnails are 512 px on the long edge by default. For a 3:2 photo on a 2x screen, that is sharp
up to a row height of about 170 px; larger rows look soft. To keep them sharp, raise
`thumbnails.maxEdgePx` (Settings -> Thumbnails, for example to 1024) and restart. Existing
thumbnails are regenerated in the background, at roughly 3-4x the disk space of 512
(see [configuration.md](configuration.md#thumbnail-size)).

### Tiles

- Always: a duration badge on video and audio (`m:ss` or `h:mm:ss`), problem
  markers (`MISSING`, `NEEDS_REVIEW`, metadata conflict) and a companion
  count. The list response carries `hasMetadataConflicts` and
  `companionCount` for this; trashed and archived companions aren't counted.
- On hover or focus: file name, capture time, quality score and the selection
  checkbox. Screens without hover show the checkbox always.
- During a search: a one-line strip with the table's match snippet.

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
- A filter or sort change starts at the top. Browser back from an asset
  restores the scroll position and the loaded pages, and refreshes them the
  same way.

### Selection

The grid uses the table's selection, bulk bar and "select all matching", which
means everything that matches, not only the loaded tiles. A checkbox toggles a
tile; once something is selected, a click on a tile toggles it instead of
opening it.

### Planned

- Sections by day, month, year, place or camera, with a timeline scrubber for
  date sections. Sections follow the sort (see "Grouping" above).
- Keyboard navigation and shift-click ranges.
- A server-wide default view, sections and row height.
- Grouping by person, later. No grouping by collection: a collection is a
  saved filter, so grouping by it would run every filter per asset and repeat
  assets across sections.
