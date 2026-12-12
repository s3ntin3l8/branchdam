# Asset list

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

### Thumbnail size

Thumbnails are 512 px on the long edge by default. For a 3:2 photo on a 2x screen, that is sharp
up to a row height of about 170 px; larger rows look soft. To keep them sharp, raise
`thumbnails.maxEdgePx` (Settings -> Thumbnails, for example to 1024) and restart. Existing
thumbnails are regenerated in the background, at roughly 3-4x the disk space of 512
(see [configuration.md](configuration.md#thumbnail-size)).
