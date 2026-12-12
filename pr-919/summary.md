## Visual check

192 shots (48 scenes) compared: **6 changed** in 2 scene(s), 0 new, 0 removed, 186 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-maintenance` | changed 4 of 4 | desktop: 45202–63327 px, area 968×900 at 24,0 (95.3% of the shot), in `div.rounded-lg`<br>phone: 21992–26490 px, area 342×791 at 24,53 (82.2% of the shot), in `div.rounded-lg` |
| `settings-places` | changed 2 of 4 | desktop: 11911–14753 px, area 925×107 at 465,792 (7.6% of the shot), in `p.mb-2` |

**Text changes**

`settings-maintenance`:

```diff
- paragraph: "Naming and folder path template for ingested files (e.g. {yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original…
+ paragraph: "The ingest path template accepts {yyyy}, {mm}, {dd}, {hh}, {min}, {ss} (UTC), {camera_make}, {camera_mode…
```

`settings-places`:

```diff
- paragraph: "UI build: c1dd940"
+ paragraph: "UI build: 36bb8c6"
- paragraph: "Naming and folder path template for ingested files (e.g. {yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original…
+ paragraph: "The ingest path template accepts {yyyy}, {mm}, {dd}, {hh}, {min}, {ss} (UTC), {camera_make}, {camera_mode…
```
