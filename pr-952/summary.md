## Visual check

212 shots (53 scenes) compared: **12 changed** in 4 scene(s), 0 new, 8 removed, 192 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-metadata-conflicts` | changed 4 of 4 | desktop: 1176–1260 px, area 598×74 at 39,31 (4.1% of the shot), in `dd.text-neutral-300 in region "Quality score"`<br>phone: 785–812 px, area 212×142 at 40,31 (7.3% of the shot), in `dd.text-neutral-300 in region "Quality score"` |
| `asset-quality-detail` | changed 4 of 4 | desktop: 1176–1260 px, area 598×74 at 39,31 (20.7% of the shot), in `dd.text-neutral-300 in region "Quality score"`<br>phone: 785–812 px, area 212×142 at 40,31 (24.7% of the shot), in `dd.text-neutral-300 in region "Quality score"` |
| `assets-with-metadata-conflicts` | changed 2 of 4 | desktop: 48–50 px, area 12×7 at 378,674 (0% of the shot), in `span.inline-block in cell "/tmp/branchdam-demo/archive/2026/dolomi…"` |
| `smart-search-save-collection` | changed 2 of 4 | desktop: 12584–12910 px, area 1151×824 at 248,58 (73.2% of the shot), in `main (main.min-w-0)`<br>axe `empty-table-header` fixed (1 nodes) |
| `asset-quality` | removed 4 of 4 |  |
| `smart-search` | removed 4 of 4 |  |

**Text changes**

`asset-metadata-conflicts`:

```diff
- text: Quality 93.8/100
+ text: Quality 80.8/100
- definition: "525.8"
+ definition: "92.04"
- definition: 48% brightness · 1.2% clipped
+ definition: 49.17% brightness · 0.72% clipped
- row "internal quality:clipped_pct 1.2":
+ row "internal quality:clipped_pct 0.72":
- cell "1.2"
- row "internal quality:exposure_mean 0.48":
+ cell "0.72"
+ row "internal quality:exposure_mean 0.4917":
… 14 more changed line(s)
```

`asset-quality-detail`:

```diff
- text: Quality 93.8/100
+ text: Quality 80.8/100
- definition: "525.8"
+ definition: "92.04"
- definition: 48% brightness · 1.2% clipped
+ definition: 49.17% brightness · 0.72% clipped
```

`assets-with-metadata-conflicts`:

```diff
- row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100 ACTIVE…
+ row "Select DSC01101.ARW DSC01101.ARW /tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 80.8/100 ACTIVE…
- cell "/tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 93.8/100":
+ cell "/tmp/branchdam-demo/archive/2026/dolomites/DSC01101.ARW Quality 80.8/100":
- text: Quality 93.8/100
+ text: Quality 80.8/100
```

`smart-search-save-collection`:

```diff
- paragraph: 4 total assets indexed
+ paragraph: 0 total assets indexed
- text: My Uploads
- table:
- rowgroup:
- row "Select all on this page Path Lifecycle Camera Tier status Graph status Uploaded by Fast Hash Actions":
- columnheader "Select all on this page":
- checkbox "Select all on this page"
- columnheader
- columnheader "Path"
- columnheader "Lifecycle"
- columnheader "Camera"
… 79 more changed line(s)
```
