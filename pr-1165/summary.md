## Visual check

316 shots (84 scenes) compared: **6 changed** in 2 scene(s), 4 new, 0 removed, 306 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-stack-expanded` | changed 2 of 4 | desktop: 105083 px, area 1149×900 at 248,0 (79.8% of the shot)<br>phone: 40216 px, area 342×791 at 24,53 (82.2% of the shot), in `div.space-y-6` |
| `settings-places` | changed 4 of 4 | desktop: size 1440×12312 → 1440×12473, 231840–231961 px, area 1440×12269 at 0,204 (98.4% of the shot)<br>phone: size 390×15455 → 390×15664, 81510 px, area 390×209 at 0,15455 (1.3% of the shot) |
| `settings-thumbnail-luts` | new 4 of 4 |  |

**Text changes**

`settings-places`:

```diff
+ region "Color LUTs":
+ heading "Color LUTs" [level=3]
+ paragraph:
+ text: LUTs are applied to generated thumbnails and preview clips only, never to the original file. Download the offic…
+ code: .cube
+ text: LUT from
+ link "DJI Downloads":
+ /url: https://www.dji.com/mobile/downloads/softwares/dlog-m-to-rec709-lut
+ text: .
+ text: D-Log M LUT No LUT uploaded
+ button "Upload"
```
