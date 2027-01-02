## Visual check

18 shots (5 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 14 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `audit-queue-locations` | changed 4 of 4 | desktop: 333–345 px, area 70×9 at 272,189 (0% of the shot), in `combobox (select#location-sort) in tabpanel "Locations"`<br>phone: 240–259 px, area 69×9 at 48,262 (0.2% of the shot), in `combobox (select#location-sort) in tabpanel "Locations"` |

**Text changes**

`audit-queue-locations`:

```diff
- option "Confidence" [selected]
- option "Closest in time"
+ option "Newest first"
+ option "Closest in time" [selected]
```
