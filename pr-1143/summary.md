## Visual check

300 shots (79 scenes) compared: **15 changed** in 5 scene(s), 4 new, 0 removed, 281 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-places` | changed 1 of 4 | desktop: 5437 px, area 176×32 at 248,194 (0% of the shot), in `link "Tag rules" (a.block)` |
| `storage-health-details` | new 4 of 4 |  |
| `storage-health-edit-read-only` | changed 4 of 4 | desktop: size 592×877 → 592×900, 92657–98896 px, area 592×900 at 0,0 (100% of the shot), in `div.rounded-lg`<br>phone: 19311–23728 px, area 300×770 at 29,29 (80.8% of the shot), in `div.rounded` |
| `storage-health-edit-watch-and-sweep` | changed 2 of 4 | desktop: size 592×891 → 592×900, 85817–93570 px, area 592×900 at 0,0 (100% of the shot), in `div.rounded` |
| `storage-health-edit` | changed 4 of 4 | desktop: 81737–89117 px, area 576×900 at 8,0 (97.3% of the shot), in `div.rounded`<br>phone: 262–269 px, area 243×55 at 31,29 (4.7% of the shot), in `button "Details" (button.rounded)` |
| `storage-health` | changed 4 of 4 | desktop: 122531–133062 px, area 1168×727 at 248,173 (65.5% of the shot), in `div.grid`<br>phone: 42226–50720 px, area 342×578 at 24,266 (60.1% of the shot), in `div.rounded-lg` |

**Text changes**

`storage-health-edit-read-only`:

```diff
+ button "Details"
- text: "Capacity Used: 44% 63 GB / 144.3 GB Indexed Nodes 36 Used Space 63 GB Free Space 81.4 GB Max Concurrent Reads …
+ text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Rea…
```

`storage-health-edit-watch-and-sweep`:

```diff
+ button "Details"
- text: "Capacity Used: 44% 63 GB / 144.3 GB Indexed Nodes 19 Used Space 63 GB Free Space 81.4 GB Max Concurrent Reads …
+ text: Indexed Nodes 19 branchDAM Files 565.6 KB Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Reads Unlimited
```

`storage-health-edit`:

```diff
+ button "Details"
- text: "Capacity Used: 44% 63 GB / 144.3 GB Indexed Nodes 19 Used Space 63 GB Free Space 81.4 GB Max Concurrent Reads …
+ text: Indexed Nodes 19 branchDAM Files 565.6 KB Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Reads Unlimited
```

`storage-health`:

```diff
+ button "Details"
- text: "HEALTHY READ-ONLY Capacity Used: 44% 63 GB / 144.3 GB Indexed Nodes 36 Used Space 63 GB Free Space 81.4 GB Max…
+ text: "HEALTHY READ-ONLY Capacity Used: 44% 62.8 GB / 144.3 GB"
+ text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Rea…
+ button "Details"
- text: Indexed Nodes 0
+ text: Indexed Nodes 0 branchDAM Files 0 B
+ button "Details"
- text: "HEALTHY Capacity Used: 44% 63 GB / 144.3 GB Indexed Nodes 19 Used Space 63 GB Free Space 81.4 GB Max Concurren…
+ text: "HEALTHY Capacity Used: 44% 62.8 GB / 144.3 GB"
+ text: Indexed Nodes 19 branchDAM Files 565.6 KB Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Reads Unlimited
+ button "Details"
… 3 more changed line(s)
```
