<p align="center">
  <img src="web/public/favicon.svg" alt="branchDAM logo" width="64" height="64">
</p>

# branchDAM

A self-hosted Digital Asset Management server that models media as a
**version node graph**: a camera RAW is a root node, and project files,
proxies, and exported JPEG/MP4 hang off it as child nodes joined by
confidence-weighted lineage edges. Runs behind Traefik v3 + Authentik
ForwardAuth, on SQLite in WAL mode.

## Screenshots

<table>
<tr>
<td width="50%"><a href="docs/screenshots/asset-graph-dark-desktop.png"><img src="docs/screenshots/asset-graph-dark-desktop.png" alt="Lineage graph of a RAW with its camera JPEG, graded export, EDL project and proxy" /></a></td>
<td width="50%"><a href="docs/screenshots/audit-queue-dark-desktop.png"><img src="docs/screenshots/audit-queue-dark-desktop.png" alt="Audit queue with medium-confidence link candidates" /></a></td>
</tr>
<tr>
<td align="center"><sub><b>Lineage graph</b>: the RAW root and every derivative, with relationship and confidence <a href="docs/screenshots/asset-graph-light-desktop.png">(light)</a></sub></td>
<td align="center"><sub><b>Audit queue</b>: links below the auto-accept threshold wait for a human <a href="docs/screenshots/audit-queue-light-desktop.png">(light)</a></sub></td>
</tr>
<tr>
<td width="50%"><a href="docs/screenshots/assets-dark-desktop.png"><img src="docs/screenshots/assets-dark-desktop.png" alt="Asset list with thumbnails, camera model and graph status" /></a></td>
<td width="50%" align="center"><a href="docs/screenshots/assets-dark-mobile.png"><img src="docs/screenshots/assets-dark-mobile.png" width="48%" alt="Asset list on a phone" /></a> <a href="docs/screenshots/audit-queue-dark-mobile.png"><img src="docs/screenshots/audit-queue-dark-mobile.png" width="48%" alt="Audit queue on a phone" /></a></td>
</tr>
<tr>
<td align="center"><sub><b>Assets</b> <a href="docs/screenshots/assets-light-desktop.png">(light)</a></sub></td>
<td align="center"><sub><b>On a phone</b>: the asset list and the audit queue <a href="docs/screenshots/assets-light-mobile.png">(light)</a></sub></td>
</tr>
<tr>
<td width="50%"><a href="docs/screenshots/asset-detail-dark-desktop.png"><img src="docs/screenshots/asset-detail-dark-desktop.png" alt="Asset detail with media preview, indexing status and hashes" /></a></td>
<td width="50%"><a href="docs/screenshots/jobs-dark-desktop.png"><img src="docs/screenshots/jobs-dark-desktop.png" alt="Ingest jobs page with in-flight uploads and scan history" /></a></td>
</tr>
<tr>
<td align="center"><sub><b>Asset detail</b>: preview, metadata and hashes for one version <a href="docs/screenshots/asset-detail-light-desktop.png">(light)</a> · <a href="docs/screenshots/asset-flight-path-dark-desktop.png">DJI flight path</a></sub></td>
<td align="center"><sub><b>Ingest jobs</b>: in-flight uploads and every scan with its state and counts <a href="docs/screenshots/jobs-light-desktop.png">(light)</a></sub></td>
</tr>
</table>

