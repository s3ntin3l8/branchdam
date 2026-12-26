## Visual check

208 shots (52 scenes) compared: **12 changed** in 3 scene(s), 0 new, 0 removed, 196 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-flight-path` | changed 4 of 4 | desktop: size 1200×112 → 1200×324, 228055–228269 px, area 1200×215 at 0,109 (66.4% of the shot), in `region "Flight path map" (div.isolate)`<br>phone: size 374×112 → 374×340, 76516–76754 px, area 374×231 at 0,109 (67.9% of the shot), in `img (img.leaflet-tile) in region "Flight path map"` |
| `map-track` | changed 4 of 4 | desktop: 141 px, area 240×273 at 710,364 (5.1% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"`<br>phone: 2253 px, area 240×285 at 73,373 (20.8% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` |
| `map` | changed 4 of 4 | desktop: 107 px, area 19×20 at 760,280 (0% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"`<br>phone: 107 px, area 19×20 at 123,279 (0.1% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` |

**Text changes**

`asset-flight-path`:

```diff
+ region "Flight path map":
+ img
+ link "Leaflet":
+ /url: https://leafletjs.com
+ text: © OpenStreetMap contributors
+ paragraph: Flight distance 177 m Max altitude 42.0 m above takeoff
```
