## Visual check

220 shots (55 scenes) compared: **8 changed** in 2 scene(s), 0 new, 0 removed, 212 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-faces` | changed 4 of 4 | desktop: size 1016×248 → 1016×270, 24725–24905 px, area 1016×93 at 0,177 (34.4% of the shot), in `div.min-w-0`<br>phone: size 390×248 → 390×324, 29739–31456 px, area 390×147 at 0,177 (45.4% of the shot), in `region "Face recognition status" (section.mb-4)` |
| `settings-places` | changed 4 of 4 | desktop: size 1440×11907 → 1440×11929, 31680 px, area 1440×22 at 0,11907 (0.2% of the shot)<br>phone: size 390×14824 → 390×14900, 29640 px, area 390×76 at 0,14824 (0.5% of the shot) |

**Text changes**

`settings-faces`:

```diff
+ button "Re-match faces"
+ paragraph: Rescan re-reads files; re-match only re-sorts the faces already found.
```

`settings-places`:

```diff
- paragraph: "UI build: 8ab2f56"
+ paragraph: "UI build: ff81030"
+ button "Re-match faces"
+ paragraph: Rescan re-reads files; re-match only re-sorts the faces already found.
```
