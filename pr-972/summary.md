## Visual check

216 shots (54 scenes) compared: **8 changed** in 2 scene(s), 4 new, 0 removed, 204 identical.

| Scene | Result | Where and what |
| --- | --- | --- |
| `account-non-admin` | new 4 of 4 |  |
| `account-pats-create` | changed 4 of 4 | desktop: size 710×234 → 710×342, 77523–77809 px, area 710×152 at 0,190 (44.4% of the shot), in `form "Create token" (form.mt-4)`<br>phone: size 348×396 → 348×528, 45972–46195 px, area 348×176 at 0,352 (33.3% of the shot), in `div.mt-1 in group "AI assistant (MCP)"` |
| `account` | changed 4 of 4 | desktop: 8158–9661 px, area 720×201 at 472,509 (11.2% of the shot), in `group "AI assistant (MCP)" (div.mt-3)`<br>phone: 2977–3158 px, area 279×68 at 37,776 (5.8% of the shot), in `div.mt-1 in group "AI assistant (MCP)"` |

**Text changes**

`account-pats-create`:

```diff
+ group "AI assistant (MCP)":
+ heading "AI assistant (MCP)" [level=3]
+ checkbox "mcp:read"
+ text: mcp:read
+ paragraph: "AI assistants: read tools (search, assets, people)"
+ checkbox "mcp:review"
+ text: mcp:review
+ paragraph: "AI assistants: review and lifecycle tools"
+ checkbox "mcp:enrich"
+ text: mcp:enrich
+ paragraph: "AI assistants: tag and annotation writes"
```

`account`:

```diff
+ group "AI assistant (MCP)":
+ heading "AI assistant (MCP)" [level=3]
+ checkbox "mcp:read"
+ text: mcp:read
+ paragraph: "AI assistants: read tools (search, assets, people)"
+ checkbox "mcp:review"
+ text: mcp:review
+ paragraph: "AI assistants: review and lifecycle tools"
+ checkbox "mcp:enrich"
+ text: mcp:enrich
+ paragraph: "AI assistants: tag and annotation writes"
```
