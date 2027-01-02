## Visual check

244 shots (61 scenes) compared: **60 changed** in 15 scene(s), 0 new, 0 removed, 184 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality-disabled` | changed 4 of 4 | desktop: size 320×78 → 1182×70, 62762–62764 px, area 1182×78 at 0,0 (100% of the shot), in `div.rounded-lg`<br>phone: size 356×78 → 356×70, 2900–2915 px, area 356×78 at 0,0 (100% of the shot) |
| `asset-quality` | changed 4 of 4 | desktop: 77160–110860 px, area 1168×786 at 248,114 (70.8% of the shot), in `div.overflow-x-auto` / `div.rounded-lg`<br>phone: 15891–19700 px, area 308×658 at 41,183 (61.6% of the shot), in `div.flex` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 80921–207702 px, area 1168×738 at 248,162 (66.5% of the shot), in `div.overflow-x-auto`<br>phone: 14334–32070 px, area 342×589 at 24,255 (61.2% of the shot), in `div.overflow-x-auto` / `div.flex` |
| `assets-columns` | changed 4 of 4 | desktop: 82000–169219 px, area 1168×783 at 248,114 (70.6% of the shot), in `div.overflow-x-auto`<br>phone: 20973–33457 px, area 342×677 at 24,167 (70.3% of the shot), in `div.overflow-x-auto` / `div.flex` |
| `assets-export-menu` | changed 4 of 4 | desktop: 78–85 px, area 240×122 at 0,83 (55.8% of the shot), in `textbox (input#captured-to-filter)`<br>phone: 456–735 px, area 223×122 at 0,83 (51.8% of the shot), in `div.flex` |
| `assets-orphaned-companion` | changed 4 of 4 | desktop: 44595–163886 px, area 1168×694 at 248,114 (62.5% of the shot), in `div.p-6`<br>phone: 15062–38813 px, area 342×661 at 24,183 (68.7% of the shot), in `main (main.min-w-0)` / `div.flex` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 48653–162993 px, area 1168×694 at 248,114 (62.5% of the shot), in `div.p-6`<br>phone: 15277–40927 px, area 342×661 at 24,183 (68.7% of the shot), in `div.overflow-x-auto` / `div.flex` |
| `assets-trash-empty-dialog` | changed 4 of 4 | desktop: 26504–28948 px, area 1151×694 at 248,114 (61.6% of the shot), in `div.rounded-lg`<br>phone: 3969–4214 px, area 303×658 at 42,183 (60.6% of the shot), in `region "More filters" (section#more-filters)` / `div.rounded-lg` |
| `assets-trash` | changed 4 of 4 | desktop: 60089–77042 px, area 1168×694 at 248,114 (62.5% of the shot), in `div.rounded-lg`<br>phone: 15696–19564 px, area 308×658 at 41,183 (61.6% of the shot), in `div.flex` |
| `assets-undescribed` | changed 4 of 4 | desktop: 69957–99540 px, area 1168×786 at 248,114 (70.8% of the shot), in `div.rounded-lg`<br>phone: 15864–19638 px, area 308×658 at 41,183 (61.6% of the shot), in `div.flex` |
| `assets-video-filters` | changed 4 of 4 | desktop: 79231–114081 px, area 1168×786 at 248,114 (70.8% of the shot), in `div.rounded-lg`<br>phone: 16518–21122 px, area 308×656 at 41,183 (61.4% of the shot), in `div.flex` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 60308–83164 px, area 1168×714 at 248,114 (64.3% of the shot), in `div.rounded-lg`<br>phone: 15988–19908 px, area 308×658 at 41,183 (61.6% of the shot), in `div.flex` |
| `assets` | changed 4 of 4 | desktop: 74148–190477 px, area 1168×783 at 248,114 (70.6% of the shot), in `div.overflow-x-auto`<br>phone: 17634–48869 px, area 342×677 at 24,167 (70.3% of the shot), in `div.overflow-x-auto` / `div.flex` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 34314–35026 px, area 1151×786 at 248,114 (69.8% of the shot), in `div.p-6`<br>phone: 4786–8303 px, area 342×661 at 24,183 (68.7% of the shot), in `link "/tmp/branchdam-demo/projects/dolomites/…" (a.text-sky-400)` / `div.overflow-x-auto` |
| `smart-search` | changed 4 of 4 | desktop: 68122–192040 px, area 1168×786 at 248,114 (70.8% of the shot), in `div.overflow-x-auto` / `div.p-6`<br>phone: 15688–41323 px, area 342×661 at 24,183 (68.7% of the shot), in `div.overflow-x-auto` / `div.flex` |

**Text changes**

`asset-quality-disabled`:

```diff
+ group "Active filters":
```

`asset-quality`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 30 more changed line(s)
```

`assets-collection-edit`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 120 more changed line(s)
```

`assets-columns`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 117 more changed line(s)
```

`assets-orphaned-companion`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 120 more changed line(s)
```

`assets-transcript-match`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 120 more changed line(s)
```

`assets-trash-empty-dialog`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 30 more changed line(s)
```

`assets-trash`:

```diff
- text: Filters
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
+ text: Captured from
+ textbox "Captured from"
+ text: Captured to
+ textbox "Captured to"
+ text: Location
… 30 more changed line(s)
```

6 more text change(s) in `summary.json` (`text`).
