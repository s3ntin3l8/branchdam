## Visual check

304 shots (81 scenes) compared: **7 changed** in 4 scene(s), 0 new, 0 removed, 297 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-expanded-edge` | changed 2 of 2 | desktop: 611007–630072 px, area 1104×900 at 248,0 (76.7% of the shot), in `div.absolute` |
| `assets-grid-mobile-expanded` | changed 2 of 2 | phone: 153249–156554 px, area 358×664 at 8,180 (72.2% of the shot), in `div.absolute` |
| `assets-grid-peek` | changed 2 of 2 | desktop: 465953–486081 px, area 1104×765 at 248,135 (65.2% of the shot), in `div.absolute` |
| `assets-stack-expanded` | changed 1 of 4 | desktop: 167475 px, area 1149×900 at 248,0 (79.8% of the shot) |

**Text changes**

`assets-grid-expanded-edge`:

```diff
- row "DSC01102.JPG, 9/14/2026, 3:07:13 PM, not selected Quality 82/100 DSC01102.ARW, 9/14/2026, 3:07:13 PM, not select…
+ row "DSC01102.JPG, 9/14/2026, 3:07:13 PM, not selected Quality 82/100 DSC01102.ARW, 9/14/2026, 3:07:13 PM, not select…
- gridcell "DSC01101.JPG, 9/14/2026, 3:00:00 PM, not selected":
+ gridcell "DSC01101.JPG, 9/14/2026, 3:00:00 PM · SONY ILCE-7RM5, Open details, not selected" [expanded]:
- button "Preview DSC01101.JPG"
+ paragraph: DSC01101.JPG
+ paragraph: 9/14/2026, 3:00:00 PM · SONY ILCE-7RM5
+ link "Open details":
+ /url: /assets/13?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22stack%22%3Afalse%2C%22sort%22%3A%22ca…
+ button "Close preview"
- row "DSC01101.ARW, 9/14/2026, 3:00:00 PM, not selected Quality 94/100":
- dialog "Preview of DSC01101.JPG":
… 6 more changed line(s)
```

`assets-grid-mobile-expanded`:

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected":
+ row "DSC01103.jpg, 9/14/2026, 5:14:26 PM · ILCE-7RM5, Open details, not selected NEEDS_REVIEW Quality 81/100 DSC01106…
+ gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM · ILCE-7RM5, Open details, not selected" [expanded]:
- button "Preview DSC01103.jpg"
+ paragraph: DSC01103.jpg
+ paragraph: 9/14/2026, 5:14:26 PM · ILCE-7RM5
+ link "Open details":
+ /url: /assets/53?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22stack%22%3Afalse%2C%22sort%22%3A%22ca…
+ button "Close preview"
- row "DSC01302.JPG, 7/19/2026, 5:07:13 PM, not selected Quality 74/100 DSC01302.ARW, 7/19/2026, 5:07:13 PM, not select…
- gridcell "DSC01302.JPG, 7/19/2026, 5:07:13 PM, not selected":
… 24 more changed line(s)
```

`assets-grid-peek` (desktop dark):

```diff
- /url: /assets?view=grid
+ /url: /assets
- row "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected Quality 82/100 DSC01103.JPG, 9/14/2026, 3:14:26 PM, not select…
+ row "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected Quality 82/100 DSC01103.JPG, 9/14/2026, 3:14:26 PM · SONY ILCE…
- gridcell "DSC01103.JPG, 9/14/2026, 3:14:26 PM, not selected":
+ gridcell "DSC01103.JPG, 9/14/2026, 3:14:26 PM · SONY ILCE-7RM5, Open details, not selected" [expanded]:
- button "Preview DSC01103.JPG"
+ paragraph: DSC01103.JPG
+ paragraph: 9/14/2026, 3:14:26 PM · SONY ILCE-7RM5
+ link "Open details":
+ /url: /assets/17?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22stack%22%3Afalse%2C%22sort%22%3A%22ca…
+ button "Close preview"
… 10 more changed line(s)
```

`assets-grid-peek` (desktop light):

```diff
- row "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected Quality 82/100 DSC01103.JPG, 9/14/2026, 3:14:26 PM, not select…
+ row "DSC01104.ARW, 9/14/2026, 4:21:39 PM, not selected Quality 82/100 DSC01103.JPG, 9/14/2026, 3:14:26 PM · SONY ILCE…
- gridcell "DSC01103.JPG, 9/14/2026, 3:14:26 PM, not selected":
+ gridcell "DSC01103.JPG, 9/14/2026, 3:14:26 PM · SONY ILCE-7RM5, Open details, not selected" [expanded]:
- button "Preview DSC01103.JPG"
+ paragraph: DSC01103.JPG
+ paragraph: 9/14/2026, 3:14:26 PM · SONY ILCE-7RM5
+ link "Open details":
+ /url: /assets/17?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22stack%22%3Afalse%2C%22sort%22%3A%22ca…
+ button "Close preview"
- row "DSC01102.JPG, 9/14/2026, 3:07:13 PM, not selected Quality 82/100 DSC01102.ARW, 9/14/2026, 3:07:13 PM, not select…
+ row "DSC01102.ARW, 9/14/2026, 3:07:13 PM, not selected Quality 78/100 DSC01101_edit.jpg, 9/14/2026, 3:00:00 PM, not s…
… 8 more changed line(s)
```
