## Visual check

366 shots (98 scenes) compared: **8 changed** in 2 scene(s), 4 new, 0 removed, 354 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `companion-pairings` | new 4 of 4 |  |
| `settings-places` | changed 4 of 4 | desktop: size 1440×13240 → 1440×13135, 151200 px, area 1440×105 at 0,13135 (0.8% of the shot)<br>phone: size 390×16767 → 390×16618, 58110 px, area 390×149 at 0,16618 (0.9% of the shot) |
| `storage-health-phones` | changed 4 of 4 | desktop: 258–273 px, area 57×9 at 58,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 180–184 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`settings-places`:

```diff
- text: Trash on device deletion from config.yaml / .env
- paragraph: Allow a device deletion to trash the server asset and linked exports. Off by default to preserve backups.
- switch "Trash on device deletion"
```

`storage-health-phones`:

```diff
- paragraph: dev-ddacfc09
+ paragraph: dev-f434081e
```
