## Visual check

318 shots (85 scenes) compared: **2 changed** in 1 scene(s), 0 new, 0 removed, 316 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-person` | changed 2 of 2 | desktop: 692028–694115 px, area 1168×883 at 248,17 (79.6% of the shot), in `div.absolute` |

**Text changes**

`assets-grid-person` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?view=grid&sections=person
- combobox "Sort":
+ combobox "Sort" [disabled]:
- text: Sections
+ text: Each section is ordered newest capture first Sections
- option "Day" [selected]
+ option "Day"
+ option "Person" [selected]
- combobox "Sort":
+ combobox "Sort" [disabled]:
- heading "Sun, Sep 20, 2026 · 2" [level=2]
… 149 more changed line(s)
```

`assets-grid-person` (desktop light):

```diff
- combobox "Sort":
+ combobox "Sort" [disabled]:
- text: Sections
+ text: Each section is ordered newest capture first Sections
- option "Day" [selected]
+ option "Day"
+ option "Person" [selected]
- combobox "Sort":
+ combobox "Sort" [disabled]:
- heading "Sun, Sep 20, 2026 · 2" [level=2]
- button "Select Sun, Sep 20, 2026": Select
- heading "Mon, Sep 14, 2026 · Cortina d'Ampezzo, Italy · 13" [level=2]
… 147 more changed line(s)
```
