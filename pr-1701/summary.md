## Visual check

446 shots (124 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 442 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `processing` | changed 4 of 4 | desktop: 15232–29167 px, area 1168×793 at 248,57 (71.5% of the shot), in `region "Failed items" (div.relative)`<br>phone: 5454–12230 px, area 342×723 at 24,110 (75.1% of the shot), in `region "Failed items (2)" (section.space-y-3)` / `region "Failed items" (div.relative)` |

**Text changes**

`processing`:

```diff
- paragraph: Background processing per worker, and the files that failed.
+ paragraph: Background processing per worker, and the items that failed.
- region "Failed items (1)":
- heading "Failed items (1)" [level=2]
+ 'row "Agent events — — — 1 Retry all failed: Agent events"':
+ rowheader "Agent events"
+ cell "—"
+ cell "—"
+ cell "—"
+ cell "1"
+ 'cell "Retry all failed: Agent events"':
+ 'button "Retry all failed: Agent events"': Retry all
… 15 more changed line(s)
```
