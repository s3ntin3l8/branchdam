# Mobile Companion App (`branchdam-mobile`)

The [branchDAM Mobile Companion App](https://github.com/s3ntin3l8/branchdam-mobile) provides automated photo and video ingest from mobile devices (Android and iOS) directly into branchDAM's Master Archive.

---

## 1. Overview & Architecture

```mermaid
graph TD
    subgraph MobileDevice["Mobile Companion App (Kotlin + Swift shells, shared Go core)"]
        CameraRoll["Camera Roll / DCIM"]
        QueueDB["Local Queue DB (SQLite)"]
        Daemon["Background Ingest Daemon"]
        ReclaimEngine["Safe Space Reclaimer"]
    end

    subgraph Server["branchDAM Server"]
        UploadAPI["POST /api/v1/agent/upload"]
        HandshakeAPI["POST /api/v1/agent/handshake"]
        NamingEngine["Server Naming Engine"]
        MasterArchive["Tier 3: Master Archive (/storage/archive)"]
        ImmichExports["Tier 2: Immich Exports (/storage/exports/immich)"]
        TrashBuffer[".trash/ Buffer & Retention Engine"]
        Immich["Immich Photo Server"]
    end

    CameraRoll -->|Discover New Media| QueueDB
    QueueDB --> Daemon
    Daemon -->|Handshake & Naming Config| HandshakeAPI
    Daemon -->|Raw-Octet Streaming Upload| UploadAPI
    UploadAPI --> NamingEngine
    NamingEngine -->|Persist Master File| MasterArchive
    NamingEngine -.->|Export: automatic before activation, by rule or choice after| ImmichExports
    UploadAPI -->|BLAKE3 Checksum Verified| Daemon
    Daemon -->|Proof of Backup| ReclaimEngine
    ReclaimEngine -.->|Safely Free Space| CameraRoll
    TrashBuffer -->|Remove exports & Rescan| Immich
```

---

## 2. Ingest Lifecycle

1. **Local Discovery & Queueing**:
   - The background daemon detects newly captured photos and videos from device storage.
   - Files are indexed in the local SQLite queue (`queue.db`) with an initial `PENDING_UPLOAD` status.

2. **Handshake & Configuration Sync**:
   - On connection, the client calls `POST /api/v1/agent/handshake` to verify machine credentials, server version, and server-configured naming templates (`ingest.namingTemplate`).

3. **Direct-to-Archive Streaming Upload**:
   - The device streams binary payloads directly to `POST /api/v1/agent/upload` using HTTP headers:
     - `X-Filename`: original media filename (e.g. `PXL_20260829_120000.jpg`).
     - `X-Camera-Model`: device model (e.g. `Pixel 9 Pro`).
     - `X-Capture-Timestamp`: capture Unix timestamp (e.g. Android `DATE_TAKEN`); used only when the file has no embedded capture time, which outranks it.
     - `X-Blake3-Hash`: optional pre-computed BLAKE3 hash for end-to-end integrity.
     - `X-Source-Path-Hash`: optional SHA-256 of the device-side path, for `GET /api/v1/agent/source-status`.
     - `X-Storage-Location-Id`: optional target Tier-3 `storage_locations.id` from the handshake's `storageLocations` (omitted or `0` = the first writable Tier-3 location).
   - The server streams bytes directly to disk in `TIER3_MASTER_ARCHIVE`, calculates its BLAKE3 hash during the stream write, resolves the folder structure according to the active naming template, records the `media_nodes` row, and returns `201` with status `UPLOADED` and the verified `blake3Hash` (or `200` with status `DEDUPLICATED` when a live node already holds the same content, or arrived with it before the server rewrote its file in place; the `blake3Hash` on that answer is then the node's current hash, or empty, not the one sent -- see [`agent-api.md` §4](agent-api.md)).

4. **Immich Export**. What happens depends on whether an admin has turned publishing on ([`curation.md` §9](curation.md#9-turning-it-on)).

   **After activation** an upload reaches Immich only if someone decides it should: a manual "publish" or a collection with "Publish to Immich" that matches it. A reject or an unpublish keeps it out. The publish reconciler writes the copy under `immich.exportPath` as `yyyy/yyyy-mm-dd/<file name>` and triggers the library scan.

   **Before activation** every eligible upload is exported automatically:
   - With `immich.autoExport` enabled (the default), displayable images and videos (`.jpg`, `.jpeg`, `.heic`, `.png`, `.webp`, `.mp4`, `.mov`) are exported into a writable `TIER2_EXPORTS/immich/` under the matching folder structure. Set `immich.autoExport` to `false` to skip exports on subsequent uploads.
   - Exports are hardlinked when possible. If branchDAM falls back to a byte copy, for example across filesystems, the copy uses additional disk space and branchDAM logs a warning with the configured exports root.
   - Each export is linked to its archive node by a `FINAL_EXPORT` edge for lineage.
   - For the Immich integration's prerequisites and operational caveats (external-library-only, matching `exportPath`, etc.), see [`integrations.md` §4](integrations.md#4-immich-external-library-push).

5. **Safe Space Reclaim**:
   - Once the server responds with `UPLOADED` and a matching BLAKE3 hash, or with `DEDUPLICATED`, the local file is marked `BACKED_UP`. A different or empty `blake3Hash` on a `DEDUPLICATED` answer is not a failed upload, and it is no evidence that the sent bytes are stored.
   - A successful upload alone never frees space. The Safe Space reclaim asks `POST /api/v1/agent/node-status` first and deletes a local file only when the server reports its node found, live (`ACTIVE`/`HIDDEN`), on `TIER3_MASTER_ARCHIVE` and `verified: true` -- a server-computed `full_hash`, never one the device merely asserted (#505). `verified` describes the node's current bytes, so it also compares a hash with the local file's hash and keeps the file when they differ. After a server-side rewrite (metadata inheritance) `fullHash` describes the rewritten bytes, so the client compares the local hash with `ingestFullHash` when `node-status` returns one, and otherwise with `fullHash`.

### 2.1. Resumable Uploads for Large Files

Large clips should use the tus 1.0.0 mount at `/api/v1/agent/uploads/tus` instead of the
single-request stream in step 3: a dropped connection, a backgrounded app or a flaky mobile link
costs only the bytes that did not arrive, and the upload resumes from a `HEAD` offset rather than from
zero. The mobile clients' tus libraries (iOS, Android, Flutter) all speak it.

- The upload metadata carries the same options as the header-based path: `filename` is required;
  `cameraModel`, `capturedAt`, `blake3`, `storageLocationId` and `applyNamingTemplate`/`relativePath`
  are optional. Ingest, naming, BLAKE3 verification, lineage and the Immich export (step 4) therefore behave
  identically on both paths.
- The final `PATCH` ingests the file before it returns `204`; `X-Node-Uuid`, `X-Upload-Status`,
  `X-Blake3-Hash` and `X-Relative-Path` on that response carry the same answers the single-request
  upload's JSON body gives. `X-Relative-Path` is the node's path relative to its storage location root
  with each `/`-separated segment escaped by Go's `url.PathEscape`; decode it by splitting on `/` and
  path-unescaping each segment (`url.PathUnescape` or equivalent -- not a form decoder, which would turn
  a literal `+` into a space). It is omitted when the path cannot be stated relative to the root.
  If the ingest fails, that `PATCH` (and a later `HEAD`) returns the mapped `4xx`/`503` with a stable
  `ERR_*` code, no node is committed, and the staged bytes are kept so the upload can be resumed
  rather than restarted. A `400` or `403` there is terminal for that upload -- every retry repeats the
  same failing ingest and there is no offset to resume from -- so `DELETE` it and create a new one;
  only a `503` is worth retrying, and a retry counts as activity so the upload does not expire while
  the server operator fixes the cause. A `HEAD`/`PATCH` that recovers a failed ingest does not repeat
  the `X-Node-Uuid`/`X-Upload-Status`/`X-Blake3-Hash`/`X-Relative-Path` headers (tusd emits them only from the request
  that finishes the upload), so query the node instead.
- Partial data stays on the server's `/data` volume -- never inside a storage location -- and is
  reclaimed after 24 hours of inactivity. Abandoning an upload explicitly (`DELETE`) frees it at once.
  A device may keep at most 8 partial uploads open; a further create is `429 ERR_TOO_MANY_UPLOADS`
  until one finishes, is deleted, or expires.
- The single-request path is unchanged and remains the right choice for small files.
- Full request/response contract: [`agent-api.md` §4.1](agent-api.md#41-resumable-uploads-apiv1agentuploadstus).

---

## 3. Deletion & 30-Day Trash Buffer

When a user deletes a photo or video:
- The mobile companion app enqueues an `EVENT_NODE_DELETED` agent event.
- Every delete carries a scope: `here` (only on the phone), `everywhere` (also trash on the server) or `review` (keep the file, hide it from Immich and put it on the review list). A scope-less event from an older app follows the device's default.
- Each device has a default for deletes the app cannot ask about when they happen (a photo deleted in the system gallery): `ignore`, `trash`, `ask` or `hide_and_review`. An admin sets it per device on the server's Companion pairing page; the app shows it read-only (the handshake's `deleteAction`; `deleteDefault` sends `ask` for `hide_and_review`, for older apps). New pairings start on `ask`. `hide_and_review` can only be chosen while publishing is on.
- A device may trash a server item it did not upload, when it says `everywhere`.
- With `review`, nothing is trashed: the file disappears from Immich (unless someone published it by hand) and waits on the review list. Restoring it on the same device undoes this. While publishing is off, the delete is recorded and takes effect once it is turned on.
- With `here`, the server acknowledges and audits the delete and keeps the master and linked exports intact. With `everywhere`, the server does the following.
  1. **Gallery Purge**: before publishing is turned on, any Immich export linked by a reviewed (`AUTO_ACCEPTED` or `CONFIRMED`) edge is moved into `.trash/` immediately, its remote sync state is purged, and an Immich library rescan is triggered. Restoring the master restores exactly the exports its deletion took. After activation, a published copy is instead removed by the publish reconciler shortly afterwards, without going into `.trash/`, and restoring the master publishes it again at the same path. Exports that publishing does not manage are still handled the first way.
  2. **Soft-Delete Isolation**: The server marks the master as trashed. Tier-3 and read-only files stay at their original paths. Files eligible for a move go into `.trash/` inside the storage location.
  3. **30-Day Automated Retention**: A background pruning worker regularly scans `.trash/` across all storage locations and unlinks files trashed more than `trash.retentionDays` ago (measured from the trash time recorded in the database, not the file's mtime) (configurable via web UI settings, default: 30 days).

---

## 4. Pairing & Authentication

### 4.1. Overview

Per-device pairing keys (`device_pairings` / `device_pairing_keys`) are the
only authentication path for agent routes as of
[#453](https://github.com/s3ntin3l8/branchdam/issues/453). The shared
`agent.apiKey` field and its `BRANCHDAM_AGENT_API_KEY` env var were
removed in PR F — every agent request must present a per-device key
obtained via `POST /api/v1/companion/pairings` (see
[`agent-api.md`](agent-api.md)). A `503` means no pairing service is wired
(nil `LookupKey`); a `401` means the presented key matches no paired device.

Authentication as a paired device attaches `Principal{Name: <agent_id>, Kind: KindMachine}`.
Cross-checks against body.agent_id in `/agent/handshake` and `/agent/events`
block a paired device from impersonating another device's identity in
either direction.

### 4.2. Pairing flow

1. Open the branchDAM web UI at **Companion Pairing** (sidebar link under "Storage Health" and "Settings"; also reachable from the "Companion Pairing" card under Settings → Connections).
2. Click **Pair new device**, enter a friendly label (e.g. "Björn's iPhone 16 Pro"), submit.
3. The server mints a unique `agent_id` (e.g. `dev-abc12345`) and an initial API key. The create-success modal shows a QR code (scannable by the mobile app) and the plaintext key as a copy-to-clipboard widget (see below — credentials are not strictly show-once).
4. In the mobile app, scan the QR or enter the server URL, agent ID, and API key manually. The app stores them in the OS keychain (iOS `AppleKeychain` / Android `EncryptedSharedPreferences`).
5. The app calls `POST /api/v1/agent/handshake` with the new key. The server authenticates via the device-pairing path, returns the naming template, and (if a rotation is pending) a `pendingRotation` hint the mobile app reads on its next handshake.

Credentials are not strictly show-once. Per-pairing **Show credentials** re-opens
the full dialogue (QR + agent ID + API key + pairing URL + "Pair with local agent"
deep link) for an existing pairing's current key via
`GET /api/v1/companion/pairings/{id}/credentials`. When `BRANCHDAM_SECRET_KEY`
is configured, `pairing_url` and `qr_svg` are sealed at rest with `secrets.Box`
(AES-256-GCM); each successful reveal is recorded fail-closed as a
`CREDENTIALS_REVEALED` audit row before the response is served (and again on
`GET /qr.svg`). On a keyless server the column stays NULL (never plaintext), so
the endpoint degrades to a QR-only fallback with empty `apiKey`/`pairingUrl`.
Revoked pairings return `410 Gone`.

The pencil (✎) next to a pairing's label opens a rename modal
(`POST /api/v1/companion/pairings/{id}/rename`). Labels are display-only, may be
changed at any time including after revoke, and are deliberately not unique.
Rename is audited as `LABEL_RENAMED` (old + new in `details`). Revoke and delete
are gated behind a shared styled confirm dialog (`ConfirmDialog`) rather than
`window.confirm`.

### 4.3. Key rotation

Operators rotate keys from the same **Companion Pairing** page, per-pairing:

1. Click **Rotate** on the pairing row, choose a grace period (default 24h, max 7d).
2. The server mints a new key, sets `expires_at = now + graceMinutes` on every currently-active key for the pairing, returns the new plaintext once.
3. Both the old and new keys authenticate for the grace window. The app's next `/agent/handshake` carries the new key sealed for the device in `pendingRotation.sealedApiKey` (only when the server has `BRANCHDAM_SECRET_KEY`; see [`agent-api.md`'s Key rotation delivery](agent-api.md#key-rotation-delivery)). The app opens it with its current key, stores it in the OS keychain, and uses it for subsequent requests; the server retires the old key on the first request made with the new one. (The app side of this is M13; until it ships, re-pair by QR within the grace window.)
4. After the grace window, the old key stops authenticating. The pairing's detail panel shows the `expires_at` countdown for in-progress rotations.

This means rotation is non-disruptive: a rotating phone never sees an outage as long as it picks up the new key within the grace window. If it doesn't (e.g. the device is powered off for two weeks), the operator can shorten or extend the grace window per rotation, or revoke the device and re-pair from scratch.

### 4.4. Revocation

**Revoke** on a pairing row terminates the pairing and every key for it.
The mobile app's next request returns 401; the keychain entry is
cleared on the device, the operator re-pairs via QR.

Revoke and delete both open a shared styled confirm dialog instead of
`window.confirm`, so the destructive action is gated behind an explicit
Cancel/Confirm with pending/error states.

There is no server-wide key to rotate — each pairing is independent, so
revoking or rotating one device never affects another.

**Disabling the owner** suspends a device instead: while the user who paired
it is disabled, every agent request returns `403 ACCOUNT_DISABLED` and the
pairing list marks the device "Owner disabled". Re-enabling the user restores
it with no re-pairing, unless a key rotation was pending and its grace window
ran out in the meantime (see [local-auth.md](local-auth.md)).

### 4.5. QR payload format

The QR encodes the standard `branchdam://?server=…&key=…&agent=…` URL.
The mobile app's existing `QrParser` accepts both `branchdam://?…` and
`branchdam://…` forms, so old and new QR codes are backward-compatible.

### 4.6. CLI generation (advanced)

Programmatic pairing is via the same HTTP API the SPA uses:
`POST /api/v1/companion/pairings` with `{ "friendlyLabel": "..." }`. The
response includes the plaintext API key in `apiKey`, the rendered QR
SVG in `qrSvg`, and the device's `agentId`. Standard `X-Authentik-*`
headers (admin via Traefik ForwardAuth) are required, same as the
SPA.

Related admin endpoints for an existing pairing:

- `POST /api/v1/companion/pairings/{id}/rename` — update `friendlyLabel`
  (allowed on revoked pairings; audited `LABEL_RENAMED`).
- `GET /api/v1/companion/pairings/{id}/credentials` — re-serve the full
  credential set (QR + pairing URL + parsed API key). Sealed at rest when
  `BRANCHDAM_SECRET_KEY` is set; QR-only fallback when keyless; each read
  is fail-closed audited `CREDENTIALS_REVEALED` and the response is
  `Cache-Control: private, no-store`.
- `GET /api/v1/companion/pairings/{id}/qr.svg` — raw SVG (admin session
  required, same `requireSettingsAdmin` gate as credentials); also records a
  `CREDENTIALS_REVEALED` audit row (channel `qr_svg`).
