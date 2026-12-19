## Visual check

320 shots (85 scenes) compared: **16 changed** in 6 scene(s), 5 new, 0 removed, 299 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-bulk-selection` | changed 4 of 4 | desktop: 1079–4119 px, area 333×26 at 416,33 (7.7% of the shot), in `div.flex in region "Bulk selection actions"`<br>phone: 2120–7437 px, area 297×60 at 41,105 (26.3% of the shot), in `div.flex in region "Bulk selection actions"` |
| `assets-bulk-text-fields` | new 4 of 4 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `assets-grid-selected` | changed 2 of 2 | desktop: 1079–4119 px, area 333×26 at 640,61 (0.7% of the shot), in `div.flex in region "Bulk selection actions"` |
| `assets-stack-expanded` | changed 2 of 4 | desktop: 105083 px, area 1149×900 at 248,0 (79.8% of the shot)<br>phone: 65454 px, area 342×791 at 24,53 (82.2% of the shot), in `div.space-y-6` |
| `audit-queue` | new 1 of 4 |  |
| `collections-add-dialog` | changed 2 of 4 | phone: 367–675 px, area 340×219 at 24,0 (83.7% of the shot), in `div.space-y-6` / `div#root` |
| `collections-matching-selection` | changed 4 of 4 | desktop: 2420–5127 px, area 659×26 at 303,61 (11.7% of the shot), in `div.flex in region "Bulk selection actions"`<br>phone: 2199–5750 px, area 283×94 at 41,123 (27.3% of the shot), in `div.flex in region "Bulk selection actions"` |
| `settings-places` | changed 2 of 4 | desktop: 121–5437 px, area 176×32 at 248,194 (0% of the shot), in `link "Tag rules" (a.block)` |

**Text changes**

`assets-bulk-selection`:

```diff
+ button "Edit text fields"
```

`assets-grid-selected` (desktop dark):

```diff
- /url: /assets?view=grid
+ /url: /assets
+ button "Edit text fields"
```

`assets-grid-selected` (desktop light):

```diff
+ button "Edit text fields"
```

`collections-matching-selection`:

```diff
+ button "Edit text fields" [disabled]
```
