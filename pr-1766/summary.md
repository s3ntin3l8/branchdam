## Visual check

466 shots (129 scenes) compared: **8 changed** in 2 scene(s), 4 new, 0 removed, 454 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `assets` | changed 4 of 4 | desktop: 11577–17783 px, area 1149×138 at 248,762 (12.2% of the shot), in `row "▶ /tmp/branchdam-demo/projects/lisbon-c…" (tr.border-b)`<br>phone: 3002–3434 px, area 342×37 at 24,807 (3.8% of the shot), in `row "▶ /tmp/branchdam-demo/projects/lisbon-c…" (tr.border-b)` / `cell "▶" (td.py-2)` |
| `publish-preview-files` | new 4 of 4 |  |
| `settings-publishing` | changed 4 of 4 | desktop: 350–384 px, area 64×14 at 231,215 (0.3% of the shot), in `link "Show these files" (a.text-indigo-300)`<br>phone: 260–270 px, area 63×14 at 231,291 (0.5% of the shot), in `link "Show these files" (a.text-indigo-300)` |

**Text changes**

`assets`:

```diff
- row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
+ row "Select DSC01201_proxy.mp4 DSC01201_proxy.mp4 Preview DSC01201_proxy.mp4 /tmp/branchdam-demo/projects/lisbon-coas…
- cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 69.9/100":
+ cell "/tmp/branchdam-demo/projects/lisbon-coast/DSC01201_proxy.mp4 Quality 69.9/100 Publish pending":
- text: Quality 69.9/100
+ text: Quality 69.9/100 Publish pending
```

`settings-publishing`:

```diff
- link "Show photos":
- /url: /assets?mediaType=photo
+ link "Show these files":
+ /url: /publish-preview?set=published&token=0457eef898bcdcc31a273f0a7546fddaf643c0cbc22676fb5b4b26fdeac6c7d7&photosRul…
```
