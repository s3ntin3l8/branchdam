## Visual check

300 shots (79 scenes) compared: **18 changed** in 8 scene(s), 4 new, 0 removed, 278 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-days` | changed 2 of 2 | desktop: 22707–32054 px, area 1168×552 at 248,0 (49.7% of the shot), in `div.sticky` / `div.pointer-events-auto` |
| `assets-grid-mobile` | changed 2 of 2 | phone: 9184–15525 px, area 342×80 at 24,53 (8.3% of the shot), in `div.sticky` / `div.pointer-events-auto` |
| `assets-grid-peek` | changed 2 of 2 | desktop: 448701–450778 px, area 1168×900 at 248,0 (81.1% of the shot), in `div.absolute` |
| `assets-grid-place` | changed 2 of 2 | desktop: 12178–24179 px, area 1168×80 at 248,0 (7.2% of the shot), in `div.sticky` / `div.pointer-events-auto` |
| `assets-grid-scrolled` | new 4 of 4 |  |
| `assets-grid-selected` | changed 2 of 2 | desktop: 503832–516193 px, area 1170×900 at 246,0 (81.3% of the shot), in `div.absolute` |
| `assets-grid` | changed 2 of 2 | desktop: 22705–32055 px, area 1168×552 at 248,0 (49.7% of the shot), in `div.sticky` / `div.pointer-events-auto` |
| `assets-peek` | changed 2 of 2 | desktop: 412219–436614 px, area 1168×900 at 248,0 (81.1% of the shot) |
| `assets-stack-expanded` | changed 4 of 4 | desktop: 109276–181807 px, area 1168×900 at 248,0 (81.1% of the shot)<br>phone: 42578–67783 px, area 342×791 at 24,53 (82.2% of the shot), in `div.space-y-6` |

**Text changes**

`assets-grid-days`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
+ button "Grid" [pressed]
+ button "Filters"
```

`assets-grid-mobile`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ button "Filters"
```

`assets-grid-peek`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
+ button "Grid" [pressed]
+ button "Filters"
```

`assets-grid-place`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort" [disabled]:
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
+ button "Grid" [pressed]
+ button "Filters"
```

`assets-grid-selected`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
+ button "Grid" [pressed]
+ button "Filters"
```

`assets-grid` (desktop dark):

```diff
- /url: /assets?view=grid
+ /url: /assets
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
… 2 more changed line(s)
```

`assets-grid` (desktop light):

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Captured (newest)" [selected]
+ option "Captured (oldest)"
+ group "View":
+ button "Table"
+ button "Grid" [pressed]
+ button "Filters"
```

`assets-peek`:

```diff
+ region "Filter toolbar":
+ search "Toolbar search":
+ text: Search
+ searchbox "Search"
+ text: Sort
+ combobox "Sort":
+ option "Newest first" [selected]
+ option "Relevance"
+ option "File name (A-Z)"
+ option "File name (Z-A)"
+ option "Indexed (newest)"
+ option "Indexed (oldest)"
… 23 more changed line(s)
```

2 more text change(s) in `summary.json` (`text`).
