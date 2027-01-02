## Visual check

412 shots (110 scenes) compared: **10 changed** in 4 scene(s), 2 new, 0 removed, 400 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-appearance` | changed 2 of 4 | desktop: size 984×790 → 984×840, 49200 px, area 984×50 at 0,790 (6% of the shot), in `div[data-testid=settings-page]` |
| `settings-filter` | new 2 of 2 |  |
| `settings-places` | changed 2 of 4 | desktop: 8645–20540 px, area 208×745 at 248,155 (12% of the shot), in `list in navigation "Settings"` / `navigation "Settings" (nav.hidden)` |
| `settings-tag-rules` | changed 2 of 4 | desktop: size 984×790 → 984×840, 49200 px, area 984×50 at 0,790 (6% of the shot), in `div[data-testid=settings-page]` |
| `storage-health-phones` | changed 4 of 4 | desktop: 197–205 px, area 57×9 at 58,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 137–142 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`settings-places`:

```diff
+ searchbox "Filter settings"
```

`storage-health-phones`:

```diff
- paragraph: dev-d2141638
+ paragraph: dev-90e91b42
```
