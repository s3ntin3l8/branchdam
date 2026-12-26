## Visual check

268 shots (71 scenes) compared: **46 changed** in 15 scene(s), 0 new, 0 removed, 222 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 2 of 4 | desktop: 3478–10027 px, area 1068×288 at 337,612 (23.7% of the shot), in `thead.border-b` / `div.overflow-x-auto` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 15809–21812 px, area 1055×538 at 337,362 (43.8% of the shot), in `div.overflow-x-auto`<br>phone: 239–1753 px, area 73×28 at 113,805 (0.6% of the shot), in `button "File name" (button.relative)` |
| `assets-columns` | changed 4 of 4 | desktop: 10836–16025 px, area 992×592 at 337,277 (45.3% of the shot), in `table (table.w-full)` / `group "Visible columns" (div.absolute)`<br>phone: 1543–1674 px, area 98×209 at 113,625 (6.2% of the shot), in `group "Visible columns" (div.absolute)` |
| `assets-frame-set` | changed 4 of 4 | desktop: 334–5737 px, area 819×28 at 337,316 (1.8% of the shot), in `thead.border-b` / `button "File name" (button.relative)`<br>phone: 239–1753 px, area 73×28 at 113,733 (0.6% of the shot), in `button "File name" (button.relative)` |
| `assets-orphaned-companion` | changed 4 of 4 | desktop: 334–5737 px, area 828×28 at 337,316 (1.8% of the shot), in `thead.border-b` / `button "File name" (button.relative)`<br>phone: 239–1753 px, area 73×28 at 113,733 (0.6% of the shot), in `button "File name" (button.relative)` |
| `assets-peek` | changed 2 of 2 | desktop: 1841–2005 px, area 641×592 at 688,277 (29.3% of the shot), in `div.overflow-x-auto` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 334–5740 px, area 813×28 at 337,316 (1.8% of the shot), in `thead.border-b` / `button "File name" (button.relative)`<br>phone: 239–1753 px, area 73×28 at 113,733 (0.6% of the shot), in `button "File name" (button.relative)` |
| `assets-trash-empty-dialog` | changed 2 of 4 | desktop: 3818–4125 px, area 968×89 at 348,611 (6.6% of the shot), in `thead.border-b` |
| `assets-trash` | changed 2 of 4 | desktop: 5662–10263 px, area 979×89 at 337,611 (6.7% of the shot), in `thead.border-b` |
| `assets-undescribed` | changed 2 of 4 | desktop: 3662–8644 px, area 992×246 at 337,612 (18.8% of the shot), in `thead.border-b` / `div.overflow-x-auto` |
| `assets-video-filters` | changed 2 of 4 | desktop: 334–5742 px, area 791×28 at 337,613 (1.7% of the shot), in `thead.border-b` / `button "File name" (button.relative)` |
| `assets-with-metadata-conflicts` | changed 2 of 4 | desktop: 5118–9886 px, area 1055×96 at 337,611 (7.8% of the shot), in `thead.border-b` |
| `assets` | changed 4 of 4 | desktop: 5480–10759 px, area 992×592 at 337,277 (45.3% of the shot), in `thead.border-b` / `div.overflow-x-auto`<br>phone: 239–1753 px, area 73×28 at 113,679 (0.6% of the shot), in `button "File name" (button.relative)` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 1652–1874 px, area 949×353 at 348,320 (25.8% of the shot), in `div.overflow-x-auto`<br>phone: 182–190 px, area 56×11 at 124,741 (0.2% of the shot), in `button "File name" (button.relative)` |
| `smart-search` | changed 4 of 4 | desktop: 7577–12684 px, area 991×358 at 337,315 (27.4% of the shot), in `thead.border-b` / `div.overflow-x-auto`<br>phone: 239–1753 px, area 73×28 at 113,733 (0.6% of the shot), in `button "File name" (button.relative)` |

**Text changes**

`asset-quality`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Quality Act…
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Qualit…
- columnheader "Path"
+ columnheader "File name":
… 53 more changed line(s)
```

`assets-collection-edit`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 58 more changed line(s)
```

`assets-columns`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
+ checkbox "Indexed"
+ text: Indexed
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
… 144 more changed line(s)
```

`assets-frame-set`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 10 more changed line(s)
```

`assets-orphaned-companion`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 10 more changed line(s)
```

`assets-peek`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 142 more changed line(s)
```

`assets-transcript-match`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 10 more changed line(s)
```

`assets-trash-empty-dialog`:

```diff
- option "Name (A-Z)"
- option "Name (Z-A)"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Size (largest)"
+ option "Size (smallest)"
+ option "Camera (A-Z)"
+ option "Camera (Z-A)"
- row "Select all on this page Path Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Actions":
+ row "Select all on this page File name Lifecycle Camera Captured Duration Rating Size Graph status Uploaded by Action…
- columnheader "Path"
+ columnheader "File name":
… 14 more changed line(s)
```

7 more text change(s) in `summary.json` (`text`).
