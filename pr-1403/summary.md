## Visual check

18 shots (5 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 14 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `audit-queue-locations` | changed 4 of 4 | desktop: 690–3361 px, area 115×47 at 381,162 (0.4% of the shot), in `combobox (select#location-state) in tabpanel "Locations"`<br>phone: 542–3289 px, area 115×47 at 157,235 (1.6% of the shot), in `combobox (select#location-state) in tabpanel "Locations"` |

**Text changes**

`audit-queue-locations`:

```diff
+ text: Show
+ combobox "Show":
+ option "Needs review" [selected]
+ option "Reviewed"
+ option "All"
```
