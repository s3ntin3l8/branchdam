## Visual check

18 shots (5 scenes) compared: **2 changed** in 1 scene(s), 0 new, 0 removed, 16 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets-video-filters` | changed 2 of 4 | desktop: 26819–45089 px, area 1168×367 at 248,533 (33.1% of the shot), in `div.space-y-6` |

**Text changes**

`assets-video-filters`:

```diff
- /url: /assets
+ /url: /assets?mediaType=video&fps=24&hdr=none
+ text: Colour profile
+ combobox "Colour profile":
+ option "Any colour profile" [selected]
+ option "Log (needs LUT)"
+ option "HLG"
+ option "Standard"
```
