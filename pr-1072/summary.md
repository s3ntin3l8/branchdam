## Visual check

220 shots (58 scenes) compared: **10 changed** in 5 scene(s), 2 new, 0 removed, 208 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-days` | new 2 of 2 |  |
| `assets-grid-mobile` | changed 2 of 2 | phone: 217598–226297 px, area 342×791 at 24,53 (82.2% of the shot), in `region "Mon, Sep 14, 2026" (section.absolute)` |
| `assets-grid-place` | changed 2 of 2 | desktop: 782755–883421 px, area 1168×900 at 248,0 (81.1% of the shot), in `region "Cortina d'Ampezzo, Italy" (section.absolute)` |
| `assets-grid-search` | changed 2 of 2 | desktop: 3342–4558 px, area 541×47 at 638,176 (2% of the shot), in `div.flex` |
| `assets-grid-selected` | changed 2 of 2 | desktop: 742564–783836 px, area 1170×834 at 246,66 (75.3% of the shot), in `region "Mon, Sep 14, 2026" (section.absolute)` |
| `assets-grid` | changed 2 of 2 | desktop: 796999–816994 px, area 1168×900 at 248,0 (81.1% of the shot), in `region "Mon, Sep 14, 2026" (section.absolute)` |

**Text changes**

`assets-grid-mobile`:

```diff
- option "Newest first" [selected]
- option "Relevance"
- option "Name (A-Z)"
- option "Name (Z-A)"
- option "Indexed (newest)"
- option "Indexed (oldest)"
- option "Captured (newest)"
+ option "Captured (newest)" [selected]
- option "Best quality first"
+ text: Sections
+ combobox "Sections":
+ option "Day" [selected]
… 261 more changed line(s)
```

`assets-grid-place`:

```diff
- combobox "Sort":
- option "Newest first" [selected]
- option "Relevance"
- option "Name (A-Z)"
- option "Name (Z-A)"
- option "Indexed (newest)"
- option "Indexed (oldest)"
- option "Captured (newest)"
+ combobox "Sort" [disabled]:
+ option "Captured (newest)" [selected]
- option "Best quality first"
+ text: Each section is ordered newest capture first Sections
… 251 more changed line(s)
```

`assets-grid-search`:

```diff
+ text: Sections
+ combobox "Sections" [disabled]:
+ option "Day"
+ option "Month"
+ option "Year"
+ option "Place"
+ option "Camera"
+ option "None" [selected]
+ text: Sections are off while results are ordered by relevance
```

`assets-grid-selected`:

```diff
- option "Newest first" [selected]
- option "Relevance"
- option "Name (A-Z)"
- option "Name (Z-A)"
- option "Indexed (newest)"
- option "Indexed (oldest)"
- option "Captured (newest)"
+ option "Captured (newest)" [selected]
- option "Best quality first"
+ text: Sections
+ combobox "Sections":
+ option "Day" [selected]
… 267 more changed line(s)
```

`assets-grid`:

```diff
- option "Newest first" [selected]
- option "Relevance"
- option "Name (A-Z)"
- option "Name (Z-A)"
- option "Indexed (newest)"
- option "Indexed (oldest)"
- option "Captured (newest)"
+ option "Captured (newest)" [selected]
- option "Best quality first"
+ text: Sections
+ combobox "Sections":
+ option "Day" [selected]
… 251 more changed line(s)
```
