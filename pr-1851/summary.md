## Visual check

18 shots (5 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 14 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-processing` | changed 4 of 4 | desktop: 12647–13178 px, area 795×306 at 42,576 (27.5% of the shot), in `div.rounded-lg`<br>phone: 3209–3810 px, area 304×159 at 42,656 (15.2% of the shot), in `p.mb-2` |

**Text changes**

`settings-processing`:

```diff
+ text: Image Decode Memory (MB) from config.yaml / .env
+ paragraph: "Memory all image decodes may hold at once: thumbnails, perceptual hashes and analysis wait for room. A la…
+ spinbutton "Image Decode Memory (MB)": "1024"
```
