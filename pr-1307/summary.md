## Visual check

40 shots (13 scenes) compared: **16 changed** in 7 scene(s), 0 new, 0 removed, 24 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-capture-provenance` | changed 4 of 4 | desktop: size 1216×198 → 1216×222, 32744–35210 px, area 1216×132 at 0,90 (59.5% of the shot), in `div#root`<br>phone: size 390×198 → 390×222, 11653–12220 px, area 390×132 at 0,90 (59.5% of the shot), in `div#root` |
| `assets-grid-expanded-edge` | changed 2 of 2 | desktop: 399–453 px, area 186×10 at 863,875 (0.1% of the shot), in `p.truncate in gridcell "DSC01203.JPG, 8/2/2026, 5:14:26 PM (UTC…"` |
| `assets-grid-expanded-switch` | changed 2 of 2 | desktop: 538–603 px, area 202×10 at 686,875 (0.2% of the shot), in `p.truncate in gridcell "DSC01101.JPG, 9/14/2026, 5:00:00 PM (UT…"` |
| `assets-grid-mobile-expanded` | changed 2 of 2 | phone: 225–228 px, area 148×10 at 88,368 (0.4% of the shot), in `p.truncate in gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UT…"` |
| `assets-grid-peek` | changed 2 of 2 | desktop: 538–603 px, area 202×10 at 586,729 (0.2% of the shot), in `p.truncate in gridcell "DSC01102.JPG, 9/14/2026, 5:07:13 PM (UT…"` |
| `assets-peek` | changed 2 of 2 | desktop: 5250–5341 px, area 801×855 at 495,44 (52.8% of the shot) |
| `assets` | changed 2 of 4 | desktop: 5643–6094 px, area 637×581 at 686,319 (28.6% of the shot), in `div.space-y-6` |

**Text changes**

`asset-capture-provenance`:

```diff
+ time: Sep 14, 2026, 5:00:00 PM (UTC+2)
+ text: "Your time:"
```

