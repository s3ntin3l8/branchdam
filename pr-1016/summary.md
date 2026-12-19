## Visual check

240 shots (60 scenes) compared: **4 changed** in 1 scene(s), 8 new, 0 removed, 228 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-collection-edit` | new 4 of 4 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `collections-new` | new 4 of 4 |  |
| `collections` | changed 4 of 4 | desktop: 7877–9151 px, area 1168×230 at 248,24 (20.7% of the shot), in `list (ul.grid)`<br>phone: 13459–16905 px, area 342×524 at 24,109 (54.4% of the shot), in `list (ul.grid)` |

**Text changes**

`collections`:

```diff
- paragraph: Saved searches that fill themselves. Save one from the asset list's filters.
+ paragraph: Saved searches that fill themselves. Create one here or save the asset list's filters.
+ button "New collection"
+ link "Edit filters":
+ /url: /assets?person=Anna&collection=1&edit=1
+ link "Edit filters":
+ /url: /assets?minQuality=80&collection=3&edit=1
+ link "Edit filters":
+ /url: /assets?location=Dolomites+Basecamp&collection=2&edit=1
```
