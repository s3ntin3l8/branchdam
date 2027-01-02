## Visual check

18 shots (5 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 14 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-retention` | changed 4 of 4 | desktop: 11929–17814 px, area 936×269 at 24,519 (28.4% of the shot), in `div.rounded-lg` / `div[data-testid=field-row-retire.onReject]`<br>phone: 3927–4699 px, area 342×164 at 24,651 (17.6% of the shot), in `p.mb-2` |

**Text changes**

`settings-retention`:

```diff
+ text: When A File Is Rejected from config.yaml / .env
+ paragraph: While publishing is on, a rejected file is hidden in Immich. ignore does nothing more, review also lists i…
+ combobox "When A File Is Rejected":
+ option "ignore"
+ option "review" [selected]
+ option "trash"
+ text: When A Clip Is Used In A Film from config.yaml / .env
+ paragraph: "While publishing is on: ignore lists nothing, review lists the clip and leaves it in Immich, hide_and_rev…
+ combobox "When A Clip Is Used In A Film":
+ option "ignore"
+ option "review" [selected]
+ option "hide_and_review"
```
