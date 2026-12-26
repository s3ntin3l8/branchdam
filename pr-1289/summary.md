## Visual check

362 shots (97 scenes) compared: **18 changed** in 8 scene(s), 0 new, 0 removed, 344 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 2 of 4 | desktop: 13551–17634 px, area 1168×127 at 248,772 (11.4% of the shot), in `row "ⓘ /tmp/branchdam-demo/exports/dolomites…" (tr.border-b)` |
| `assets-collection-edit` | changed 2 of 4 | desktop: 53692–78435 px, area 1149×443 at 248,457 (39.3% of the shot), in `div.space-y-6` |
| `assets-grid-expanded-edge` | changed 2 of 2 | desktop: 686775–687218 px, area 1104×860 at 248,40 (73.3% of the shot), in `div.relative` / `div.absolute` |
| `assets-grid-expanded-switch` | changed 2 of 2 | desktop: 125–130 px, area 24×7 at 687,860 (0% of the shot), in `p.truncate in gridcell "DSC01101.JPG, 9/14/2026, 3:00:00 PM · S…"` |
| `assets-grid-peek` | changed 2 of 2 | desktop: 125–130 px, area 24×7 at 587,714 (0% of the shot), in `p.truncate in gridcell "DSC01102.JPG, 9/14/2026, 3:07:13 PM · S…"` |
| `assets-grid-person` | changed 2 of 2 | desktop: 706424–709438 px, area 1168×860 at 248,40 (77.5% of the shot), in `div.space-y-6` |
| `assets-peek` | changed 2 of 2 | desktop: 32633–50778 px, area 1149×282 at 248,618 (25% of the shot) |
| `assets-stack-expanded` | changed 4 of 4 | desktop: 104519–170862 px, area 1149×856 at 248,44 (75.9% of the shot)<br>phone: 37130–62269 px, area 342×749 at 24,95 (77.8% of the shot), in `div.space-y-6` |

**Text changes**

`asset-quality`:

```diff
- row "Select DSC01101.ARW DSC01101.ARW Preview DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW +2…
- cell "Select DSC01101.ARW":
- checkbox "Select DSC01101.ARW"
- cell "DSC01101.ARW Preview DSC01101.ARW":
- img "DSC01101.ARW"
- button "Preview DSC01101.ARW"
- cell "/tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW +2 versions of DSC01101.ARW":
- link "/tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW":
- /url: /assets/12?ctx=%7B%22search%22%3A%22sort%3Dquality%26minQuality%3D80%22%2C%22params%22%3A%7B%22minQuality%22%3A…
- button "+2 versions of DSC01101.ARW": +2 versions
- cell "ACTIVE"
- cell "ILCE-7RM5"
… 86 more changed line(s)
```

`assets-collection-edit`:

```diff
+ row "Select dolomites-hero.jpg dolomites-hero.jpg Preview dolomites-hero.jpg /tmp/branchdam-demo/exports/client/dolom…
+ cell "Select dolomites-hero.jpg":
+ checkbox "Select dolomites-hero.jpg"
+ cell "dolomites-hero.jpg Preview dolomites-hero.jpg":
+ img "dolomites-hero.jpg"
+ button "Preview dolomites-hero.jpg"
+ cell "/tmp/branchdam-demo/exports/client/dolomites-hero.jpg Quality 81.6/100 +1 version of dolomites-hero.jpg":
+ link "/tmp/branchdam-demo/exports/client/dolomites-hero.jpg":
+ /url: /assets/41?ctx=%7B%22search%22%3A%22location%3DDolomites%2BBasecamp%26collection%3D2%26edit%3D1%22%2C%22params%…
+ text: Quality 81.6/100
+ button "+1 version of dolomites-hero.jpg": +1 version
+ cell "ACTIVE"
… 168 more changed line(s)
```

`assets-grid-expanded-edge` (desktop dark):

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01104.ARW, 9/14/2026, 4:21:39 PM · SONY ILCE-7RM5, Open details, not selected" [expanded]:
- link "DSC01104.ARW":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- checkbox "Select DSC01104.ARW"
- paragraph: DSC01104.ARW
- paragraph: 9/14/2026, 4:21:39 PM · SONY ILCE-7RM5
- link "Open details":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- button "Close preview"
+ gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
… 208 more changed line(s)
```

`assets-grid-expanded-edge` (desktop light):

```diff
- /url: /assets?view=grid
+ /url: /assets
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01104.ARW, 9/14/2026, 4:21:39 PM · SONY ILCE-7RM5, Open details, not selected" [expanded]:
- link "DSC01104.ARW":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- checkbox "Select DSC01104.ARW"
- paragraph: DSC01104.ARW
- paragraph: 9/14/2026, 4:21:39 PM · SONY ILCE-7RM5
- link "Open details":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
… 210 more changed line(s)
```

`assets-grid-expanded-switch`:

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected":
- link "DSC01104.ARW":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- checkbox "Select DSC01104.ARW"
- button "Preview DSC01104.ARW"
- gridcell "+1 version of DSC01104.ARW":
- button "+1 version of DSC01104.ARW": +1 version
+ gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ link "dolomites-hero.jpg":
+ /url: /assets/41?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
… 202 more changed line(s)
```

`assets-grid-peek` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?view=grid
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected":
- link "DSC01104.ARW":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- checkbox "Select DSC01104.ARW"
- button "Preview DSC01104.ARW"
- gridcell "+1 version of DSC01104.ARW":
- button "+1 version of DSC01104.ARW": +1 version
+ gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
… 204 more changed line(s)
```

`assets-grid-peek` (desktop light):

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected":
- link "DSC01104.ARW":
- /url: /assets/18?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
- checkbox "Select DSC01104.ARW"
- button "Preview DSC01104.ARW"
- gridcell "+1 version of DSC01104.ARW":
- button "+1 version of DSC01104.ARW": +1 version
+ gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ link "dolomites-hero.jpg":
+ /url: /assets/41?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22sort%22%3A%22captured_desc%22%2C%22gr…
… 202 more changed line(s)
```

`assets-grid-person`:

```diff
- /url: /assets?view=grid&sections=person
+ /url: /assets
- heading "Anna · 3" [level=2]
- button "Select Anna": Select
- heading "Ben · 2" [level=2]
- button "Select Ben": Select
- heading "No named person · 35" [level=2]
+ heading "No named person · 40" [level=2]
- rowgroup "Anna":
- row "DSC01102.ARW, 9/14/2026, 3:07:13 PM, not selected Quality 78/100 DSC01101.ARW, 9/14/2026, 3:00:00 PM, not select…
- gridcell "DSC01102.ARW, 9/14/2026, 3:07:13 PM, not selected":
- link "DSC01102.ARW":
… 221 more changed line(s)
```

2 more text change(s) in `summary.json` (`text`).
