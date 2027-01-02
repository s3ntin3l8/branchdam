## Visual check

352 shots (94 scenes) compared: **4 changed** in 1 scene(s), 4 new, 0 removed, 344 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `map-vector` | new 4 of 4 |  |
| `settings-map` | changed 4 of 4 | desktop: size 1016×733 → 1016×940, 256736–260486 px, area 1016×937 at 0,3 (99.7% of the shot), in `div.rounded-lg`<br>phone: size 390×861 → 390×1035, 98618–101570 px, area 390×1035 at 0,0 (100% of the shot), in `div.rounded-lg` |

**Text changes**

`settings-map`:

```diff
+ text: Map renderer from config.yaml / .env
+ paragraph: "`vector` draws the Map page with MapLibre GL (tilted 3D buildings) from the style below; browsers without…
+ textbox "Map renderer": raster
+ text: Vector style URL from config.yaml / .env
+ paragraph: HTTPS URL of a MapLibre style JSON used by the vector renderer, e.g. https://tiles.openfreemap.org/styles/…
+ textbox "Vector style URL": https://tiles.openfreemap.org/styles/liberty
```
