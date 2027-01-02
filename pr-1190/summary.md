## Visual check

330 shots (88 scenes) compared: **1 changed** in 1 scene(s), 4 new, 0 removed, 325 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-selected` | changed 1 of 2 | desktop: 1299 px, area 1073×184 at 246,50 (15.2% of the shot), in `div.absolute` |
| `collections-matching-selection` | new 4 of 4 | axe `empty-table-header` (minor): 0 → 1 nodes |

**Text changes**

`assets-grid-selected`:

```diff
- text: 2 selected
+ text: 1 selected
- button "Deselect Sun, Sep 20, 2026": Deselect
+ button "Select Sun, Sep 20, 2026": Select
- row "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, selected NEEDS_REVIEW Metadata conflict Quality 55/100 Timelapse · 12…
- gridcell "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, selected" [selected]:
+ row "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, not selected NEEDS_REVIEW Metadata conflict Quality 55/100 Timelapse …
+ gridcell "TIMELAPSE_0001.JPG, 9/20/2026, 6:00:00 PM, not selected":
- checkbox "Select TIMELAPSE_0001.JPG" [checked]
+ checkbox "Select TIMELAPSE_0001.JPG"
```
