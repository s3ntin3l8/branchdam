## Visual check

296 shots (78 scenes) compared: **3 changed** in 2 scene(s), 4 new, 0 removed, 289 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-grid-peek` | new 2 of 2 |  |
| `assets-grid-selected` | changed 2 of 2 | desktop: 406334–406755 px, area 807×646 at 529,109 (40.2% of the shot), in `div.absolute` |
| `assets-peek` | new 2 of 2 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `settings-places` | changed 1 of 4 | desktop: 5437 px, area 176×32 at 248,194 (0% of the shot), in `link "Tag rules" (a.block)` |

**Text changes**

`assets-grid-selected`:

```diff
- dialog "Preview of DSC01103.jpg":
- img "DSC01103.jpg"
- paragraph: DSC01103.jpg · 9/14/2026, 5:14:26 PM
- paragraph: ILCE-7RM5 · 800×533 · 14.6 KB
- paragraph: Quality 81/100 · Needs review
- link "Open":
- /url: /assets/53?ctx=%7B%22search%22%3A%22view%3Dgrid%22%2C%22params%22%3A%7B%22stack%22%3Afalse%2C%22sort%22%3A%22ca…
```

`settings-places`:

```diff
- heading "Asset list" [level=3]
- checkbox "Preview on hover" [checked]
- text: Preview on hover
- paragraph: Resting the pointer on an asset opens its preview. The preview button and the P key work either way.
```
