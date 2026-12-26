## Visual check

22 shots (6 scenes) compared: **12 changed** in 3 scene(s), 0 new, 0 removed, 10 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-detail` | changed 4 of 4 | desktop: size 1440×905 → 1440×971, 105188–107432 px, area 1440×407 at 0,564 (41.9% of the shot), in `section.space-y-4`<br>phone: size 390×1319 → 390×1385, 25872–25878 px, area 390×551 at 0,834 (39.8% of the shot), in `section.space-y-4` |
| `asset-fields` | changed 4 of 4 | desktop: size 1216×244 → 1216×310, 86662–88681 px, area 1216×250 at 0,60 (80.6% of the shot), in `dl.grid in region "Details"`<br>phone: size 390×448 → 390×514, 29937–31581 px, area 390×394 at 0,120 (76.7% of the shot), in `dl.grid in region "Details"` |
| `assets-bulk-selection` | changed 4 of 4 | desktop: 628–2637 px, area 186×26 at 324,33 (4.3% of the shot), in `div.flex in region "Bulk selection actions"`<br>phone: 1422–4124 px, area 275×60 at 55,71 (21.4% of the shot), in `div.flex in region "Bulk selection actions"` |

**Text changes**

`asset-detail`:

```diff
+ term: Pick / reject
+ definition:
+ group "Pick / reject":
+ button "Pick"
+ button "None" [pressed]
+ button "Reject"
```

`asset-fields`:

```diff
+ term: Pick / reject
+ definition:
+ group "Pick / reject":
+ button "Pick"
+ button "None" [pressed]
+ button "Reject"
```

`assets-bulk-selection`:

```diff
+ button "Pick / reject"
```
