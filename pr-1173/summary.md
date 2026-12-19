## Visual check

320 shots (85 scenes) compared: **25 changed** in 7 scene(s), 0 new, 0 removed, 295 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `collections-new` | changed 4 of 4 | desktop: 3294–3405 px, area 822×40 at 266,220 (2.5% of the shot), in `list (ul.grid)`<br>phone: 2501–2639 px, area 277×138 at 42,585 (11.6% of the shot), in `listitem "Dolomites trip Dolomites Basecamp 12 as…" (li[data-testid=collection-2])` |
| `collections` | changed 4 of 4 | desktop: 4788–5081 px, area 823×40 at 266,220 (2.5% of the shot), in `list (ul.grid)`<br>phone: 9507–11092 px, area 342×430 at 24,311 (44.7% of the shot), in `list (ul.grid)` |
| `map-collection` | changed 4 of 4 | desktop: 2441–4550 px, area 1164×374 at 249,28 (33.6% of the shot), in `combobox (select.max-w-56)` / `main (main.min-w-0)`<br>phone: 6076–7928 px, area 340×304 at 25,113 (31.4% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` |
| `map-filtered` | changed 4 of 4 | desktop: 2320–4610 px, area 1164×374 at 249,28 (33.6% of the shot), in `combobox (select.max-w-56)` / `main (main.min-w-0)`<br>phone: 11216–14249 px, area 341×328 at 25,89 (34% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` |
| `map-track` | changed 4 of 4 | desktop: 3447–8125 px, area 1166×167 at 249,28 (15% of the shot), in `main (main.min-w-0)`<br>phone: 12172–19281 px, area 342×575 at 24,89 (59.7% of the shot), in `main (main.min-w-0)` |
| `map` | changed 4 of 4 | desktop: 2501–4791 px, area 1164×403 at 249,28 (36.2% of the shot), in `combobox (select.max-w-56)` / `main (main.min-w-0)`<br>phone: 12662–15695 px, area 341×373 at 25,89 (38.6% of the shot), in `img (img.leaflet-tile) in region "Asset locations map"` / `main (main.min-w-0)` |
| `settings-places` | changed 1 of 4 | desktop: 121 px, area 55×14 at 261,204 (0% of the shot), in `link "Tag rules" (a.block)` |

**Text changes**

`collections-new`:

```diff
+ link "Show on map":
+ /url: /map?person=Anna&collection=1
+ link "Show on map":
+ /url: /map?minQuality=80&collection=3
+ link "Show on map":
+ /url: /map?location=Dolomites+Basecamp&collection=2
```

`collections`:

```diff
+ link "Show on map":
+ /url: /map?person=Anna&collection=1
+ link "Show on map":
+ /url: /map?minQuality=80&collection=3
+ link "Show on map":
+ /url: /map?location=Dolomites+Basecamp&collection=2
```

`map-collection`:

```diff
+ text: Collection
+ combobox "Collection":
+ option "All assets"
+ option "Anna"
+ option "Best shots"
+ option "Dolomites trip" [selected]
```

`map-filtered`:

```diff
+ text: Collection
+ combobox "Collection":
+ option "All assets" [selected]
+ option "Anna"
+ option "Best shots"
+ option "Dolomites trip"
```

`map-track`:

```diff
+ text: Collection
+ combobox "Collection":
+ option "All assets" [selected]
+ option "Anna"
+ option "Best shots"
+ option "Dolomites trip"
```

`map`:

```diff
+ text: Collection
+ combobox "Collection":
+ option "All assets" [selected]
+ option "Anna"
+ option "Best shots"
+ option "Dolomites trip"
```
