## Visual check

280 shots (74 scenes) compared: **13 changed** in 5 scene(s), 4 new, 0 removed, 263 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-detail-stepping` | new 4 of 4 |  |
| `asset-detail` | changed 4 of 4 | desktop: 46998–71341 px, area 1168×876 at 248,24 (78.9% of the shot), in `div.space-y-6`<br>phone: size 390×1086 → 390×1165, 60806–66469 px, area 390×1088 at 0,77 (93.4% of the shot), in `main (main.min-w-0)` / `div.space-y-6` |
| `asset-duplicate-copies` | changed 4 of 4 | desktop: 44302–68398 px, area 1168×876 at 248,24 (78.9% of the shot), in `div.space-y-6`<br>phone: size 390×1196 → 390×1275, 60252–67737 px, area 390×1198 at 0,77 (94% of the shot), in `main (main.min-w-0)` / `div.space-y-6` |
| `asset-metadata-conflicts` | changed 2 of 4 | phone: size 390×1057 → 390×1062, 1950 px, area 390×5 at 0,1057 (0.5% of the shot), in `cell "EXIF:SerialNumber" (td.py-1)` |
| `asset-people` | changed 2 of 4 | desktop: size 1216×261 → 1216×285, 29184 px, area 1216×24 at 0,261 (8.4% of the shot), in `div#root` |
| `settings-places` | changed 1 of 4 | desktop: 121 px, area 55×14 at 261,204 (0% of the shot), in `link "Tag rules" (a.block)` |

**Text changes**

`asset-detail`:

```diff
+ navigation "List navigation":
+ link "Back to list":
+ /url: /assets?q=DSC01101.ARW&page=1
+ button "← Previous" [disabled]
+ text: 1 of 1
+ button "Next →" [disabled]
+ paragraph: "Keyboard shortcuts: ← → step · 0–5 rate"
```

`asset-duplicate-copies`:

```diff
+ navigation "List navigation":
+ link "Back to list":
+ /url: /assets?q=DSC01101.ARW&page=1
+ button "← Previous" [disabled]
+ text: 1 of 1
+ button "Next →" [disabled]
+ paragraph: "Keyboard shortcuts: ← → step · 0–5 rate"
```

`settings-places`:

```diff
- paragraph: "UI build: eedf1ae9"
+ paragraph: "UI build: ac463613"
```
