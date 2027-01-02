## Visual check

420 shots (112 scenes) compared: **6 changed** in 2 scene(s), 0 new, 0 removed, 414 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `storage-health-phones` | changed 4 of 4 | desktop: size 1184×515 → 1184×371, 162786–166752 px, area 1184×490 at 0,25 (95.1% of the shot)<br>phone: size 358×821 → 358×563, 87377–89683 px, area 358×821 at 0,0 (100% of the shot) |
| `storage-health` | changed 2 of 4 | desktop: 2235–2575 px, area 311×56 at 270,842 (1.3% of the shot), in `div.flex` |

**Text changes**

`storage-health-phones`:

```diff
- text: 4 phones paired
+ text: 2 phones paired
- heading "Demo phone" [level=3]
- paragraph: dev-45f2d226
- text: NOT REPORTED
- term: Last seen
- definition: never
- term: Last upload
- definition: never · 0 uploads
- heading "Edit suite PC" [level=3]
- paragraph: demo-edit-pc
- text: NOT REPORTED
… 4 more changed line(s)
```

`storage-health`:

```diff
- text: "HEALTHY READ-ONLY Capacity Used: 42% 60.3 GB / 144.3 GB"
- text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 60.3 GB Free Space 84.1 GB Max Concurrent Rea…
+ text: "HEALTHY READ-ONLY Capacity Used: 42% 60.1 GB / 144.3 GB"
+ text: Indexed Nodes 36 branchDAM Files 1 MB In Trash 32.2 KB Used Space 60.1 GB Free Space 84.3 GB Max Concurrent Rea…
- text: "HEALTHY Capacity Used: 42% 60.3 GB / 144.3 GB"
- text: Indexed Nodes 20 branchDAM Files 580.5 KB Used Space 60.3 GB Free Space 84.1 GB Max Concurrent Reads Unlimited
+ text: "HEALTHY Capacity Used: 42% 60.1 GB / 144.3 GB"
+ text: Indexed Nodes 20 branchDAM Files 580.5 KB Used Space 60.1 GB Free Space 84.3 GB Max Concurrent Reads Unlimited
- text: "HEALTHY Capacity Used: 42% 60.3 GB / 144.3 GB"
- text: Indexed Nodes 25 branchDAM Files 231.4 KB Used Space 60.3 GB Free Space 84.1 GB Max Concurrent Reads Unlimited
+ text: "HEALTHY Capacity Used: 42% 60.1 GB / 144.3 GB"
+ text: Indexed Nodes 25 branchDAM Files 231.4 KB Used Space 60.1 GB Free Space 84.3 GB Max Concurrent Reads Unlimited
… 15 more changed line(s)
```
