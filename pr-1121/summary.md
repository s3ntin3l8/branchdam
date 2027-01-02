## Visual check

288 shots (76 scenes) compared: **53 changed** in 15 scene(s), 0 new, 0 removed, 235 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 2 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 19455–29632 px, area 342×757 at 24,87 (78.7% of the shot), in `div.rounded-lg` / `div.flex` |
| `assets-frame-set` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 16134–27494 px, area 342×757 at 24,87 (78.7% of the shot), in `div.rounded-lg` / `div.flex` |
| `assets-grid-search` | changed 2 of 2 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative` |
| `assets-orphaned-companion` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 14929–27275 px, area 342×757 at 24,87 (78.7% of the shot), in `div.rounded-lg` / `div.flex` |
| `assets-transcript-match` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 14983–26471 px, area 342×757 at 24,87 (78.7% of the shot), in `div.rounded-lg` / `div.flex` |
| `assets-trash-empty-dialog` | changed 4 of 4 | desktop: 926–1088 px, area 295×26 at 887,34 (0.6% of the shot), in `div.flex`<br>phone: 609–792 px, area 145×44 at 245,87 (1.9% of the shot), in `div.flex` |
| `assets-trash` | changed 4 of 4 | desktop: 1456–5039 px, area 296×26 at 887,34 (0.6% of the shot), in `div.flex`<br>phone: 1129–3909 px, area 156×58 at 234,79 (2.7% of the shot), in `button "Save as collection" (button.text-xs)` / `div.flex` |
| `assets-undescribed` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 16931–25654 px, area 342×757 at 24,87 (78.7% of the shot), in `div.flex` |
| `assets-video-filters` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 16723–26584 px, area 342×757 at 24,87 (78.7% of the shot), in `div.flex` |
| `assets-with-metadata-conflicts` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 17312–26185 px, area 342×757 at 24,87 (78.7% of the shot), in `div.flex` |
| `map-filtered` | changed 4 of 4 | desktop: 1175–1237 px, area 995×400 at 300,30 (30.7% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"`<br>phone: 1173–1234 px, area 169×346 at 76,83 (17.8% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` |
| `settings-places` | changed 1 of 4 | desktop: 121 px, area 55×14 at 261,204 (0% of the shot), in `link "Tag rules" (a.block)` |
| `smart-search-save-collection` | changed 4 of 4 | desktop: 504–542 px, area 189×12 at 993,42 (0.2% of the shot), in `div.relative`<br>phone: 6861–7203 px, area 342×757 at 24,87 (78.7% of the shot), in `main (main.min-w-0)` |
| `smart-search` | changed 4 of 4 | desktop: 950–3079 px, area 202×26 at 981,34 (0.4% of the shot), in `div.relative`<br>phone: 15762–27351 px, area 342×757 at 24,87 (78.7% of the shot), in `div.rounded-lg` / `div.flex` |

**Text changes**

`asset-quality` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?sort=quality&minQuality=80
+ link "Show on map":
+ /url: /map?minQuality=80
```

`asset-quality` (desktop light):

```diff
+ link "Show on map":
+ /url: /map?minQuality=80
```

`assets-collection-edit`:

```diff
+ link "Show on map":
+ /url: /map?collection=2&location=Dolomites+Basecamp
```

`assets-frame-set`:

```diff
+ link "Show on map":
+ /url: /map?q=framesets
```

`assets-grid-search`:

```diff
- /url: /assets
+ /url: /assets?view=grid&q=Gondel
+ link "Show on map":
+ /url: /map?q=Gondel
```

`assets-orphaned-companion`:

```diff
+ link "Show on map":
+ /url: /map?q=DSC01305.ARW.xmp
```

`assets-transcript-match` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?q=Gondel
+ link "Show on map":
+ /url: /map?q=Gondel
```

`assets-transcript-match` (desktop light, phone dark, phone light):

```diff
+ link "Show on map":
+ /url: /map?q=Gondel
```

11 more text change(s) in `summary.json` (`text`).
