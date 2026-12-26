## Visual check

374 shots (100 scenes) compared: **12 changed** in 3 scene(s), 0 new, 0 removed, 362 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-flight-path-terrain` | changed 4 of 4 | desktop: 2043–2681 px, area 632×153 at 29,121 (24.9% of the shot), in `region "Flight path map" (div.h-full)`<br>phone: 2043–2681 px, area 219×153 at 29,121 (26.4% of the shot), in `region "Flight path map" (div.h-full)` |
| `settings-map` | changed 4 of 4 | desktop: size 1016×940 → 1016×1014, 146554–152581 px, area 1016×1009 at 0,5 (99.5% of the shot), in `div#root` / `div.rounded-lg`<br>phone: size 390×1043 → 390×1157, 76871–78553 px, area 390×1104 at 0,53 (95.4% of the shot), in `div.rounded-lg` |
| `storage-health-phones` | changed 4 of 4 | desktop: 200–203 px, area 56×9 at 59,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 143–146 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`asset-flight-path-terrain`:

```diff
+ button "3D" [pressed]
```

`settings-map`:

```diff
+ text: Terrain tile URL from config.yaml / .env
+ paragraph: "HTTPS raster-DEM tile URL template in Terrarium encoding, with {z}, {x} and {y} placeholders, e.g. https:…
+ textbox "Terrain tile URL": "https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png"
```

`storage-health-phones`:

```diff
- paragraph: dev-8d12c807
+ paragraph: dev-6909ac9c
```
