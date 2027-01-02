## Visual check

494 shots (136 scenes) compared: **20 changed** in 5 scene(s), 0 new, 0 removed, 474 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-flight-path-terrain` | changed 4 of 4 | desktop: 626–657 px, area 121×12 at 151,83 (0.4% of the shot), in `span.inline-flex`<br>phone: 445–451 px, area 120×12 at 152,83 (1.1% of the shot), in `span.inline-flex` |
| `asset-flight-path-vector` | changed 4 of 4 | desktop: 626–657 px, area 121×12 at 151,83 (0.4% of the shot), in `span.inline-flex`<br>phone: 445–451 px, area 120×12 at 152,83 (1.1% of the shot), in `span.inline-flex` |
| `asset-flight-path` | changed 4 of 4 | desktop: 626–657 px, area 121×12 at 151,83 (0.4% of the shot), in `span.inline-flex`<br>phone: 445–451 px, area 120×12 at 152,83 (1.1% of the shot), in `span.inline-flex` |
| `asset-location-estimated` | changed 4 of 4 | desktop: size 1200×312 → 1200×318, 21323–23907 px, area 1200×302 at 0,16 (95% of the shot), in `div.space-y-2`<br>phone: size 374×312 → 374×346, 29885–30489 px, area 374×330 at 0,16 (95.4% of the shot), in `img (img.leaflet-tile) in region "Location map"` |
| `asset-location-pick` | changed 4 of 4 | desktop: 626–657 px, area 121×12 at 151,77 (0.1% of the shot), in `span.inline-flex`<br>phone: 445–451 px, area 120×12 at 152,77 (0.5% of the shot), in `span.inline-flex` |

**Text changes**

`asset-flight-path-terrain`:

```diff
- text: 64.1466, -21.9426 From DJI flight log
+ text: 64.1466, -21.9426 GPS from DJI flight log
```

`asset-flight-path-vector`:

```diff
- text: 64.1466, -21.9426 From DJI flight log
+ text: 64.1466, -21.9426 GPS from DJI flight log
```

`asset-flight-path`:

```diff
- text: 64.1466, -21.9426 From DJI flight log
+ text: 64.1466, -21.9426 GPS from DJI flight log
```

`asset-location-estimated`:

```diff
- button "Clear manual location"
+ button "Clear estimated location"
- text: 46.5405, 12.1357 Set manually
+ text: 46.5405, 12.1357 Estimated Between
+ 'link "asset #14"':
+ /url: /assets/14
+ text: and
+ 'link "asset #16"':
+ /url: /assets/16
```

`asset-location-pick`:

```diff
- text: 64.1466, -21.9426 From DJI flight log
+ text: 64.1466, -21.9426 GPS from DJI flight log
```