`assets-grid-expanded-edge` (desktop dark):

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected":
+ row "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected NEEDS_REVIEW Quali…
+ gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01106.ARW, 9/14/2026, 4:35:05 PM, not selected":
+ gridcell "DSC01106.ARW, 9/14/2026, 6:35:05 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01105.ARW, 9/14/2026, 4:28:52 PM, not selected":
+ gridcell "DSC01105.ARW, 9/14/2026, 6:28:52 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ gridcell "dolomites-hero.jpg, 9/14/2026, 6:21:39 PM (UTC+2), Local time at the place of capture, not selected":
- row "DSC01103.JPG, 9/14/2026, 3:14:26 PM, not selected +1 version of DSC01103.JPG Quality 82/100 DSC01102.JPG, 9/14/2…
- gridcell "DSC01103.JPG, 9/14/2026, 3:14:26 PM, not selected":
… 24 more changed line(s)
```

`assets-grid-expanded-edge` (desktop light):

```diff
- /url: /assets
+ /url: /assets?view=grid
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected":
+ row "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected NEEDS_REVIEW Quali…
+ gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01106.ARW, 9/14/2026, 4:35:05 PM, not selected":
+ gridcell "DSC01106.ARW, 9/14/2026, 6:35:05 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01105.ARW, 9/14/2026, 4:28:52 PM, not selected":
+ gridcell "DSC01105.ARW, 9/14/2026, 6:28:52 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ gridcell "dolomites-hero.jpg, 9/14/2026, 6:21:39 PM (UTC+2), Local time at the place of capture, not selected":
… 26 more changed line(s)
```

`assets-grid-expanded-switch`:

```diff
- /url: /assets
+ /url: /assets?view=grid
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected":
+ row "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected NEEDS_REVIEW Quali…
+ gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01106.ARW, 9/14/2026, 4:35:05 PM, not selected":
+ gridcell "DSC01106.ARW, 9/14/2026, 6:35:05 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01105.ARW, 9/14/2026, 4:28:52 PM, not selected":
+ gridcell "DSC01105.ARW, 9/14/2026, 6:28:52 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ gridcell "dolomites-hero.jpg, 9/14/2026, 6:21:39 PM (UTC+2), Local time at the place of capture, not selected":
… 26 more changed line(s)
```

`assets-grid-mobile-expanded`:

```diff
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM · ILCE-7RM5, Open details, not selected NEEDS_REVIEW Quality 81/100 DSC01106…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM · ILCE-7RM5, Open details, not selected" [expanded]:
+ row "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2) · ILCE-7RM5, Open details, not selected NEEDS_REVIEW Quality 81/100 …
+ gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2) · ILCE-7RM5, Open details, not selected" [expanded]:
- paragraph: 9/14/2026, 5:14:26 PM · ILCE-7RM5
+ paragraph: 9/14/2026, 7:14:26 PM (UTC+2) · ILCE-7RM5
- gridcell "DSC01106.ARW, 9/14/2026, 4:35:05 PM, not selected":
+ gridcell "DSC01106.ARW, 9/14/2026, 6:35:05 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01105.ARW, 9/14/2026, 4:28:52 PM, not selected":
+ gridcell "DSC01105.ARW, 9/14/2026, 6:28:52 PM (UTC+2), Local time at the place of capture, not selected":
- row "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected +1 version of dolomites-hero.jpg Quality 82/100 DSC01103…
- gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
… 26 more changed line(s)
```

`assets-grid-peek`:

```diff
- /url: /assets
+ /url: /assets?view=grid
- row "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected NEEDS_REVIEW Quality 81/100 DSC01106.ARW, 9/14/2026, 4:35:05 P…
- gridcell "DSC01103.jpg, 9/14/2026, 5:14:26 PM, not selected":
+ row "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected NEEDS_REVIEW Quali…
+ gridcell "DSC01103.jpg, 9/14/2026, 7:14:26 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01106.ARW, 9/14/2026, 4:35:05 PM, not selected":
+ gridcell "DSC01106.ARW, 9/14/2026, 6:35:05 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "DSC01105.ARW, 9/14/2026, 4:28:52 PM, not selected":
+ gridcell "DSC01105.ARW, 9/14/2026, 6:28:52 PM (UTC+2), Local time at the place of capture, not selected":
- gridcell "dolomites-hero.jpg, 9/14/2026, 4:21:39 PM, not selected":
+ gridcell "dolomites-hero.jpg, 9/14/2026, 6:21:39 PM (UTC+2), Local time at the place of capture, not selected":
… 26 more changed line(s)
```

`assets-peek`:

```diff
- row "Select DSC01203.jpg DSC01203.jpg Preview DSC01203.jpg /tmp/branchdam-demo/exports/web/DSC01203.jpg Quality 72.2/…
+ row "Select DSC01203.jpg DSC01203.jpg Preview DSC01203.jpg /tmp/branchdam-demo/exports/web/DSC01203.jpg Quality 72.2/…
- cell "Aug 2, 2026, 5:14 PM":
- time: Aug 2, 2026, 5:14 PM
+ cell "Aug 2, 2026, 6:14 PM (UTC+1)":
+ time: Aug 2, 2026, 6:14 PM (UTC+1)
- row "Select DSC01103.jpg DSC01103.jpg Preview DSC01103.jpg /tmp/branchdam-demo/exports/web/DSC01103.jpg Quality 80.5/…
+ row "Select DSC01103.jpg DSC01103.jpg Preview DSC01103.jpg /tmp/branchdam-demo/exports/web/DSC01103.jpg Quality 80.5/…
- cell "Sep 14, 2026, 5:14 PM":
- time: Sep 14, 2026, 5:14 PM
+ cell "Sep 14, 2026, 7:14 PM (UTC+2)":
+ time: Sep 14, 2026, 7:14 PM (UTC+2)
… 68 more changed line(s)
```

`assets`:

```diff
- row "Select DSC01203.jpg DSC01203.jpg Preview DSC01203.jpg /tmp/branchdam-demo/exports/web/DSC01203.jpg Quality 72.2/…
+ row "Select DSC01203.jpg DSC01203.jpg Preview DSC01203.jpg /tmp/branchdam-demo/exports/web/DSC01203.jpg Quality 72.2/…
- cell "Aug 2, 2026, 5:14 PM":
- time: Aug 2, 2026, 5:14 PM
+ cell "Aug 2, 2026, 6:14 PM (UTC+1)":
+ time: Aug 2, 2026, 6:14 PM (UTC+1)
- row "Select DSC01103.jpg DSC01103.jpg Preview DSC01103.jpg /tmp/branchdam-demo/exports/web/DSC01103.jpg Quality 80.5/…
+ row "Select DSC01103.jpg DSC01103.jpg Preview DSC01103.jpg /tmp/branchdam-demo/exports/web/DSC01103.jpg Quality 80.5/…
- cell "Sep 14, 2026, 5:14 PM":
- time: Sep 14, 2026, 5:14 PM
+ cell "Sep 14, 2026, 7:14 PM (UTC+2)":
+ time: Sep 14, 2026, 7:14 PM (UTC+2)
… 66 more changed line(s)
```
