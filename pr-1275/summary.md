## Visual check

340 shots (91 scenes) compared: **3 changed** in 2 scene(s), 4 new, 0 removed, 333 identical.

> **Health gate: 4 shot(s) with new findings** (0 new console error(s), 4 new or increased serious/critical axe rule(s)): `asset-detail-stepping.desktop.dark.png`, `asset-detail-stepping.desktop.light.png`, `asset-video-production.desktop.dark.png`, `asset-video-production.desktop.light.png`. `--fail-on-health` fails on these.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-detail-stepping` | changed 2 of 4 | desktop: 204–206 px, area 55×12 at 331,736 (0.1% of the shot), in `button "Show map" (button.text-xs)`<br>axe `color-contrast` (serious): 0 → 1 nodes (desktop dark, desktop light) |
| `asset-location-pick` | new 4 of 4 |  |
| `asset-video-production` | same | axe `color-contrast` (serious): 0 → 1 nodes (desktop dark, desktop light) |
| `assets-grid-selected` | changed 1 of 2 | desktop: 1299 px, area 1073×184 at 246,50 (15.2% of the shot), in `div.absolute` |

**Text changes**

`asset-detail-stepping`:

```diff
+ button "Show map"
```

`assets-grid-selected`:

```diff
- text: 1 selected
+ text: 2 selected
- button "Select Sun, Sep 20, 2026": Select
+ button "Deselect Sun, Sep 20, 2026": Deselect
- row "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, not selected NEEDS_REVIEW Metadata conflict Quality 55/100 Timelapse …
- gridcell "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, not selected":
+ row "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, selected NEEDS_REVIEW Metadata conflict Quality 55/100 Timelapse · 12…
+ gridcell "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, selected" [selected]:
- checkbox "Select TIMELAPSE_0001.JPG"
+ checkbox "Select TIMELAPSE_0001.JPG" [checked]
```
