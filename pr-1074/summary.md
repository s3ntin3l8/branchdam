## Visual check

264 shots (69 scenes) compared: **20 changed** in 8 scene(s), 8 new, 0 removed, 236 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-frame-set` | new 4 of 4 |  |
| `asset-quality` | changed 2 of 4 | desktop: 14406–15217 px, area 1114×288 at 278,612 (24.8% of the shot), in `div.overflow-x-auto` |
| `assets-columns` | changed 4 of 4 | desktop: 29811–33977 px, area 1148×613 at 248,277 (54.3% of the shot), in `table (table.w-full)`<br>phone: 602–663 px, area 323×107 at 24,737 (10.5% of the shot), in `row "/tmp/branchdam-demo/projects/zz-framese…" (tr.border-b)` |
| `assets-frame-set` | new 4 of 4 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `assets-grid-days` | changed 2 of 2 | desktop: 4109–4175 px, area 536×21 at 252,191 (0.9% of the shot), in `div.flex in region "Sun, Sep 20, 2026"` |
| `assets-grid-mobile` | changed 2 of 2 | phone: 2884–2952 px, area 219×21 at 28,175 (1.4% of the shot), in `div.flex in region "Sun, Sep 20, 2026"` |
| `assets-grid-selected` | changed 2 of 2 | desktop: 3863–3878 px, area 240×60 at 252,220 (1.1% of the shot), in `div.pointer-events-none in region "Sun, Sep 20, 2026"` |
| `assets-grid` | changed 2 of 2 | desktop: 4109–4175 px, area 536×21 at 252,191 (0.9% of the shot), in `div.flex in region "Sun, Sep 20, 2026"` |
| `assets-undescribed` | changed 2 of 4 | desktop: 13415–14981 px, area 1148×288 at 248,612 (25.5% of the shot), in `div.overflow-x-auto` |
| `assets` | changed 4 of 4 | desktop: 32896–37986 px, area 1148×613 at 248,277 (54.3% of the shot), in `div.overflow-x-auto`<br>phone: 1862–2080 px, area 323×107 at 24,737 (10.5% of the shot), in `row "/tmp/branchdam-demo/projects/zz-framese…" (tr.border-b)` |

**Text changes**

`asset-quality`:

```diff
- row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
+ row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100 Panorama · 5":
- text: Quality 81.7/100
+ text: Quality 81.7/100 Panorama · 5
```

`assets-columns`:

```diff
- row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
+ row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100 Timelapse · 12":
- text: Quality 54.5/100
+ text: Quality 54.5/100 Timelapse · 12
- row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
+ row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100 Panorama · 5":
- text: Quality 81.7/100
+ text: Quality 81.7/100 Panorama · 5
```

`assets-grid-days`:

```diff
- text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 11 companions
+ text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 Timelapse · 12
- text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 4 companions
+ text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 Panorama · 5
```

`assets-grid-mobile`:

```diff
- text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 11 companions
+ text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 Timelapse · 12
- text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 4 companions
+ text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 Panorama · 5
```

`assets-grid-selected`:

```diff
- text: NEEDS_REVIEW Metadata conflict TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 11 companions
+ text: NEEDS_REVIEW Metadata conflict TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 Timelapse · 12
- text: NEEDS_REVIEW Metadata conflict PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 4 companions
+ text: NEEDS_REVIEW Metadata conflict PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 Panorama · 5
```

`assets-grid`:

```diff
- text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 11 companions
+ text: TIMELAPSE_0001.JPG 9/20/2026, 6:00:00 PM Quality 55/100 Timelapse · 12
- text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 4 companions
+ text: PANO_0001.JPG 9/20/2026, 6:00:00 PM Quality 82/100 Panorama · 5
```

`assets-undescribed`:

```diff
- row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
+ row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100 Timelapse · 12":
- text: Quality 54.5/100
+ text: Quality 54.5/100 Timelapse · 12
- row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
+ row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100 Panorama · 5":
- text: Quality 81.7/100
+ text: Quality 81.7/100 Panorama · 5
```

`assets`:

```diff
- row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
+ row "Select TIMELAPSE_0001.JPG TIMELAPSE_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.J…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0189/TIMELAPSE_0001.JPG Quality 54.5/100 Timelapse · 12":
- text: Quality 54.5/100
+ text: Quality 54.5/100 Timelapse · 12
- row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
+ row "Select PANO_0001.JPG PANO_0001.JPG /tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7…
- cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100":
+ cell "/tmp/branchdam-demo/projects/zz-framesets/001_0023/PANO_0001.JPG Quality 81.7/100 Panorama · 5":
- text: Quality 81.7/100
+ text: Quality 81.7/100 Panorama · 5
```
