## Visual check

438 shots (122 scenes) compared: **4 changed** in 1 scene(s), 0 new, 0 removed, 434 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `storage-health` | changed 4 of 4 | desktop: 127553–145075 px, area 1168×482 at 248,418 (43.4% of the shot), in `div.grid`<br>phone: 3769–7650 px, area 342×119 at 24,725 (12.4% of the shot), in `div.rounded` |

**Text changes**

`storage-health`:

```diff
- text: "HEALTHY READ-ONLY Capacity Used: 44% 63.9 GB / 144.3 GB"
- text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 63.9 GB Free Space 80.5 GB Max Concurrent Rea…
+ text: "HEALTHY READ-ONLY Capacity Used: 44% 63.7 GB / 144.3 GB"
+ text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 63.7 GB Free Space 80.6 GB Max Concurrent Rea…
+ paragraph: 37 directories not watched (raise fs.inotify.max_user_watches)
- text: "HEALTHY Capacity Used: 44% 63.9 GB / 144.3 GB"
- text: Indexed Nodes 20 branchDAM Files 580.5 KB Used Space 63.9 GB Free Space 80.5 GB Max Concurrent Reads Unlimited
+ text: "HEALTHY Capacity Used: 44% 63.7 GB / 144.3 GB"
+ text: Indexed Nodes 20 branchDAM Files 580.5 KB Used Space 63.7 GB Free Space 80.6 GB Max Concurrent Reads Unlimited
- text: "HEALTHY Capacity Used: 44% 63.9 GB / 144.3 GB"
- text: Indexed Nodes 25 branchDAM Files 231.4 KB Used Space 63.9 GB Free Space 80.5 GB Max Concurrent Reads Unlimited
+ text: "HEALTHY Capacity Used: 44% 63.7 GB / 144.3 GB"
… 3 more changed line(s)
```