All media in these captures is synthetic: `make screenshots` renders it with
ffmpeg and exiftool, ingests it into a throwaway demo instance, and captures the
UI in a pinned [visual-kit](https://github.com/s3ntin3l8/visual-kit) image (see
[Development](#development--contributing)). A weekly workflow refreshes them; comment `/refresh-visuals` on a pull request to run it on demand.

---

## Key Capabilities

- **Version Node Graph**: Represents your entire media library as a directed graph. Camera RAW originals act as immutable root nodes; edits, proxies, color grades, and exported deliverables connect as child nodes.
- **Multi-Tier Lineage Resolution**:
  - **Tier 1 (Deterministic)**: Native `.dam.json` project manifests and NLE timeline introspection (`.drp`, `.fcpxml`, `.edl`) yielding confidence-1.00 edges.
  - **Tier 2 (Identifiers & Stems)**: XMP `OriginalDocumentID` tracking and normalized filename stem matching.
  - **Tier 3 (Spatial-Temporal Heuristics)**: Links derived exports back to camera masters via camera serial numbers, lens models, capture timestamps (±2s window), and perceptual hash (pHash Hamming distance ≤ 10).
- **Human-in-the-Loop Audit Queue**: Low-confidence candidate links (< 0.85/0.90 thresholds) route directly to an interactive Audit Queue where human confirmations/rejections permanently override automated algorithms.
- **Storage Safety & Lifecycle Governance**: Ingested camera masters are stored safely in the Master Archive. Deletion events trigger soft-delete buffer isolation under `.trash/` with a 30-day safety retention window before automated pruning, preventing accidental loss while keeping active archives tidy.
- **Storage Architecture & Ingest**:
  - Direct streaming ingest (`POST /api/v1/agent/upload`) for mobile companion apps and workstation agents, and web browser multipart upload (`POST /api/v1/upload`).
  - Server-evaluated folder and naming templates (e.g. `{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}`).
  - 30-day soft-delete trash buffer (`.trash/` isolation) on file deletion with automated retention pruning.
  - Publishing into Immich: once turned on, a person or a collection rule decides what appears there. Until then, uploads are exported automatically (`immich.autoExport`).
  - An inbox that files finished edits beside their originals and finished films as finals.
- **Delivery & Ecosystem Sync**:
  - A review list for rejected shots, clips used in a finished film and device deletes ([curation](docs/curation.md)).
  - Automatically triggers external library rescans in **Immich** upon export discovery or deletion.
  - Metadata inheritance (`POST /api/v1/assets/{id}/inherit-metadata`) propagates parent EXIF, camera tags, and GPS coordinates down to exported deliverables.
  - Verified Tier-1 cache pruning safely purges local scratch copies only when verified Tier-3 archive masters exist on disk.

---

## Integrations & Ecosystem

branchDAM connects across cameras, workstations, mobile devices, editing suites, and home server targets:

| Integration / Tool | Layer | Mechanism | Lineage Confidence | Reference & Guides |
|---|---|---|---|---|
| **Mobile Companion App** | Android / iOS | Background daemon, streaming upload, Safe Space reclaim | Tier 3 Direct / Export | [`s3ntin3l8/branchdam-mobile`](https://github.com/s3ntin3l8/branchdam-mobile), [`docs/mobile.md`](docs/mobile.md) |
| **DaVinci Resolve** | Workstation Agent | Project database sync linking timelines to the clips they use | Tier 1 (0.70–1.00, by how a clip was matched) | [`docs/integrations.md` §1](docs/integrations.md#davinci-resolve-project-database-sync), [`docs/agent-api.md` §2.1](docs/agent-api.md#21-resolve-snapshot-post-apiv1agentresolve-snapshot) |
| **Skylum Luminar Neo** | Workstation Agent | Read-only SQLite `catalog.db` inspection (`luminar-sync`) | Tier 2 (0.89) | [`docs/integrations.md` §3](docs/integrations.md#3-skylum-luminar-neo) |
| **Immich** | Server Push | HTTP external-library scan trigger (`POST /api/libraries/{id}/scan`) | Sync State | [`docs/integrations.md` §4](docs/integrations.md#4-immich-external-library-push), [`docs/configuration.md`](docs/configuration.md#immich) |
| **Workstation Agent** | Desktop (Win/macOS/Linux) | SD card ingest, streaming upload, offline queue (`queue.db`) | REST Events | [`s3ntin3l8/branchdam-agent`](https://github.com/s3ntin3l8/branchdam-agent), [`docs/integrations.md` §5](docs/integrations.md#5-workstation-companion-agent) |
| **NLE Timelines** | Server Parser | Native `.drp`, `.fcpxml`, `.edl` project file introspection | Tier 1 (1.00) | [`docs/integrations.md` §2](docs/integrations.md#2-nle-timelines--path-rewrites) |

---

## Try it on one machine

For evaluation only: no Traefik or Authentik, password login, plain HTTP on `127.0.0.1`. For a real deployment follow [`docs/deploy.md`](docs/deploy.md) instead.

1. **Copy the files**:
   ```sh
   git clone https://github.com/s3ntin3l8/branchdam.git && cd branchdam
   cp config.local.example.yaml config.local.yaml
   mkdir -p media   # put a few photos or videos here
   ```
2. **Generate the secret key** (once):
   ```sh
   echo "BRANCHDAM_SECRET_KEY=$(openssl rand -base64 32)" >> .env
   ```
3. **Start the server**:
   ```sh
   docker compose -f compose.local.yaml up -d
   ```
4. **Open** <http://127.0.0.1:8080>.
5. **Create the first admin** in the setup form, then sign in.

To list what is in `media/`, open **Ingest** → **Storage Scan** and scan the `archive` location. It is mounted read-only, so uploads are off; [`compose.local.yaml`](compose.local.yaml) and [`config.local.example.yaml`](config.local.example.yaml) say what to change. The quickstart needs an image newer than v0.44.0; if you pulled `:latest` before, run `docker compose -f compose.local.yaml pull` first.

---

## Deployment (Docker Compose)

The standard branchDAM server deployment runs as a container behind Traefik v3 and Authentik ForwardAuth:

1. **Copy configuration templates**:
   ```sh
   cp config.example.yaml config.yaml
   cp .env.example .env
   ```
2. **Configure your volume mounts** in `compose.override.yaml`:
   ```yaml
   services:
     branchdam:
       volumes:
         - ./config.yaml:/config/config.yaml:ro
         - /path/to/archive:/storage/archive:rw   # Tier 3 Master Archive (Read-Write Ingest)
         - /path/to/exports:/storage/exports:rw   # Tier 2 Exports (Read-Write)
   ```
3. **Start the server**:
   ```sh
   docker compose up -d
   ```

For detailed bring-up instructions and reverse proxy configurations, see [`docs/deploy.md`](docs/deploy.md) and [`docs/forward-auth.md`](docs/forward-auth.md). For the password-login surface (`auth.mode = local` or `both`), see [`docs/local-auth.md`](docs/local-auth.md). For multi-user setups and audit logging, see [`docs/multi-user-attribution.md`](docs/multi-user-attribution.md).

---

## Documentation Directory

### Mobile & Companion Apps
- [`docs/mobile.md`](docs/mobile.md) — Mobile companion app architecture, background ingest, and Safe Space reclaim.

### Getting Started & Deployment
- [Try it on one machine](#try-it-on-one-machine) — Single-host evaluation quickstart, no reverse proxy.
- [`docs/deploy.md`](docs/deploy.md) — First bring-up runbook, Docker setup, and multi-machine topology (§9).
- [`docs/configuration.md`](docs/configuration.md) — Field-by-field reference for `config.yaml` and environment variables.
- [`docs/forward-auth.md`](docs/forward-auth.md) — Traefik v3 and Authentik ForwardAuth configuration.
- [`docs/local-auth.md`](docs/local-auth.md) — Password-login surface (setup, cookies, argon2id, rate limits, audit log).
- [`docs/multi-user-attribution.md`](docs/multi-user-attribution.md) — Multi-user attribution, activity audit trail, and user management.
- [`docs/people.md`](docs/people.md) — Who is in the footage: the Immich people import and opt-in face recognition on originals.

### Workflows & Lineage
- [`docs/integrations.md`](docs/integrations.md) — DaVinci Resolve, NLE timelines, Luminar, Immich, workstation agent, Google Photos spike.
- [`docs/workflow-coverage.md`](docs/workflow-coverage.md) — Step-by-step SD card to Immich workflow audit.
- [`docs/curation.md`](docs/curation.md) — Picking and rejecting, publishing to Immich, the inbox for edits and films, and the review list.

### Operations & Architecture
- [`docs/operations.md`](docs/operations.md) — Upgrades, database backups, cache pruning, and troubleshooting.
- [`docs/schema.md`](docs/schema.md) — SQLite schema design decisions and invariants.
- [`docs/agent-api.md`](docs/agent-api.md) — Workstation & mobile agent REST wire format and behavioral caveats.
- [`docs/google-photos.md`](docs/google-photos.md) — Google Photos API feasibility spike and no-go verdict.
- [`docs/mcp.md`](docs/mcp.md) — AI assistant support (MCP server) design: scopes, tools, OAuth connector, search and enrichment phases.

---

## Development & Contributing

See [`CONTRIBUTING.md`](CONTRIBUTING.md) for local development setup, prerequisites, automated verification commands (`make check`, `make check-web`), and pull request guidelines.

`make demo` starts a throwaway instance with synthetic media and a populated
version graph on `127.0.0.1:3975`. It writes its own config, database and
storage roots under `/tmp/branchdam-demo` (never the checkout's `config.yaml`),
runs with a clean environment, keeps Immich and metadata write-back off, and
deletes everything on Ctrl-C. `scripts/demo/env.mjs` enforces that, and
`make test-demo` tests it. `DEMO_NOW=<ISO date-time>` freezes the
server's clock (`internal/clock`, `scripts/demo/clock.mjs`), so the pages read the same on any day.
`make screenshots` regenerates `docs/screenshots/` from that demo;
`make screenshots-landing OUT=<dir>` writes 2x stills plus a short loop;
`make visual-check ROUTES=assets,/jobs` shows what a UI change does to the pages
it touches. They run in a pinned visual-kit image (Docker) against the demo,
which needs Go, `ffmpeg` and `exiftool`. See
[CONTRIBUTING](CONTRIBUTING.md#demo-instance-and-screenshots).

---

## License

Copyright (C) 2026 Björn Hansen

This program is free software: you can redistribute it and/or modify it under
the terms of the GNU Affero General Public License as published by the Free
Software Foundation, either version 3 of the License, or (at your option) any
later version (SPDX: `AGPL-3.0-or-later`).

This program is distributed in the hope that it will be useful, but WITHOUT ANY
WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A
PARTICULAR PURPOSE. See the GNU Affero General Public License for more details.
See [LICENSE](LICENSE).

Place names come from [GeoNames](https://www.geonames.org/), licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)
(`internal/geo/data/places.tsv.gz`, `internal/geo/data/overrides.tsv.gz` and
`internal/geo/data/disagreements.tsv`, generated by `make geo-data`).

Country boundaries come from [Natural Earth](https://www.naturalearthdata.com/),
which is in the public domain
(`internal/geo/data/countries.bin.gz` and the polygon country codes in
`internal/geo/data/disagreements.tsv`, generated by `make geo-data`).

Time-zone boundaries come from
[timezone-boundary-builder](https://github.com/evansiroky/timezone-boundary-builder)
(release 2026f, the "with oceans" build), licensed under the
[Open Database License 1.0](https://opendatacommons.org/licenses/odbl/1-0/),
© OpenStreetMap contributors. `internal/tz/data/timezones.bin.gz` is a derivative
of it: the boundaries simplified to about a kilometre and packed, generated by
`make tz-data`. Under the ODbL's share-alike terms that file is made available
under the ODbL too; the rest of branchDAM is unaffected, as the database is used
only as a lookup table and no derived database is distributed apart from it.
