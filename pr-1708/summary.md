## Visual check

438 shots (122 scenes) compared: **46 changed** in 14 scene(s), 0 new, 0 removed, 392 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-metadata-conflicts` | changed 4 of 4 | desktop: 1176–1260 px, area 598×74 at 39,31 (4% of the shot), in `dd.text-neutral-300 in region "Quality score"`<br>phone: 785–812 px, area 212×142 at 40,31 (7.3% of the shot), in `dd.text-neutral-300 in region "Quality score"` |
| `asset-quality-detail` | changed 4 of 4 | desktop: 1176–1260 px, area 598×74 at 39,31 (20.7% of the shot), in `dd.text-neutral-300 in region "Quality score"`<br>phone: 785–812 px, area 212×142 at 40,31 (24.7% of the shot), in `dd.text-neutral-300 in region "Quality score"` |
| `asset-quality` | changed 2 of 2 | desktop: 47144–61235 px, area 1168×843 at 248,57 (76% of the shot), in `div.space-y-6` |
| `assets-add-filter-menu-edge` | changed 2 of 2 | tablet: 422–604 px, area 226×294 at 397,800 (6.9% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/projects/lisbon-coa…"` |
| `assets-columns` | changed 2 of 2 | desktop: 81–87 px, area 23×7 at 397,664 (0% of the shot), in `cell "/tmp/branchdam-demo/projects/midsummer/…" (td.py-2)` |
| `assets-latest-ingest` | changed 2 of 2 | desktop: 80–84 px, area 23×8 at 397,722 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/projects/dolomites/…"` |
| `assets-stack-expanded` | changed 4 of 4 | desktop: 52 px, area 16×9 at 512,237 (0% of the shot), in `link "/tmp/branchdam-demo/exports/social/trai…" (a.text-sky-400)`<br>phone: 35–36 px, area 16×8 at 288,239 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/exports/social/trai…"` |
| `assets-transcript-match` | changed 2 of 4 | desktop: 26–33 px, area 6×7 at 403,477 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/archive/2026/dolomi…"` |
| `assets-undescribed` | changed 4 of 4 | desktop: 342–520 px, area 226×142 at 397,702 (2.5% of the shot), in `cell "/tmp/branchdam-demo/projects/lisbon-coa…" (td.py-2)`<br>phone: 52 px, area 22×8 at 174,779 (0.1% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/projects/midsummer/…"` |
| `assets-video-filters` | changed 4 of 4 | desktop: 554–753 px, area 226×374 at 397,497 (6.5% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/projects/lisbon-coa…"` / `div.overflow-x-auto`<br>phone: 194–199 px, area 192×231 at 174,542 (13.5% of the shot), in `div.space-y-6` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 44–57 px, area 13×7 at 397,477 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/archive/2026/dolomi…"`<br>phone: 27–28 px, area 11×7 at 174,542 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/archive/2026/dolomi…"` |
| `assets` | changed 4 of 4 | desktop: 342–520 px, area 226×142 at 397,664 (2.5% of the shot), in `cell "/tmp/branchdam-demo/projects/lisbon-coa…" (td.py-2)`<br>phone: 113–116 px, area 192×135 at 174,709 (7.9% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/projects/lisbon-coa…"` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 130–136 px, area 23×263 at 397,478 (0.5% of the shot), in `div.overflow-x-auto`<br>phone: 92–95 px, area 21×265 at 174,545 (1.7% of the shot), in `div.overflow-x-auto` |
| `smart-search` | changed 4 of 4 | desktop: 248–284 px, area 23×264 at 397,477 (0.5% of the shot), in `div.overflow-x-auto`<br>phone: 169–173 px, area 22×267 at 174,543 (1.8% of the shot), in `div.overflow-x-auto` |

**Text changes**

`asset-metadata-conflicts`:

```diff
- text: Quality 80.8/100
+ text: Quality 93.8/100
- definition: "92.04"
+ definition: "525.8"
- definition: 49.17% brightness · 0.72% clipped
+ definition: 48% brightness · 1.2% clipped
- row "internal quality:clipped_pct 0.72":
+ row "internal quality:clipped_pct 1.2":
- cell "0.72"
- row "internal quality:exposure_mean 0.4917":
+ cell "1.2"
+ row "internal quality:exposure_mean 0.48":
… 18 more changed line(s)
```

`asset-quality-detail`:

```diff
- text: Quality 80.8/100
+ text: Quality 93.8/100
- definition: "92.04"
+ definition: "525.8"
- definition: 49.17% brightness · 0.72% clipped
+ definition: 48% brightness · 1.2% clipped
```

`asset-quality` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?sort=quality&minQuality=80
- paragraph: 10 rows, versions stacked
+ paragraph: 9 rows, versions stacked
- paragraph: 10 results
+ paragraph: 9 results
- row "Select DSC01101_proxy.mp4 DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4 /tmp/branchdam-demo/projects/dolomites/D…
- cell "Select DSC01101_proxy.mp4":
- checkbox "Select DSC01101_proxy.mp4"
- cell "DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4":
- img "DSC01101_proxy.mp4"
- button "Preview DSC01101_proxy.mp4"
… 24 more changed line(s)
```

`asset-quality` (desktop light):

```diff
- paragraph: 10 rows, versions stacked
+ paragraph: 9 rows, versions stacked
- paragraph: 10 results
+ paragraph: 9 results
- row "Select DSC01101_proxy.mp4 DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4 /tmp/branchdam-demo/projects/dolomites/D…
- cell "Select DSC01101_proxy.mp4":
- checkbox "Select DSC01101_proxy.mp4"
- cell "DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4":
- img "DSC01101_proxy.mp4"
- button "Preview DSC01101_proxy.mp4"
- cell "/tmp/branchdam-demo/projects/dolomites/DSC01101_proxy.mp4":
- link "/tmp/branchdam-demo/projects/dolomites/DSC01101_proxy.mp4":
… 22 more changed line(s)
```

`assets-add-filter-menu-edge`:

```diff
- row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
+ row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
- cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 70.8/100":
+ cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 68.6/100":
- text: Quality 70.8/100
+ text: Quality 68.6/100
- row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
+ row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
- cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 72/100":
+ cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 69.9/100":
- text: Quality 72/100
+ text: Quality 69.9/100
… 30 more changed line(s)
```

`assets-columns`:

```diff
- row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
+ row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
- cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 70.8/100":
+ cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 68.6/100":
- text: Quality 70.8/100
+ text: Quality 68.6/100
- row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
+ row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
- cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 72/100":
+ cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 69.9/100":
- text: Quality 72/100
+ text: Quality 69.9/100
… 30 more changed line(s)
```

`assets-latest-ingest`:

```diff
- row "Select DSC01101_proxy.mp4 DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4 /tmp/branchdam-demo/projects/dolomites/D…
+ row "Select DSC01101_proxy.mp4 DSC01101_proxy.mp4 Preview DSC01101_proxy.mp4 /tmp/branchdam-demo/projects/dolomites/D…
- cell "/tmp/branchdam-demo/projects/dolomites/DSC01101_proxy.mp4 Quality 80.8/100":
+ cell "/tmp/branchdam-demo/projects/dolomites/DSC01101_proxy.mp4 Quality 78.9/100":
- text: Quality 80.8/100
+ text: Quality 78.9/100
- row "Select trailhead-walkthrough.mp4 trailhead-walkthrough.mp4 Preview trailhead-walkthrough.mp4 /tmp/branchdam-demo…
+ row "Select trailhead-walkthrough.mp4 trailhead-walkthrough.mp4 Preview trailhead-walkthrough.mp4 /tmp/branchdam-demo…
- cell "/tmp/branchdam-demo/exports/social/trailhead-walkthrough.mp4 Quality 73.6/100":
+ cell "/tmp/branchdam-demo/exports/social/trailhead-walkthrough.mp4 Quality 71.9/100":
- text: Quality 73.6/100
+ text: Quality 71.9/100
… 12 more changed line(s)
```

`assets-stack-expanded`:

```diff
- row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
+ row "Select DSC01401_proxy.mp4 DSC01401_proxy.mp4 Preview DSC01401_proxy.mp4 /tmp/branchdam-demo/projects/midsummer/D…
- cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 70.8/100":
+ cell "/tmp/branchdam-demo/projects/midsummer/DSC01401_proxy.mp4 Quality 68.6/100":
- text: Quality 70.8/100
+ text: Quality 68.6/100
- row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
+ row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
- cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 72/100":
+ cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 69.9/100":
- text: Quality 72/100
+ text: Quality 69.9/100
… 30 more changed line(s)
```

9 more text change(s) in `summary.json` (`text`).
