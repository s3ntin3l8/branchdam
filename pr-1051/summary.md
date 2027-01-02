## Visual check

240 shots (60 scenes) compared: **50 changed** in 13 scene(s), 0 new, 0 removed, 190 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality-disabled` | changed 2 of 4 | desktop: 246–330 px, area 320×71 at 0,0 (91% of the shot), in `span.inline-flex` |
| `asset-quality` | changed 4 of 4 | desktop: 38906–56123 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 3153–3188 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 29986–40450 px, area 1168×599 at 248,301 (54% of the shot), in `div.rounded-lg`<br>phone: 2790–2825 px, area 307×303 at 42,528 (28.3% of the shot), in `div.grid` |
| `assets-orphaned-companion` | changed 4 of 4 | desktop: 24792–42608 px, area 1168×575 at 248,253 (51.8% of the shot), in `div.p-6` / `div.grid`<br>phone: 3153–3188 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 28705–43638 px, area 1168×589 at 248,253 (53.1% of the shot), in `div.p-6` / `div.rounded-lg`<br>phone: 3153–3188 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-trash-empty-dialog` | changed 4 of 4 | desktop: 16162–18685 px, area 1152×575 at 248,253 (51.1% of the shot), in `div.overflow-x-auto`<br>phone: 1254–1336 px, area 89×276 at 42,549 (7.5% of the shot), in `div.grid` |
| `assets-trash` | changed 4 of 4 | desktop: 28845–39018 px, area 1168×575 at 248,253 (51.8% of the shot), in `div.rounded-lg`<br>phone: 2960–2986 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-undescribed` | changed 4 of 4 | desktop: 38481–59475 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 3152–3186 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-video-filters` | changed 4 of 4 | desktop: 43501–66449 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 3194–3245 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 27905–42504 px, area 1168×575 at 248,253 (51.8% of the shot), in `div.p-6` / `div.rounded-lg`<br>phone: 3153–3188 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |
| `assets` | changed 4 of 4 | desktop: 41178–57340 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 3259–3290 px, area 307×404 at 42,440 (37.7% of the shot), in `div.grid` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 23117–24004 px, area 1151×647 at 248,253 (57.5% of the shot), in `div.overflow-x-auto`<br>phone: 1461–1546 px, area 173×276 at 42,549 (14.5% of the shot), in `div.grid` |
| `smart-search` | changed 4 of 4 | desktop: 37326–56842 px, area 1168×647 at 248,253 (58.3% of the shot), in `div.overflow-x-auto`<br>phone: 3153–3188 px, area 307×369 at 42,456 (34.4% of the shot), in `div.grid` |

**Text changes**

`asset-quality`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-collection-edit`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-orphaned-companion`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-transcript-match`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-trash-empty-dialog`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-trash`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-undescribed`:

```diff
+ text: Type
+ group "Type":
+ button "All" [pressed]
+ button "Photos"
+ button "Videos"
+ button "Audio"
```

`assets-video-filters`:

```diff
+ text: Type
+ group "Type":
+ button "All"
+ button "Photos"
+ button "Videos" [pressed]
+ button "Audio"
+ text: Min length
+ textbox "Min length":
+ /placeholder: e.g. 30s
+ text: Max length
+ textbox "Max length":
+ /placeholder: e.g. 1:30
```

4 more text change(s) in `summary.json` (`text`).
