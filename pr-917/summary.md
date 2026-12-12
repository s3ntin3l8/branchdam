## Visual check

192 shots (48 scenes) compared: **42 changed** in 11 scene(s), 0 new, 0 removed, 150 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality-disabled` | changed 2 of 4 | desktop: 239–263 px, area 285×46 at 35,25 (52.5% of the shot), in `span.inline-flex` |
| `asset-quality` | changed 4 of 4 | desktop: 17276–18588 px, area 1133×647 at 266,253 (56.6% of the shot), in `div.grid`<br>phone: 2594–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 17960–19366 px, area 1133×449 at 266,253 (39.3% of the shot), in `div.grid`<br>phone: 2594–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |
| `assets-trash-empty-dialog` | changed 4 of 4 | desktop: 7267–7450 px, area 1003×434 at 266,253 (33.6% of the shot), in `div.grid`<br>phone: 1179–1251 px, area 89×275 at 42,550 (7.4% of the shot), in `div.grid` |
| `assets-trash` | changed 4 of 4 | desktop: 15194–15879 px, area 1133×435 at 266,253 (38% of the shot), in `div.grid`<br>phone: 2401–2403 px, area 89×369 at 42,456 (10% of the shot), in `div.grid` |
| `assets-undescribed` | changed 4 of 4 | desktop: 43014–66743 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 2593–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |
| `assets-video-filters` | changed 4 of 4 | desktop: 29759–33900 px, area 1151×647 at 248,253 (57.5% of the shot), in `div.overflow-x-auto`<br>phone: 2594–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 15027–15792 px, area 1134×431 at 265,253 (37.7% of the shot), in `div.grid`<br>phone: 2594–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |
| `assets` | changed 4 of 4 | desktop: 14136–14828 px, area 1133×632 at 266,253 (55.3% of the shot), in `div.grid`<br>phone: 2740–2756 px, area 173×404 at 42,440 (21.2% of the shot), in `div.grid` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 6764–6887 px, area 1035×625 at 266,253 (49.9% of the shot), in `div.grid`<br>phone: 1383–1459 px, area 173×275 at 42,550 (14.5% of the shot), in `div.grid` |
| `smart-search` | changed 4 of 4 | desktop: 16737–18045 px, area 1133×624 at 266,253 (54.6% of the shot), in `div.grid`<br>phone: 2594–2605 px, area 173×369 at 42,456 (19.4% of the shot), in `div.grid` |

**Text changes**

`asset-quality`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
- cell "ILCE-7RM5"
… 37 more changed line(s)
```

`assets-transcript-match`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
```

`assets-trash-empty-dialog`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED ILCE-7RM5 INDEXED…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 IN…
- cell "ILCE-7RM5"
… 1 more changed line(s)
```

`assets-trash`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED ILCE-7RM5 INDEXED…
+ row "Select DSC01305.ARW DSC01305.ARW /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW TRASHED SONY ILCE-7RM5 IN…
- cell "ILCE-7RM5"
… 1 more changed line(s)
```

`assets-undescribed`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01402_edit.jpg DSC01402_edit.jpg /tmp/branchdam-demo/exports/midsummer/DSC01402_edit.jpg Quality 72.8/…
+ row "Select DSC01402_edit.jpg DSC01402_edit.jpg /tmp/branchdam-demo/exports/midsummer/DSC01402_edit.jpg Quality 72.8/…
- cell "X-T5"
… 149 more changed line(s)
```

`assets-video-filters`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
```

`assets-with-metadata-conflicts`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
- cell "ILCE-7RM5"
… 1 more changed line(s)
```

`assets`:

```diff
+ text: Camera Make
+ combobox "Camera Make":
+ option "All Makes" [selected]
+ option "FUJIFILM"
+ option "SONY"
- row "Select all on this page Path Lifecycle Camera Model Tier status Graph status Uploaded by Fast Hash Actions":
+ row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Camera Model"
+ columnheader "Camera"
- row "Select DSC01402_edit.jpg DSC01402_edit.jpg /tmp/branchdam-demo/exports/midsummer/DSC01402_edit.jpg Quality 72.8/…
+ row "Select DSC01402_edit.jpg DSC01402_edit.jpg /tmp/branchdam-demo/exports/midsummer/DSC01402_edit.jpg Quality 72.8/…
- cell "X-T5"
… 149 more changed line(s)
```

2 more text change(s) in `summary.json` (`text`).
