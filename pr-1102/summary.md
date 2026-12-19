## Visual check

276 shots (73 scenes) compared: **8 changed** in 2 scene(s), 4 new, 0 removed, 264 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `storage-health-edit-read-only` | changed 4 of 4 | desktop: size 560×849 → 560×900, 101587–108475 px, area 560×900 at 0,0 (100% of the shot), in `div.rounded` / `div.rounded-lg`<br>phone: 12505–13232 px, area 259×432 at 42,367 (39.1% of the shot), in `div.rounded` |
| `storage-health-edit-watch-and-sweep` | new 4 of 4 |  |
| `storage-health-edit` | changed 4 of 4 | desktop: size 560×829 → 560×900, 113530–118592 px, area 560×900 at 0,0 (100% of the shot), in `div.rounded`<br>phone: 15060–15854 px, area 270×464 at 42,333 (43.8% of the shot), in `div.rounded` |

**Text changes**

`storage-health-edit-read-only`:

```diff
- switch "Watch for changes"
+ switch "Watch for changes" [disabled]
+ paragraph: "Not used on the archive: it is never watched or swept. Run a scan to pick up changes."
- switch "Periodic sweep"
+ switch "Periodic sweep" [disabled]
+ paragraph: "Not used on the archive: it is never watched or swept. Run a scan to pick up changes."
- spinbutton "Sweep interval (seconds)": "0"
+ spinbutton "Sweep interval (seconds)" [disabled]: "0"
+ paragraph: "Not used on the archive: it is never watched or swept. Run a scan to pick up changes."
- text: "Capacity Used: 44% 62.8 GB / 144.3 GB Indexed Nodes 36 Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Re…
+ text: "Capacity Used: 43% 62.7 GB / 144.3 GB Indexed Nodes 36 Used Space 62.7 GB Free Space 81.6 GB Max Concurrent Re…
```

`storage-health-edit`:

```diff
+ paragraph: Picks up new and changed files within seconds, as they happen. Use it for local disks; it misses changes o…
+ paragraph: Checks the whole location for changes every sweep interval. Use it for network shares, where watching does…
+ paragraph: How often a periodic sweep runs. 0 uses the default of 600 (10 minutes).
- text: "Capacity Used: 44% 62.8 GB / 144.3 GB Indexed Nodes 19 Used Space 62.8 GB Free Space 81.5 GB Max Concurrent Re…
+ text: "Capacity Used: 43% 62.7 GB / 144.3 GB Indexed Nodes 19 Used Space 62.7 GB Free Space 81.6 GB Max Concurrent Re…
```
