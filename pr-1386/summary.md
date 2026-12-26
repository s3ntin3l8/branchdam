## Visual check

30 shots (8 scenes) compared: **8 changed** in 2 scene(s), 0 new, 0 removed, 22 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `settings-maintenance` | changed 4 of 4 | desktop: size 1016×1642 → 1016×1468, 229593–244987 px, area 1016×1635 at 0,7 (99.6% of the shot)<br>phone: size 390×2012 → 390×1792, 109105–112172 px, area 390×1959 at 0,53 (97.4% of the shot) |
| `settings-naming-template` | changed 4 of 4 | desktop: size 982×774 → 982×773, 2257–2373 px, area 982×773 at 0,1 (99.9% of the shot), in `div.min-w-0`<br>phone: size 356×1000 → 356×999, 356 px, area 356×1 at 0,999 (0.1% of the shot) |

**Text changes**

`settings-maintenance`:

```diff
- heading "Ingest & Archive" [level=3]
+ heading "Naming" [level=3]
- text: Hash Backfill Concurrency from config.yaml / .env
- paragraph: Files the background full-hash backfill reads at once (paused while a scan runs).
- spinbutton "Hash Backfill Concurrency": "1"
- text: Ingest Hash Workers from config.yaml / .env
- paragraph: Worker pool size for the ingest hash stage (open + fast_hash + full_hash). 0 = auto (workers.hashWorkers w…
- spinbutton "Ingest Hash Workers": "0"
- text: Ingest Probe Workers from config.yaml / .env
- paragraph: Worker pool size for the ingest probe stage (exiftool, ffprobe, perceptual hashes). 0 = auto (4).
- spinbutton "Ingest Probe Workers": "1"
```
