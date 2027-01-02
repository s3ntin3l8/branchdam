## Visual check

418 shots (111 scenes) compared: **11 changed** in 5 scene(s), 4 new, 0 removed, 403 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-capture-edit` | changed 1 of 4 | desktop: size 1216×383 → 1216×359, 29184 px, area 1216×24 at 0,359 (6.3% of the shot) |
| `settings-appearance` | changed 2 of 4 | desktop: size 984×790 → 984×824, 33456 px, area 984×34 at 0,790 (4.1% of the shot), in `div[data-testid=settings-page]` |
| `settings-intelligence` | new 4 of 4 |  |
| `settings-places` | changed 2 of 4 | desktop: 4118–4216 px, area 163×443 at 261,457 (5.6% of the shot), in `navigation "Settings" (nav.hidden)` |
| `settings-tag-rules` | changed 2 of 4 | desktop: size 984×790 → 984×824, 33456 px, area 984×34 at 0,790 (4.1% of the shot), in `div[data-testid=settings-page]` |
| `storage-health-phones` | changed 4 of 4 | desktop: 229–234 px, area 56×9 at 59,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 173–179 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`settings-places`:

```diff
+ link "Overview":
+ /url: /settings/intelligence
+ listitem:
```

`storage-health-phones`:

```diff
- paragraph: dev-805084c0
+ paragraph: dev-b61fb0f4
```
