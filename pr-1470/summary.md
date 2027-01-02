## Visual check

428 shots (114 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 424 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-transcription` | changed 4 of 4 | desktop: 21406–26112 px, area 890×328 at 41,570 (33% of the shot), in `div.rounded-lg`<br>phone: 3867–3955 px, area 304×65 at 41,750 (6.2% of the shot), in `p.mb-2` |

**Text changes**

`settings-transcription`:

```diff
+ text: Allowed Languages from config.yaml / .env
+ paragraph: Allowed ISO 639-1 language codes (such as de, en). Empty allows any language. The first entry is the main …
+ paragraph: No entries.
+ textbox "Allowed Languages":
+ /placeholder: Add an entry
+ button "Add" [disabled]
```
