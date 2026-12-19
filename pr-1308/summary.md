## Visual check

370 shots (99 scenes) compared: **12 changed** in 3 scene(s), 0 new, 0 removed, 358 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-flight-path-vector` | changed 4 of 4 | desktop: 4422 px, area 645×164 at 538,135 (27.2% of the shot), in `region "Flight path map" (div.h-full)`<br>phone: 4397 px, area 234×164 at 123,135 (30.2% of the shot), in `region "Flight path map" (div.h-full)` |
| `settings-map` | changed 4 of 4 | desktop: 3282–3351 px, area 747×12 at 195,576 (0.9% of the shot), in `p.mb-2`<br>phone: size 390×1035 → 390×1043, 33779–36547 px, area 390×990 at 0,53 (94.9% of the shot), in `main (main.min-w-0)` |
| `storage-health-phones` | changed 4 of 4 | desktop: 203–209 px, area 57×9 at 58,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 142–144 px, area 55×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`asset-flight-path-vector`:

```diff
- img
- link "Leaflet":
- /url: https://leafletjs.com
- text: © OpenStreetMap contributors
+ region "Map"
+ group:
+ link "MapLibre":
+ /url: https://maplibre.org/
```

`settings-map`:

```diff
- paragraph: "`vector` draws the Map page with MapLibre GL (tilted 3D buildings) from the style below; browsers without…
+ paragraph: "`vector` draws the Map page, the flight path and the location maps with MapLibre GL (tilted 3D buildings)…
```

`storage-health-phones`:

```diff
- paragraph: dev-9177c68c
+ paragraph: dev-ff2d5fed
```
