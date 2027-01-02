## Visual check

502 shots (138 scenes) compared: **8 changed** in 2 scene(s), 4 new, 0 removed, 490 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `people-same` | new 4 of 4 |  |
| `people-seen-once` | changed 4 of 4 | desktop: 326–355 px, area 110×13 at 1001,43 (0.1% of the shot), in `link "Same person? (1)" (a.text-sm)`<br>phone: 39329–42252 px, area 342×557 at 24,141 (57.9% of the shot), in `listitem "1 to review Anna 3 faces Merge into… Hi…" (li[data-testid=person-1])` |
| `people` | changed 4 of 4 | desktop: 326–355 px, area 110×13 at 980,43 (0.1% of the shot), in `link "Same person? (1)" (a.text-sm)`<br>phone: 39258–42289 px, area 342×557 at 24,141 (57.9% of the shot), in `listitem "1 to review Anna 3 faces Merge into… Hi…" (li[data-testid=person-1])` |

**Text changes**

`people-seen-once`:

```diff
+ link "Same person? (1)":
+ /url: /people/same
```

`people`:

```diff
+ link "Same person? (1)":
+ /url: /people/same
```
