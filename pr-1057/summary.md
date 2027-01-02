## Visual check

240 shots (60 scenes) compared: **12 changed** in 3 scene(s), 0 new, 0 removed, 228 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-file-metadata` | changed 4 of 4 | desktop: 38–39 px, area 8×8 at 181,0 (0.1% of the shot), in `heading "Extracted Tags & EXIF (24)" (h2.text-sm)`<br>phone: 33–34 px, area 7×9 at 37,2 (0.2% of the shot), in `heading "Extracted Tags & EXIF (24)" (h2.text-sm)` |
| `asset-metadata-conflicts` | changed 4 of 4 | desktop: 1059–1146 px, area 737×700 at 38,185 (47.8% of the shot), in `cell "height" (td.py-1)`<br>phone: 33–34 px, area 7×9 at 37,338 (0% of the shot), in `heading "Extracted Tags & EXIF (24)" (h2.text-sm)` |
| `asset-video-production` | changed 4 of 4 | desktop: 41–44 px, area 15×7 at 174,0 (0.1% of the shot), in `heading "Extracted Tags & EXIF (20)" (h2.text-sm)`<br>phone: 27–28 px, area 13×8 at 31,2 (0.2% of the shot), in `heading "Extracted Tags & EXIF (20)" (h2.text-sm)` |

**Text changes**

`asset-metadata-conflicts`:

```diff
- heading "Extracted Tags & EXIF (22)" [level=2]
+ heading "Extracted Tags & EXIF (24)" [level=2]
+ row "exiftool height 800":
+ cell "exiftool"
+ cell "height"
+ cell "800"
+ row "exiftool width 1200":
+ cell "exiftool"
+ cell "width"
+ cell "1200"
```
