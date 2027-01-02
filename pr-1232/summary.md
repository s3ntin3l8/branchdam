## Visual check

336 shots (90 scenes) compared: **8 changed** in 2 scene(s), 0 new, 0 removed, 328 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-places` | changed 4 of 4 | desktop: size 1440×13043 → 1440×13087, 63360 px, area 1440×44 at 0,13043 (0.3% of the shot)<br>phone: size 390×16346 → 390×16438, 35880 px, area 390×92 at 0,16346 (0.6% of the shot) |
| `settings-thumbnail-luts` | changed 4 of 4 | desktop: size 982×193 → 982×299, 107282–107659 px, area 982×225 at 0,74 (75.3% of the shot), in `div.space-y-4 in region "Color LUTs"`<br>phone: size 356×241 → 356×453, 75768–75849 px, area 356×304 at 0,149 (67.1% of the shot), in `div.space-y-4 in region "Color LUTs"` |

**Text changes**

`settings-places`:

```diff
+ paragraph: A camera LUT overrides the default LUT for that camera. Thumbnails and preview clips are regenerated in th…
```

`settings-thumbnail-luts`:

```diff
+ paragraph: A camera LUT overrides the default LUT for that camera. Thumbnails and preview clips are regenerated in th…
+ text: Osmo Pocket 3 1 clip · osmo-pocket-3-dlog-m.cube · 2026-10-15
+ button "Replace LUT for D-Log M on Osmo Pocket 3": Replace
+ button "Remove LUT for D-Log M on Osmo Pocket 3; the camera falls back to the default LUT": Remove
```
