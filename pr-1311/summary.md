## Visual check

374 shots (100 scenes) compared: **8 changed** in 2 scene(s), 0 new, 0 removed, 366 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-detail-trash-dialog` | changed 4 of 4 | desktop: 14800–40838 px, area 448×294 at 496,303 (10.2% of the shot), in `div.text-xs in dialog "Trash Asset"` / `dialog "Trash Asset" (div.w-full)`<br>phone: 14669–34264 px, area 358×314 at 16,265 (24.7% of the shot), in `listitem "OCR OCR engine returned HTTP 500: could…" (li.flex)` / `dialog "Trash Asset" (div.w-full)` |
| `storage-health-phones` | changed 4 of 4 | desktop: 231–235 px, area 58×9 at 58,428 (0.1% of the shot), in `p.text-xs in region "Phones"`<br>phone: 159–166 px, area 56×9 at 59,620 (0.2% of the shot), in `p.text-xs in region "Phones"` |

**Text changes**

`asset-detail-trash-dialog`:

```diff
+ checkbox "Also remove from my devices Phones ask before deleting. The desktop app removes only its local edit copy."
+ text: Also remove from my devices Phones ask before deleting. The desktop app removes only its local edit copy.
```

`storage-health-phones`:

```diff
- paragraph: dev-4f883da6
+ paragraph: dev-949dda21
```
