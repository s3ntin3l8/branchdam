## Visual check

410 shots (109 scenes) compared: **4 changed** in 1 scene(s), 96 new, 0 removed, 310 identical.

> **Health gate: 2 shot(s) with new findings** (0 new console error(s), 2 new or increased serious/critical axe rule(s)): `repath.phone.dark.png`, `repath.phone.light.png`. `--fail-on-health` fails on these.

| Scene | Result | Where and what |
| --- | --- | --- |
| `repath` | new 4 of 4 | axe `scrollable-region-focusable` (serious): 0 → 1 nodes (phone dark, phone light) |
| `settings-access` | new 4 of 4 |  |
| `settings-appearance` | new 4 of 4 |  |
| `settings-asset-list` | new 4 of 4 |  |
| `settings-camera-clock` | new 4 of 4 |  |
| `settings-camera-names` | new 4 of 4 |  |
| `settings-connections` | new 4 of 4 |  |
| `settings-faces` | new 4 of 4 |  |
| `settings-llm` | new 4 of 4 |  |
| `settings-maintenance` | new 4 of 4 |  |
| `settings-map-vector` | new 4 of 4 |  |
| `settings-map` | new 4 of 4 |  |
| `settings-naming-template` | new 4 of 4 |  |
| `settings-ocr` | new 4 of 4 |  |
| `settings-places` | new 4 of 4 |  |
| `settings-processing` | new 4 of 4 |  |
| `settings-retention` | new 4 of 4 |  |
| `settings-server` | new 4 of 4 |  |
| `settings-smart-search-model` | new 4 of 4 |  |
| `settings-smart-search` | new 4 of 4 |  |
| `settings-tag-rules` | new 4 of 4 |  |
| `settings-thumbnail-luts` | new 4 of 4 |  |
| `settings-transcription` | new 4 of 4 |  |
| `storage-health-phones` | changed 4 of 4 | desktop: 170–176 px, area 56×9 at 59,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 118 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |
| `tag-rules` | new 4 of 4 |  |

**Text changes**

`storage-health-phones`:

```diff
- paragraph: dev-1eb7e720
+ paragraph: dev-4de7ada8
```
