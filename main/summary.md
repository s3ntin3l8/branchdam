## Visual check

370 shots (99 scenes) compared: **5 changed** in 2 scene(s), 0 new, 0 removed, 365 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-selected` | changed 1 of 2 | desktop: 1355 px, area 1073×184 at 246,50 (15.2% of the shot), in `div.absolute` |
| `storage-health-phones` | changed 4 of 4 | desktop: 253–260 px, area 56×9 at 59,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 164–170 px, area 55×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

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

`storage-health-phones`:

```diff
- paragraph: dev-6399e40a
+ paragraph: dev-bfe76340
```
