## Visual check

216 shots (54 scenes) compared: **10 changed** in 4 scene(s), 0 new, 4 removed, 202 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-trash-empty-dialog` | changed 4 of 4 | desktop: 10580–13248 px, area 1152×770 at 248,57 (68.4% of the shot), in `div.overflow-x-auto`<br>phone: 4756–5444 px, area 343×754 at 25,87 (78.6% of the shot), in `div.rounded-lg` |
| `assets-trash` | changed 4 of 4 | desktop: 16491–19899 px, area 1168×770 at 248,57 (69.4% of the shot), in `div.overflow-x-auto`<br>phone: 17037–24603 px, area 344×757 at 24,87 (79.1% of the shot), in `div.rounded-lg` |
| `assets-undescribed` | changed 1 of 4 | desktop: 23 px, area 6×7 at 255,58 (0% of the shot), in `p.text-xs` |
| `assets` | changed 1 of 4 | desktop: 23 px, area 6×7 at 255,58 (0% of the shot), in `p.text-xs` |
| `assets-orphaned-companion` | removed 4 of 4 |  |

**Text changes**

`assets-trash-empty-dialog`:

```diff
- paragraph: 1 total asset indexed
+ paragraph: 2 total assets indexed
+ row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp TRASHED…
+ cell "Select DSC01305.ARW.xmp":
+ checkbox "Select DSC01305.ARW.xmp"
+ cell "No thumbnail available":
+ img "No thumbnail available":
+ img
+ cell "/tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp":
+ link "/tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp":
+ /url: /assets/9
+ cell "TRASHED Orphaned"
… 11 more changed line(s)
```

`assets-trash`:

```diff
- paragraph: 1 total asset indexed
+ paragraph: 2 total assets indexed
+ row "Select DSC01305.ARW.xmp No thumbnail available /tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp TRASHED…
+ cell "Select DSC01305.ARW.xmp":
+ checkbox "Select DSC01305.ARW.xmp"
+ cell "No thumbnail available":
+ img "No thumbnail available":
+ img
+ cell "/tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp":
+ link "/tmp/branchdam-demo/archive/2026/atacama/DSC01305.ARW.xmp":
+ /url: /assets/9
+ cell "TRASHED Orphaned"
… 9 more changed line(s)
```

`assets-undescribed`:

```diff
- paragraph: 59 total assets indexed
+ paragraph: 58 total assets indexed
- text: Showing 1 to 50 of 59 items
+ text: Showing 1 to 50 of 58 items
```

`assets`:

```diff
- paragraph: 59 total assets indexed
+ paragraph: 58 total assets indexed
- text: Showing 1 to 50 of 59 items
+ text: Showing 1 to 50 of 58 items
```
