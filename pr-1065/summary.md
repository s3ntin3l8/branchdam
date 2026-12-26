## Visual check

216 shots (56 scenes) compared: **34 changed** in 13 scene(s), 0 new, 0 removed, 182 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 2 of 4 | desktop: 29563–46623 px, area 1149×289 at 248,611 (25.6% of the shot), in `div.overflow-x-auto` |
| `assets-collection-edit` | changed 2 of 4 | desktop: 58767–92771 px, area 1149×538 at 248,362 (47.7% of the shot), in `div.overflow-x-auto` |
| `assets-columns` | changed 4 of 4 | desktop: 56750–91723 px, area 1149×624 at 248,276 (55.3% of the shot), in `table (table.w-full)`<br>phone: 1562–1627 px, area 90×205 at 131,626 (5.6% of the shot), in `group "Visible columns" (div.absolute)` |
| `assets-orphaned-companion` | changed 2 of 4 | desktop: 10966–22050 px, area 1168×173 at 248,312 (15.6% of the shot), in `div.overflow-x-auto` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 15079–26081 px, area 1168×207 at 248,312 (18.7% of the shot), in `row "/tmp/branchdam-demo/archive/2026/dolomi…" (tr.border-b)`<br>phone: 109–119 px, area 190×97 at 89,744 (5.6% of the shot), in `link "/tmp/branchdam-demo/archive/2026/dolomi…" (a.text-sky-400)` |
| `assets-trash-empty-dialog` | changed 2 of 4 | desktop: 10196–12564 px, area 1152×173 at 248,609 (15.4% of the shot), in `row "/tmp/branchdam-demo/archive/2026/atacam…" (tr.border-b)` |
| `assets-trash` | changed 2 of 4 | desktop: 15386–21004 px, area 1168×173 at 248,609 (15.6% of the shot), in `div.overflow-x-auto` / `row "/tmp/branchdam-demo/archive/2026/atacam…" (tr.border-b)` |
| `assets-undescribed` | changed 2 of 4 | desktop: 23920–36457 px, area 1149×289 at 248,611 (25.6% of the shot), in `div.overflow-x-auto` |
| `assets-video-filters` | changed 2 of 4 | desktop: 29519–47054 px, area 1149×289 at 248,611 (25.6% of the shot), in `div.overflow-x-auto` |
| `assets-with-metadata-conflicts` | changed 2 of 4 | desktop: 12921–19671 px, area 1168×185 at 248,611 (16.7% of the shot), in `row "/tmp/branchdam-demo/archive/2026/dolomi…" (tr.border-b)` |
| `assets` | changed 2 of 4 | desktop: 55786–93571 px, area 1149×624 at 248,276 (55.3% of the shot), in `div.overflow-x-auto` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 20618–21677 px, area 1149×440 at 248,314 (39% of the shot), in `div.overflow-x-auto`<br>phone: 32 px, area 86×9 at 92,832 (0.2% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/archive/2026/dolomi…"` |
| `smart-search` | changed 4 of 4 | desktop: 36485–59766 px, area 1168×440 at 248,314 (39.7% of the shot), in `div.overflow-x-auto`<br>phone: 105–119 px, area 229×98 at 77,743 (6.8% of the shot), in `link "/tmp/branchdam-demo/archive/2026/dolomi…" (a.text-sky-400)` |

**Text changes**

`asset-quality`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ cell "—"
+ cell "Rating for DSC01101.ARW":
+ group "Rating for DSC01101.ARW":
+ button "Rate DSC01101.ARW 1 star": ★
+ button "Rate DSC01101.ARW 2 stars": ★
+ button "Rate DSC01101.ARW 3 stars": ★
… 122 more changed line(s)
```

`assets-collection-edit`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DSC01102_edit.jpg DSC01102_edit.jpg /tmp/branchdam-demo/exports/dolomites/DSC01102_edit.jpg Quality 83.4/…
+ row "Select DSC01102_edit.jpg DSC01102_edit.jpg /tmp/branchdam-demo/exports/dolomites/DSC01102_edit.jpg Quality 83.4/…
+ cell "—"
+ cell "Rating for DSC01102_edit.jpg":
+ group "Rating for DSC01102_edit.jpg":
+ button "Rate DSC01102_edit.jpg 1 star": ☆
+ button "Rate DSC01102_edit.jpg 2 stars": ☆
+ button "Rate DSC01102_edit.jpg 3 stars": ☆
… 112 more changed line(s)
```

`assets-columns`:

```diff
+ checkbox "Duration" [checked]
+ text: Duration
+ checkbox "Rating" [checked]
+ text: Rating
+ checkbox "Label"
+ text: Label
+ checkbox "Tags"
+ text: Tags
+ checkbox "Place"
+ text: Place
+ checkbox "Resolution"
+ text: Resolution
… 506 more changed line(s)
```

`assets-orphaned-companion`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp ACTIVE …
+ row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp ACTIVE …
+ cell "—"
+ cell "Rating for DSC01305.ARW.xmp":
+ group "Rating for DSC01305.ARW.xmp":
+ button "Rate DSC01305.ARW.xmp 1 star": ★
+ button "Rate DSC01305.ARW.xmp 2 stars": ★
+ button "Rate DSC01305.ARW.xmp 3 stars": ★
… 2 more changed line(s)
```

`assets-transcript-match`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DJI_0001.mp4 DJI_0001.mp4 /tmp/branchdam-demo/archive/2026/dolomites/DJI_0001.mp4 Quality 79.2/100 At 0:0…
+ row "Select DJI_0001.mp4 DJI_0001.mp4 /tmp/branchdam-demo/archive/2026/dolomites/DJI_0001.mp4 Quality 79.2/100 At 0:0…
+ cell "0:05"
+ cell "Rating for DJI_0001.mp4":
+ group "Rating for DJI_0001.mp4":
+ button "Rate DJI_0001.mp4 1 star": ☆
+ button "Rate DJI_0001.mp4 2 stars": ☆
+ button "Rate DJI_0001.mp4 3 stars": ☆
… 2 more changed line(s)
```

`assets-trash-empty-dialog`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
+ cell "—"
+ cell "Rating for DSC01305.ARW":
+ group "Rating for DSC01305.ARW":
+ button "Rate DSC01305.ARW 1 star": ★
+ button "Rate DSC01305.ARW 2 stars": ★
+ button "Rate DSC01305.ARW 3 stars": ★
… 2 more changed line(s)
```

`assets-trash`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
+ cell "—"
+ cell "Rating for DSC01305.ARW":
+ group "Rating for DSC01305.ARW":
+ button "Rate DSC01305.ARW 1 star": ★
+ button "Rate DSC01305.ARW 2 stars": ★
+ button "Rate DSC01305.ARW 3 stars": ★
… 2 more changed line(s)
```

`assets-undescribed`:

```diff
- row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ columnheader "Duration"
+ columnheader "Rating"
- row "Select midsummer-selects.edl No thumbnail available /tmp/branchdam-demo/projects/midsummer/midsummer-selects.edl…
+ row "Select midsummer-selects.edl No thumbnail available /tmp/branchdam-demo/projects/midsummer/midsummer-selects.edl…
+ cell "—"
+ cell "Rating for midsummer-selects.edl":
+ group "Rating for midsummer-selects.edl":
+ button "Rate midsummer-selects.edl 1 star": ☆
+ button "Rate midsummer-selects.edl 2 stars": ☆
+ button "Rate midsummer-selects.edl 3 stars": ☆
… 492 more changed line(s)
```

5 more text change(s) in `summary.json` (`text`).
