## Visual check

204 shots (51 scenes) compared: **12 changed** in 4 scene(s), 0 new, 0 removed, 192 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-capture-clock` | changed 2 of 4 | phone: size 390×794 → 390×797, 1170 px, area 390×3 at 0,794 (0.4% of the shot), in `div.space-y-6` |
| `asset-detail` | changed 4 of 4 | desktop: 27712–46301 px, area 1168×736 at 248,148 (66.3% of the shot), in `main (main.min-w-0)`<br>phone: size 390×974 → 390×1086, 53273–54933 px, area 390×843 at 0,243 (77.6% of the shot), in `section.space-y-4` |
| `asset-duplicate-copies` | changed 4 of 4 | desktop: 23732–40013 px, area 1168×642 at 248,258 (57.9% of the shot), in `main (main.min-w-0)`<br>phone: size 390×1084 → 390×1196, 51851–53494 px, area 390×843 at 0,353 (70.5% of the shot), in `section.space-y-4` |
| `asset-metadata-conflicts` | changed 2 of 4 | phone: size 390×945 → 390×1057, 43680 px, area 390×112 at 0,945 (10.6% of the shot), in `row "exiftool EXIF:LensModel FE 24-70mm F2.8…"` |

**Text changes**

`asset-detail`:

```diff
+ region "Processing":
+ heading "Processing" [level=2]
+ list:
+ listitem: Faces done
+ listitem: Search done
+ listitem: Transcript n/a
+ listitem:
+ link "OCR failed":
+ /url: /processing
+ listitem: Summary n/a
```

`asset-duplicate-copies`:

```diff
+ region "Processing":
+ heading "Processing" [level=2]
+ list:
+ listitem: Faces done
+ listitem: Search done
+ listitem: Transcript n/a
+ listitem:
+ link "OCR failed":
+ /url: /processing
+ listitem: Summary n/a
```
