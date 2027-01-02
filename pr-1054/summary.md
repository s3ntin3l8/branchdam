## Visual check

244 shots (61 scenes) compared: **46 changed** in 13 scene(s), 4 new, 0 removed, 194 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 4 of 4 | desktop: 25800–39039 px, area 1149×738 at 248,162 (65.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 15053–18324 px, area 1116×690 at 278,210 (59.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,369 (0.8% of the shot), in `div.relative` |
| `assets-columns` | new 4 of 4 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `assets-export-menu` | changed 2 of 4 | phone: 164–249 px, area 87×15 at 132,190 (2.5% of the shot), in `div.relative` |
| `assets-orphaned-companion` | changed 4 of 4 | desktop: 11323–22487 px, area 1168×666 at 248,162 (60% of the shot), in `row "/tmp/branchdam-demo/archive/2026/atacam…" (tr.border-b)` / `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 15725–26444 px, area 1168×680 at 248,162 (61.3% of the shot), in `row "/tmp/branchdam-demo/archive/2026/dolomi…" (tr.border-b)`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-trash-empty-dialog` | changed 2 of 4 | desktop: 10738–12992 px, area 1152×656 at 248,172 (58.3% of the shot), in `row "/tmp/branchdam-demo/archive/2026/atacam…" (tr.border-b)` |
| `assets-trash` | changed 4 of 4 | desktop: 15848–21557 px, area 1168×666 at 248,162 (60% of the shot), in `row "/tmp/branchdam-demo/archive/2026/atacam…" (tr.border-b)`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-undescribed` | changed 4 of 4 | desktop: 19617–28702 px, area 1149×738 at 248,162 (65.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-video-filters` | changed 4 of 4 | desktop: 26403–39974 px, area 1149×738 at 248,162 (65.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 8786–10308 px, area 1116×596 at 278,162 (51.3% of the shot), in `row "/tmp/branchdam-demo/archive/2026/dolomi…" (tr.border-b)`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |
| `assets` | changed 4 of 4 | desktop: 19617–28938 px, area 1149×738 at 248,162 (65.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,281 (0.8% of the shot), in `div.relative` |
| `smart-search-save-collection` | changed 2 of 4 | desktop: 18753–19616 px, area 1149×728 at 248,172 (64.5% of the shot), in `div.overflow-x-auto` |
| `smart-search` | changed 4 of 4 | desktop: 24296–37148 px, area 1149×738 at 248,162 (65.4% of the shot), in `div.overflow-x-auto`<br>phone: 143–194 px, area 85×30 at 259,297 (0.8% of the shot), in `div.relative` |

**Text changes**

`asset-quality`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
- cell "INDEXED_FULL"
+ cell "Sep 14, 2026, 3:00 PM":
+ time: Sep 14, 2026, 3:00 PM
… 78 more changed line(s)
```

`assets-collection-edit`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01102_edit.jpg DSC01102_edit.jpg /tmp/branchdam-demo/exports/dolomites/DSC01102_edit.jpg Quality 83.4/…
+ row "Select DSC01102_edit.jpg DSC01102_edit.jpg /tmp/branchdam-demo/exports/dolomites/DSC01102_edit.jpg Quality 83.4/…
- cell "INDEXED_SHALLOW"
+ cell "Sep 14, 2026, 3:07 PM":
+ time: Sep 14, 2026, 3:07 PM
… 79 more changed line(s)
```

`assets-orphaned-companion`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp ACTIVE …
+ row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp ACTIVE …
- cell "INDEXED_FULL"
+ cell "—"
+ cell "239 B"
… 1 more changed line(s)
```

`assets-transcript-match`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DJI_0001.mp4 DJI_0001.mp4 /tmp/branchdam-demo/archive/2026/dolomites/DJI_0001.mp4 Quality 79.2/100 At 0:0…
+ row "Select DJI_0001.mp4 DJI_0001.mp4 /tmp/branchdam-demo/archive/2026/dolomites/DJI_0001.mp4 Quality 79.2/100 At 0:0…
- cell "INDEXED_FULL"
+ cell "—"
+ cell "15.2 KB"
… 1 more changed line(s)
```

`assets-trash-empty-dialog`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 IN…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
- cell "INDEXED_FULL"
+ cell "Jul 19, 2026, 6:28 PM":
+ time: Jul 19, 2026, 6:28 PM
… 2 more changed line(s)
```

`assets-trash`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 IN…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 Ju…
- cell "INDEXED_FULL"
+ cell "Jul 19, 2026, 6:28 PM":
+ time: Jul 19, 2026, 6:28 PM
… 2 more changed line(s)
```

`assets-undescribed`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select midsummer-selects.edl No thumbnail available /tmp/branchdam-demo/projects/midsummer/midsummer-selects.edl…
+ row "Select midsummer-selects.edl No thumbnail available /tmp/branchdam-demo/projects/midsummer/midsummer-selects.edl…
- cell "INDEXED_SHALLOW"
+ cell "—"
+ cell "457 B"
… 337 more changed line(s)
```

`assets-video-filters`:

```diff
+ button "Columns"
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Captured Size Graph status Uploaded by Actions":
- columnheader "Tier status"
+ columnheader "Captured"
+ columnheader "Size"
- columnheader "Fast Hash"
- row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 7…
+ row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 7…
- cell "INDEXED_SHALLOW"
+ cell "—"
+ cell "14.3 KB"
… 25 more changed line(s)
```

4 more text change(s) in `summary.json` (`text`).
