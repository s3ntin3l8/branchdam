## Visual check

196 shots (49 scenes) compared: **4 changed** in 1 scene(s), 4 new, 0 removed, 188 identical.

> **Health gate: 2 shot(s) with new findings** (0 new console error(s), 2 new or increased serious/critical axe rule(s)): `repath.phone.dark.png`, `repath.phone.light.png`. `--fail-on-health` fails on these.

| Scene | Result | Where and what |
| --- | --- | --- |
| `repath` | new 4 of 4 | axe `scrollable-region-focusable` (serious): 0 → 1 nodes (phone dark, phone light) |
| `settings-maintenance` | changed 4 of 4 | desktop: 54909–64461 px, area 968×900 at 24,0 (95.3% of the shot), in `div.rounded-lg`<br>phone: 21797–24856 px, area 342×788 at 24,53 (81.9% of the shot), in `div.rounded-lg` |

**Text changes**

`settings-maintenance`:

```diff
+ heading "Re-organise archive" [level=3]
+ paragraph: Preview and move files in a Tier-3 master archive to match the current storage naming template.
+ text: Archive location
+ combobox "Archive location":
+ option "archive (/tmp/branchdam-demo/archive) — read-only" [selected]
+ text: Path prefix (optional)
+ textbox "Path prefix (optional)":
+ /placeholder: e.g. 2025/2025-08-10
+ button "Preview"
+ button "Apply re-path" [disabled]
+ text: Location is read-only; changes cannot be applied.
```
