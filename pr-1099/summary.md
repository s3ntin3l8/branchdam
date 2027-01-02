## Visual check

272 shots (72 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 268 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-places` | changed 4 of 4 | desktop: size 1440×11969 → 1440×12312, 493920 px, area 1440×343 at 0,11969 (2.8% of the shot)<br>phone: size 390×15040 → 390×15455, 161850 px, area 390×415 at 0,15040 (2.7% of the shot) |

**Text changes**

`settings-places`:

```diff
- paragraph: "UI build: e4bd1278"
+ paragraph: "UI build: 41af222a"
+ text: Preview Clips from config.yaml / .env
+ paragraph: Generates a 6-second low-resolution clip for each video without a proxy, about 0.5 MB each. Needs thumbnai…
+ switch "Preview Clips" [checked]
+ text: Preview Clip Workers from config.yaml / .env
+ paragraph: Videos transcoded at once, 1-4.
+ spinbutton "Preview Clip Workers": "1"
+ region "Thumbnail status":
+ heading "Thumbnail status" [level=3]
+ term: Thumbnails
+ definition: 0 pending · 74 ready · 6 unsupported · 0 failed
… 2 more changed line(s)
```
