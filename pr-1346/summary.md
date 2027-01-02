## Visual check

386 shots (103 scenes) compared: **33 changed** in 12 scene(s), 0 new, 0 removed, 353 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-detail-trash-dialog` | changed 4 of 4 | desktop: 9446–9637 px, area 1158×502 at 248,398 (44.9% of the shot), in `div.space-y-6`<br>phone: size 390×1165 → 390×1229, 28099–28311 px, area 390×641 at 0,588 (52.2% of the shot), in `section.space-y-4` |
| `asset-detail` | changed 4 of 4 | desktop: 17808–28484 px, area 1168×502 at 248,398 (45.2% of the shot), in `div.space-y-6`<br>phone: size 390×1165 → 390×1229, 28974–28991 px, area 390×641 at 0,588 (52.2% of the shot), in `section.space-y-4` |
| `asset-duplicate-copies` | changed 4 of 4 | desktop: size 1440×900 → 1440×925, 49196–51736 px, area 1440×417 at 0,508 (45.1% of the shot), in `section.space-y-4`<br>phone: size 390×1275 → 390×1339, 27517–27519 px, area 390×641 at 0,698 (47.9% of the shot), in `section.space-y-4` |
| `asset-quality` | changed 2 of 4 | desktop: 1554–1733 px, area 957×52 at 287,605 (3.8% of the shot), in `div.grid in region "More filters"` |
| `assets-edited-not-exported` | changed 4 of 4 | desktop: 64281–174946 px, area 1168×866 at 248,34 (78% of the shot), in `div.grid in region "More filters"`<br>phone: 20123–35691 px, area 342×757 at 24,87 (78.7% of the shot), in `div.flex` |
| `assets-trash-empty-dialog` | changed 2 of 4 | desktop: 1121–1168 px, area 957×52 at 287,563 (3.8% of the shot), in `div.grid in region "More filters"` |
| `assets-trash` | changed 2 of 4 | desktop: 1554–1733 px, area 957×52 at 287,563 (3.8% of the shot), in `div.grid in region "More filters"` |
| `assets-undescribed` | changed 2 of 4 | desktop: 1762–1947 px, area 979×53 at 265,604 (4% of the shot), in `div.grid in region "More filters"` |
| `assets-video-filters` | changed 2 of 4 | desktop: 1554–1733 px, area 957×52 at 287,625 (3.8% of the shot), in `div.grid in region "More filters"` |
| `assets-with-metadata-conflicts` | changed 2 of 4 | desktop: 1554–1733 px, area 957×52 at 287,605 (3.8% of the shot), in `div.grid in region "More filters"` |
| `settings-map-vector` | changed 1 of 4 | phone: 50947 px, area 306×172 at 42,672 (14.4% of the shot), in `div[data-testid=field-row-map.tileUrl]` |
| `storage-health-phones` | changed 4 of 4 | desktop: 253–260 px, area 57×9 at 58,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 151 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`asset-detail-trash-dialog`:

```diff
+ list "Catalog edits":
+ listitem:
+ text: Edited in Luminar Neo ·
+ time: Dec 19, 2026
+ text: · AI Enhance, Structure AI, Denoise AI
```

`asset-detail`:

```diff
+ list "Catalog edits":
+ listitem:
+ text: Edited in Luminar Neo ·
+ time: Dec 19, 2026
+ text: · AI Enhance, Structure AI, Denoise AI
```

`asset-duplicate-copies`:

```diff
+ list "Catalog edits":
+ listitem:
+ text: Edited in Luminar Neo ·
+ time: Dec 19, 2026
+ text: · AI Enhance, Structure AI, Denoise AI
```

`asset-quality`:

```diff
- /url: /assets
+ /url: /assets?sort=quality&minQuality=80
+ checkbox "Edited, not exported"
+ text: Edited, not exported
```

`assets-edited-not-exported`:

```diff
- paragraph: 41 rows, versions stacked
+ paragraph: 2 rows, versions stacked
+ link "Show on map":
+ /url: /map?editedNotExported=true
+ button "Save as collection"
+ button "Clear Filters"
- button "More filters"
+ button "More filters (1)" [expanded]
+ group "Active filters":
+ text: Edited, not exported
+ button "Remove edited, not exported filter": ×
+ region "More filters":
… 1162 more changed line(s)
```

`assets-trash-empty-dialog`:

```diff
+ checkbox "Edited, not exported"
+ text: Edited, not exported
```

`assets-trash`:

```diff
+ checkbox "Edited, not exported"
+ text: Edited, not exported
```

`assets-undescribed`:

```diff
+ checkbox "Edited, not exported"
+ text: Edited, not exported
```

3 more text change(s) in `summary.json` (`text`).
