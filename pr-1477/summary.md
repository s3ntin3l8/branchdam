## Visual check

428 shots (118 scenes) compared: **48 changed** in 22 scene(s), 2 new, 0 removed, 378 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `asset-quality` | changed 2 of 2 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-camera-pair` | changed 2 of 2 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-collection-edit-cleared` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,162 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-collection-edit` | changed 4 of 4 | desktop: 1899–1981 px, area 1116×127 at 278,162 (10.9% of the shot), in `div.flex in region "Filters"`<br>phone: 574–591 px, area 187×22 at 54,330 (1.2% of the shot), in `button "Place: Dolomites Basecamp" (button#chip-location)` |
| `assets-columns` | changed 2 of 2 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-date-popover` | changed 2 of 2 | desktop: 52–53 px, area 212×4 at 108,0 (0.9% of the shot), in `div.relative in region "Filters"` |
| `assets-edited-not-exported` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-frame-set` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-grid-search` | changed 2 of 2 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-latest-ingest` | changed 2 of 2 | desktop: 854–878 px, area 1118×101 at 276,114 (8.7% of the shot), in `div.relative in region "Filters"` |
| `assets-mobile-filter-sheet` | changed 2 of 2 | phone: 3937–4025 px, area 356×218 at 17,558 (23.6% of the shot), in `row "ⓘ NEEDS_REVIEW DSC01103.jpg 9/14/2026, …" (div.absolute)` |
| `assets-orphaned-companion` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-person-picker` | new 2 of 2 | axe `empty-table-header` (minor): 0 → 1 nodes |
| `assets-toolbar-filters` | changed 4 of 4 | desktop: 602–621 px, area 357×39 at 1036,67 (1.1% of the shot), in `row "ⓘ /tmp/branchdam-demo/exports/dolomites…" (tr.border-b)`<br>phone: 631–640 px, area 241×101 at 53,268 (7.4% of the shot), in `div.relative in region "Toolbar filter controls"` |
| `assets-transcript-match` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-trash-empty-dialog` | changed 2 of 4 | desktop: 576–594 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-trash` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-undescribed` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-video-filters` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 267,176 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets-with-metadata-conflicts` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `assets` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `smart-search-save-collection` | changed 2 of 4 | desktop: 576–594 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |
| `smart-search` | changed 2 of 4 | desktop: 854–878 px, area 357×39 at 1037,114 (1.1% of the shot), in `div.relative in region "Filters"` |

**Text changes**

`asset-quality`:

```diff
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

`assets-camera-pair`:

```diff
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

`assets-collection-edit-cleared`:

```diff
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

`assets-collection-edit` (desktop dark, desktop light):

```diff
- text: Location
- combobox "Location":
- option "Any Location"
+ text: Place
+ button "Place Dolomites Basecamp": Dolomites Basecamp
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
- 'button "Location: Dolomites Basecamp"'
+ 'button "Place: Dolomites Basecamp"'
```

`assets-collection-edit` (phone dark, phone light):

```diff
- 'button "Location: Dolomites Basecamp"'
+ 'button "Place: Dolomites Basecamp"'
```

`assets-columns`:

```diff
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

`assets-edited-not-exported` (desktop dark):

```diff
- /url: /assets
+ /url: /assets?editedNotExported=true
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

`assets-edited-not-exported` (desktop light):

```diff
- text: Location
- combobox "Location":
- option "Any Location" [selected]
+ text: Place
+ button "Place Any place": Any place
- combobox "Person":
- option "All people" [selected]
- option "Anna (3)"
- option "Ben (2)"
+ button "Person All people": All people
```

19 more text change(s) in `summary.json` (`text`).
