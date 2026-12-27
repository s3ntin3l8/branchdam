# Agent REST API Reference

This document is the wire-format reference for branchDAM's `/api/v1/agent/*` endpoints. It
documents the **normative** REST DTOs (`AgentHandshakeInput`, `AgentEventInput`, etc.) and the
behavioral caveats that aren't obvious from the code — advisory fields the server ignores,
idempotency gaps, the Tier-3 rebase exemption. Routes are registered in
`internal/httpapi/routes.go` and its siblings; handlers and their request/response DTOs live in the
`internal/httpapi/agent_*.go` files (`handleAgentHandshake` in `agent_handshake.go`); the event
payload types (`EVENT_*`) are in `internal/agent/types.go`.

For the workstation agent ecosystem overview (offline queue, dual-copy ingest, scan-trigger),
see [`integrations.md` §5](integrations.md#5-workstation-companion-agent). For the mobile
companion app that shares this wire format, see [`mobile.md`](mobile.md).

Machine-checked example of every request and response body (all fields set, generated from the
DTOs and pinned by both clients' conformance tests): [`contract/fixtures/`](contract/README.md).

---

## Request signing (`agent.signedRequests`)

Every `/api/v1/agent/*` request authenticates with the device's paired API key in `X-API-Key`.
When `agent.signedRequests` is `true`, each request must also carry:

| Header | Value |
|---|---|
| `X-Timestamp` | Request time as Unix **nanoseconds**, base 10. Must be within `agent.replayWindowSecs` (default 300 s) of server time. |
| `X-Nonce` | A fresh random value per request (the clients send 16 random bytes, hex). A nonce seen again inside the replay window is rejected. |
| `X-Signature` | Lowercase hex HMAC-SHA256, as below. |

The signature is:

```
key       = the raw API key bytes (the exact X-API-Key value)
canonical = METHOD + "\n" + requestURI + "\n" + nonce + "\n" + timestamp + "\n"
signature = hex(HMAC-SHA256(key, canonical || body))
```

`requestURI` is the path plus `?` and the raw query string exactly as sent (for example
`/api/v1/agent/check-content?fastHash=0123456789abcdef`), and `body` is the raw request body
bytes (empty for a GET or a body-less POST). This is byte-for-byte what `branchdam-agent`'s and
`branchdam-mobile`'s `Client.signRequest` compute; the server's side is
`internal/auth.SigningKeyForAPIKey` plus `AgentChainWithConfig`.

Earlier servers verified against `HMAC-SHA256(pepper, "sign:" + apiKey)`, which no client can
compute, so turning `signedRequests` on rejected every device. Servers from this fix on verify
with the raw key. Keying with the raw API key exposes nothing new: the key is already sent in
`X-API-Key` on the same request, and the signature protects the request against replay and
tampering, not the key's secrecy (use TLS for that).

Paths in `agent.skipSignaturePaths` (default: `/api/v1/agent/upload`, whose body is the binary
stream; `POST /api/v1/agent/inbox` is exempt whenever that path is) skip the signature check; the API key check always runs. A missing, stale, replayed or
mismatched signature returns `401 invalid or missing signature` (`AUTH_INVALID_SIGNATURE`); a signed
body over `agent.signedMaxBodyBytes` returns `413` (`PAYLOAD_TOO_LARGE`).

---

## Errors

Every error from an `/api/v1/agent/*` route -- the handlers, the agent auth middleware in front of
them, and the raw `POST /api/v1/agent/upload` stream -- is one envelope: an RFC 9457
`application/problem+json` body (Huma's error model) plus a stable, machine-readable `code`:

```json
{
  "title": "Conflict",
  "status": 409,
  "detail": "node already has a different fullHash",
  "code": "HASH_CONFLICT"
}
```

Classify a failure by `code` (and HTTP status) only. `detail` is human-readable text whose wording
may change; `errors[]` may carry extra per-field detail on 4xx responses and is omitted on 5xx (the
cause is in the server log). Upload error bodies additionally keep the
legacy `"error"` field (same text as `detail`) for clients written before the envelope. HTTP status
codes are unchanged from before the envelope existed. Codes are append-only: a published code never
changes meaning. A client that receives a code it doesn't know should fall back to the HTTP status.
The constants live in `internal/apierr`.

| Code | Status | Raised when | Retry? |
|---|---|---|---|
| `AUTH_NOT_CONFIGURED` | 503 | The server has no device-key lookup (Companion Pairing) wired; no agent request can authenticate. | Yes, later (server-side fix) |
| `AUTH_INVALID_KEY` | 401 | `X-API-Key` missing, unknown or revoked. | No -- re-pair the device |
| `AUTH_INVALID_SIGNATURE` | 401 | Signed requests are on and `X-Timestamp`/`X-Nonce`/`X-Signature` is missing, malformed, outside the replay window, replayed or wrong. | Yes, with a fresh nonce/timestamp (check the clock) |
| `AUTH_FORBIDDEN` | 403 | Authenticated, but not as a paired agent device. | No |
| `ACCOUNT_DISABLED` | 403 | The device key (and signature, when required) is valid but the person who paired the device is disabled. Every agent route answers it, uploads and the handshake included. Nothing is revoked. | No -- until an admin re-enables the owner; pause, don't re-pair |
| `AGENT_ID_MISMATCH` | 403 | Body `agentId` is not the authenticated device's agent id. | No |
| `NOT_NODE_OWNER` | 403 | The node exists but was not created by the calling device. | No |
| `VALIDATION_FAILED` | 400, 422 | Malformed body, schema violation or an invalid field (UUID, hash, missing value, bad filename, ...). On catalog-snapshot, a bad envelope: missing `catalog`, `complete` or `items`, a `catalog.app` not on the allow-list, or a `catalog.key` that is not 1 to 128 printable characters. | No |
| `PATH_OUTSIDE_STORAGE` | 400, 409 | A path does not resolve to a configured storage location or escapes one (409 on resolve-snapshot: timeline path not in virtual storage). | No |
| `PATH_RESERVED` | 400 | A rebase target names a file the server keeps for itself inside a storage location: anything in a `.trash` directory, or a `*.part` staging file. | No |
| `PATH_CONFLICT` | 409 | Another live node already holds the rebase target path (`INTERNAL_ERROR` on older servers). | No |
| `READ_ONLY_TARGET` | 400, 403 | The target location is read-only (400 on rebase, 403 on upload). | No |
| `ARCHIVE_FILE_NOT_PRESENT` | 400 | A Tier-3 rebase target has no file yet. | Yes, once the archive copy has finished |
| `CHECKSUM_MISMATCH` | 400 | Uploaded bytes don't match `X-Blake3-Hash`. | Yes, re-send the bytes |
| `NODE_NOT_FOUND` | 404 | No live node with that UUID (an `ARCHIVED` superseded version or a `TRASHED` node included). | No |
| `HASH_CONFLICT` | 409 | The node already has a different `fullHash`, or (rebase of an unknown `nodeUuid`) another live node already holds that content; the body then also carries `existingNodeUuid`. | No -- adopt `existingNodeUuid` |
| `EVENT_UUID_CONFLICT` | 409 | `eventUuid` was already used with a different `eventType`, or `eventUuid` already used by another device. | No |
| `SNAPSHOT_CONFLICT` | 409 | A Resolve snapshot conflicts with existing graph state; nothing changed. | No (fix the snapshot) |
| `PAYLOAD_TOO_LARGE` | 413 | Body over the signed-body limit, a Resolve snapshot over 10 000 entries, a catalog snapshot over 50 000 items, or an upload over 50 GB. | No |
| `TOO_MANY_IMPORTS` | 429 | The agent already has 8 `running` imports tracked in the server's in-memory registry. | Yes, once an import finishes or is paused |
| `INBOX_NOT_CONFIGURED` | 409 | `POST /api/v1/agent/inbox` on a server with no inbox location (or whose folder is missing). The handshake's `inboxConfigured` reports the configured location, not the folder. | No, until the operator configures an inbox |
| `STORAGE_FULL` | 507 | The server is out of disk space or quota: a write of `POST /api/v1/agent/upload`, a tus `PATCH`, the final ingest or staging hit `ENOSPC`/`EDQUOT`, or a tus create declared an `Upload-Length` that does not fit, with a 1 GiB margin, in both the ingest target and the `/data` staging volume. Nothing half-written stays live. On tus routes the plain-text body is `STORAGE_FULL: ...`. | No, until space is freed (check the handshake's `ingestTarget`) |
| `STORAGE_NOT_CONFIGURED` | 409, 500, 503 | The server lacks storage configuration the request needs (no storage guard, no virtual location, no writable location). | Yes, later (server-side fix) |
| `INTERNAL_ERROR` | 500 | Unexpected server-side failure (database, key lookup, a failed stat of a rebase target, ...). | Yes |
| `ERR_SKIPPED_FILE` | 422 | An upload was rejected because the filename is a camera housekeeping/index file (`.THM`, `.SCR`, camera `.db`, `Thumbs.db`, `desktop.ini`). | No |
| `SERVICE_UNAVAILABLE`, `FORBIDDEN`, `NOT_FOUND`, `CONFLICT`, `ERROR` | 503, 403, 404, 409, other | Fallbacks for an error raised without a specific code (e.g. by the HTTP framework itself). | By status |

### Resumable (tus) upload error codes

The tus routes (§4.1) do not use the envelope above. They answer `text/plain` with the body
`<code>: <message>`, so read the code from the text before the first `:`. A `HEAD` response has no
body: classify it by status alone. The one exception is the agent mount's authentication layer, which
runs first and answers the `AUTH_*` and `ACCOUNT_DISABLED` envelopes from the table above.

"Completion" means the ingest that runs on the final `PATCH` (and again on a later `HEAD`/`PATCH` if it
failed). A completion failure keeps the bytes staged: where "Retry?" says to create a new upload,
`DELETE` the old one first.

| Code | Status | Same as | Raised when | Retry? |
|---|---|---|---|---|
| `ERR_TUS_UNAVAILABLE` | 503 | -- | Resumable uploads are not configured on this server. | Yes, later (server-side fix), or use the single-request upload |
| `ERR_UNAUTHORIZED` | 401 | `AUTH_INVALID_KEY` | No usable identity. On the agent mount a bad key is normally answered with `AUTH_*` first. | No -- re-authenticate |
| `ERR_FORBIDDEN` | 403 | -- | Browser mount only: `POST`, `PATCH` or `DELETE` by a non-admin. | No |
| `ERR_INVALID_METADATA` | 400 | `VALIDATION_FAILED` | Create: `Upload-Metadata` is missing `filename` or has an invalid value, or `blake3` is not 64 hex characters. | No |
| `ERR_INVALID_FILENAME` | 400 | `VALIDATION_FAILED` | Create or completion: the filename is invalid. | No |
| `ERR_INVALID_CAMERA_MODEL` | 400 | `VALIDATION_FAILED` | Create or completion: `cameraModel` is invalid. | No |
| `ERR_INVALID_PATH` | 400 | `VALIDATION_FAILED`, `PATH_OUTSIDE_STORAGE` | Create or completion: `relativePath` is invalid or escapes the storage location. | No |
| `ERR_INVALID_STORAGE_LOCATION` | 400 | `VALIDATION_FAILED` | Create or completion: `storageLocationId` is unknown, inactive or not a valid upload target. | No |
| `ERR_SKIPPED_FILE` | 422 | `ERR_SKIPPED_FILE` | Create or completion: a camera housekeeping or index file. | No |
| `ERR_CHECKSUM_MISMATCH` | 400 | `CHECKSUM_MISMATCH` | Completion: the bytes don't match the `blake3` metadata. | Yes, re-send the bytes in a new upload |
| `ERR_READ_ONLY_TARGET` | 403 | `READ_ONLY_TARGET` | Create or completion: the target location is read-only. | No |
| `ERR_UPLOAD_SIZE_EXCEEDED` | 413 | `PAYLOAD_TOO_LARGE` | A `PATCH` sends more than the upload can take, or completion finds the file over the upload limit. | No |
| `ERR_STORAGE_NOT_CONFIGURED` | 503 | `STORAGE_NOT_CONFIGURED` | Create or completion: no writable storage location, or the database is unavailable. | Yes, later; after a completion failure, `HEAD` the same upload |
| `STORAGE_FULL` | 507 | `STORAGE_FULL` | See the table above. | No, until space is freed |
| `ERR_TOO_MANY_UPLOADS` | 429 | -- | Create: this principal already has 8 partial uploads open. | Yes, once one finishes, is deleted or expires |
| `ERR_UPLOAD_COMPLETE` | 409 | -- | A chunk write reached an upload that was already ingested. | No -- `HEAD` it; the file is committed |
| `ERR_INTERNAL_SERVER_ERROR` | 500 | `INTERNAL_ERROR` | Unexpected server-side failure. | Yes; after a completion failure, `HEAD` the same upload |

The tus protocol library raises these itself, in the same plain-text shape:

| Code | Status | Raised when | Retry? |
|---|---|---|---|
| `ERR_UNSUPPORTED_VERSION` | 412 | `Tus-Resumable` is missing or not `1.0.0`. | No |
| `ERR_INVALID_CONTENT_TYPE` | 400 | `PATCH` without `Content-Type: application/offset+octet-stream`. | No |
| `ERR_INVALID_UPLOAD_LENGTH`, `ERR_INVALID_OFFSET` | 400 | `Upload-Length` or `Upload-Offset` is missing or invalid. | No |
| `ERR_NOT_IMPLEMENTED` | 501 | A deferred upload length, which is not supported. | No |
| `ERR_INVALID_UPLOAD_LENGTH_DEFER` | 400 | Create: `Upload-Defer-Length` is not `1`. | No |
| `ERR_AMBIGUOUS_UPLOAD_LENGTH` | 400 | Create: both `Upload-Length` and `Upload-Defer-Length` are sent. | No |
| `ERR_MAX_SIZE_EXCEEDED` | 413 | `Upload-Length` is over the upload limit. | No |
| `ERR_UPLOAD_NOT_FOUND` | 404 | Unknown, expired or another principal's upload. | No -- create a new upload |
| `ERR_MISMATCHED_OFFSET` | 409 | `Upload-Offset` is not the server's offset. | Yes, after `HEAD` |
| `ERR_UPLOAD_INTERRUPTED`, `ERR_UNEXPECTED_EOF` | 400 | The chunk was cut off, or another request took over the upload. | Yes, after `HEAD` |
| `ERR_LOCK_TIMEOUT`, `ERR_READ_TIMEOUT`, `ERR_CONNECTION_RESET` | 500 | The upload was busy, or reading the body failed. | Yes, after `HEAD` |

Server-side paths a device sends (`targetPath`, and `filePath`, `newFilePath` and `targetFilePath` in
events and Resolve timelines) are stored in canonical form: `a/./b`, `a//b` and `a/x/../b` all become
`a/b`, and responses carry that form. An event naming a reserved path (`PATH_RESERVED` above) is
marked `FAILED` without a retry.

This applies to new writes only. A row an older server stored under another spelling keeps it until
the node is moved or rebased, so a new `nodeUuid` for the same file sent without a `fullHash` is not
recognised as a duplicate of that row. Paths are cleaned but symlinks are not resolved: two paths
that reach one file through a symlink still count as different paths.

Event processing errors (§2) are not HTTP errors: `POST /api/v1/agent/events` answers `202` and the
outcome lands in `event_queue.error_log`.

---

## 1. Handshake (`POST /api/v1/agent/handshake`)

**Request (`AgentHandshakeInput`):**
```json
{
  "agentId": "workstation-macbook-01",
  "clientVersion": "0.1.0",
  "lastProcessedEventUuid": "018f2345-6789-7abc-def0-123456789abc",
  "currentKeyId": 3
}
```

`agentId` is required and must equal the agent id of the paired device that authenticated the
request (`403 agent id mismatch` otherwise). `currentKeyId` is accepted for backward
compatibility and ignored: the server identifies the key from the request's `X-API-Key`.

**Response (`AgentHandshakeOutput`):**
```json
{
  "ok": true,
  "serverId": "0f8b6c1e-4d2a-4b7e-9a35-2c6f1d8e7a90",
  "serverVersion": "dev",
  "apiVersion": 7,
  "capabilities": ["upload", "tusUpload", "removals", "rebase", "nodeStatus", "catalogSnapshot", "resolveSnapshot", "checkContent", "telemetry", "imports", "resolveClipMatching", "resolveRenders"],
  "minClientVersion": "",
  "serverTimeUnix": 1723985000,
  "acknowledgedEventUuid": "018f2345-6789-7abc-def0-123456789abc",
  "pendingEventsCount": 0,
  "failedEventsCount": 0,
  "pendingRemovalsCount": 0,
  "namingTemplate": "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}",
  "deleteDefault": "ask",
  "deleteAction": "ask",
  "currentKeyId": 3,
  "pendingRotation": {
    "keyId": 4,
    "apiKey": "",
    "sealedApiKey": "v1:3q2+7w8Ab...",
    "previousKeyExpiresAtUnix": 1724071400
  },
  "storageLocations": [
    {"id": 1, "name": "Staging", "tier": "TIER0_LOCAL_STAGING", "rootPath": "/data/staging", "readOnly": false},
    {"id": 3, "name": "Master Archive", "tier": "TIER3_MASTER_ARCHIVE", "rootPath": "/data/archive", "readOnly": false}
  ],
  "ingestTarget": {"storageLocationId": 3, "freeBytes": 412316860416, "totalBytes": 1000204886016, "lowSpace": false},
  "trashOnDeviceDeletion": false,
  "inboxConfigured": true
}
```

#### Version negotiation

| Field | Type | Meaning |
|---|---|---|
| `apiVersion` | int | The agent contract's version, starting at 1 and bumped on every contract change. A server that omits it predates it. |
| `capabilities` | string[] | Features this server supports. Names are append-only; ignore ones you do not know. |
| `minClientVersion` | string | `agent.minClientVersion` (see [`configuration.md`](configuration.md)), `""` when unset, without a leading `v`; it can carry a pre-release or build suffix (`2.0.0-rc.1`). A client below it should tell the user to update. It is not refused. |

| Capability | Route |
|---|---|
| `upload` | `POST /api/v1/agent/upload` |
| `tusUpload` | `/api/v1/agent/uploads/tus` (listed only when resumable uploads are configured) |
| `removals` | `GET /api/v1/agent/removals` |
| `rebase` | `POST /api/v1/agent/rebase` |
| `nodeStatus` | `POST /api/v1/agent/node-status` |
| `catalogSnapshot` | `POST /api/v1/agent/catalog-snapshot` |
| `resolveSnapshot` | `POST /api/v1/agent/resolve-snapshot` |
| `checkContent` | `GET /api/v1/agent/check-content` |
| `telemetry` | `POST /api/v1/agent/telemetry` |
| `imports` | `PUT /api/v1/agent/imports/{runId}` |
| `resolveClipMatching` | `fastHash`, `sizeBytes` and `dryRun` on `POST /api/v1/agent/resolve-snapshot` (§2.1) |
| `resolveRenders` | `renders` on `POST /api/v1/agent/resolve-snapshot` (§2.1) |

`clientVersion` is stored per device (at most 64 bytes). When it is a semantic version below
`minClientVersion`, the handshake still answers `200` with `ok: true`; the server logs a warning and
the Companion pairing page marks the device "Client outdated".

`inboxConfigured` is `true` when the server has an inbox location, so
[`POST /api/v1/agent/inbox`](#42-inbox-apiv1agentinbox) takes files.

`serverId` (always set) is a random UUID created once per server database. It survives restarts
and upgrades and is part of a database backup, so a restored server keeps its id. The same id
means the same library, even when the server's URL changes. A changed id means a different or
rebuilt library: the client must not trust its upload history against it. It is an identifier
only, not a credential.

`failedEventsCount` is the number of the calling device's events that have permanently failed
(`FAILED` in `event_queue`; always present, `0` when there are none). It is scoped to the caller.
The server never retries these events automatically; an admin lists and re-queues them on the
server's Processing page (see "Processing and retries" under section 2). The handshake reports
only the count, not which events failed or why.

`pendingRemovalsCount` is the number of removals the server has queued for the calling device and
that are still `pending` (unlike `pendingEventsCount` it is scoped to the caller; `0` for a caller
with none). When it is above zero the device fetches them from
[`GET /api/v1/agent/removals`](#106-removals-get-apiv1agentremovals-post-apiv1agentremovalsack).
`namingTemplate` is the effective `ingest.namingTemplate`. `deleteAction` is the calling
pairing's full setting (`ignore`, `trash`, `ask` or `hide_and_review`); use it when present.
`deleteDefault` is the same value for older apps, with `hide_and_review` sent as `ask`. With
`hide_and_review` the device sends `scope: "review"`. `deleteDefault` is the calling
pairing's default for a device delete (`ignore`, `trash` or `ask`; always present, `ask` for a
caller with no pairing row). The device shows it read-only: an admin changes it on the server's
Companion pairing page (`PATCH /api/v1/companion/pairings/{id}`). It applies to deletes the
device cannot ask about when they happen (for example a photo deleted in the phone's system
gallery): with `ask` the device queues them and asks the user later, then sends each one with an
explicit `scope` ([`EVENT_NODE_DELETED`](#34-event_node_deleted)); with `ignore` or `trash` it
sends the scope that default implies. `currentKeyId` is the id of the
paired-device key this request authenticated with (omitted for any other caller).
`pendingRotation` is omitted unless a newer active key exists for the device than the one the
request used.

`storageLocations` lists the server's active `TIER3_MASTER_ARCHIVE` and `TIER0_LOCAL_STAGING`
locations, ordered by `id` (always an array, empty when there are none). Each entry has `id`,
`name`, `tier`, `rootPath` (the server-side absolute root) and `readOnly`. A read-only Tier-3
location is listed with `readOnly: true`; an upload naming it is refused. A `TIER0_LOCAL_STAGING`
location is listed even though it is virtual by default; its `rootPath` is the namespace the agent
registers paths under. A config may hold several Tier-0 entries (for example a `resolve-virtual`
timeline namespace alongside `staging`), so the agent must pick the one intended for its offline
queue (`offline.tier0ContainerRoot`). Inactive locations, virtual locations of any other
tier and every other tier are left out. Only `TIER3_MASTER_ARCHIVE` entries are valid upload
targets; `TIER0_LOCAL_STAGING` entries are listed for path mapping. A device uses a Tier-3 entry's `id` as the upload target
(`X-Storage-Location-Id` on the single-request upload, `storageLocationId` in tus
`Upload-Metadata`) and its `rootPath` to map a local folder onto the server's path.

`ingestTarget` reports the disk an upload that names no target lands in (the first writable
Tier-3 location): `storageLocationId`, `freeBytes` (available to the server process),
`totalBytes` and `lowSpace` (true under 10% or 20 GiB free, the threshold storage health uses).
The figures come from a statfs the server caches for about 30 seconds, so they can lag a big
upload. The field is omitted when there is no such location or its disk cannot be read; a device
treats that as "unknown", not "full". `trashOnDeviceDeletion` is the effective
`agent.trashOnDeviceDeletion` (default `false`): when `true`, a `EVENT_NODE_DELETED` event trashes the
node on the server, so a device can say what binning a file locally does.

### Key rotation delivery

When an operator rotates a device's key (`POST /api/v1/companion/pairings/{id}/rotate`), every
key the device holds keeps working until `previousKeyExpiresAtUnix` (the grace window, default
24 h). The device picks the new key up from its next handshake and switches to it; it does not
need to be re-paired.

1. **Handshake with the current key.** The response carries `currentKeyId` and, while a rotation
   is pending, `pendingRotation`:
   - `keyId` -- the new key's id;
   - `sealedApiKey` -- the new key, sealed so that only the holder of the key this request
     authenticated with can open it (below). Omitted when the server cannot deliver it: it has no
     `BRANCHDAM_SECRET_KEY` (the new key is then never stored), or the rotation happened before
     delivery existed. Without it, the device must be re-paired by QR before the grace window ends;
   - `apiKey` -- always `""`. The new key is never sent in the clear;
   - `previousKeyExpiresAtUnix` -- when the current key stops working (`0` = no expiry set).
   Two rotations before the device checks in deliver only the newest key.
2. **Open `sealedApiKey`.** AES-256-GCM:
   - key = `HMAC-SHA256(key = <current API key, UTF-8 bytes>, message = "branchdam-key-rotation-v1")`
     (32 bytes);
   - `sealedApiKey` = `"v1:"` + standard base64 (with padding) of `nonce (12 bytes) || ciphertext ||
     tag (16 bytes)`; no associated data;
   - the plaintext is the new API key (UTF-8).
   Reference implementation: `internal/pairing.OpenRotatedKey`; a standard-library-only version is
   in `internal/httpapi/agent_key_rotation_test.go`. A value that does not open (tag mismatch)
   must be ignored; never fall back to anything else.
3. **Persist the new key durably** (OS keychain/keystore, or the agent's config) *before* using it.
4. **Adopt it** by sending the next request with the new key. The server's first successful key
   lookup for a rotation-minted key adopts it: it revokes every older key of the pairing at once
   (`KEY_ADOPTED` in the pairing audit log), without waiting for the grace window. From then on
   the old key gets `401`. Any agent endpoint adopts; a handshake is the natural choice because it
   also confirms `currentKeyId` = the new `keyId`.

**Threat model.** The sealed copy opens for whoever holds the current key, and that holder can also
adopt the new key. A leaked key can therefore be escalated to the newest key, and the legitimate
device locked out mid-grace. Rotation alone does not evict a leaked key: revoke the pairing and
re-pair the device.

A device that misses the grace window entirely gets `401` on its old key and cannot fetch the new
one; the operator re-pairs it (the pairing's credentials show the newest key). Client follow-ups:
branchdam-agent (A17) and branchdam-mobile (M13).

**Not a resume mechanism, despite the request fields' names.** `lastProcessedEventUuid` is accepted
and parsed but never read by the handler
(`internal/httpapi/agent_handshake.go`'s `handleAgentHandshake`) -- it has no effect on the response
or on server state. `clientVersion` is only recorded and compared with `minClientVersion` (above). `pendingEventsCount` is a **server-global** PENDING count, not scoped to the
calling agent. `acknowledgedEventUuid` only ever names the agent's most recent `PROCESSED` row --
a `FAILED` row is silently skipped, so its presence does not mean "everything up to here
succeeded" (`failedEventsCount` says whether any of the agent's events failed). The handshake
does not say which events failed; an admin sees them on the server's Processing page (see
"Processing and retries" under section 2).

---

## 2. Event Submission (`POST /api/v1/agent/events`)

**Request (`AgentEventInput`):**
```json
{
  "eventUuid": "018f2346-789a-7bcd-ef01-23456789abcd",
  "agentId": "workstation-macbook-01",
  "eventType": "EVENT_NODE_CREATED",
  "payload": "{\"nodeUuid\":\"018f...\",\"filePath\":\"/storage/staging/clip.mov\",\"fastHash\":\"a1b2c3d4e5f60718\"}"
}
```

**Response (`AgentEventOutput` - Status 202 Accepted):**
```json
{
  "eventId": "018f2346-789a-7bcd-ef01-23456789abcd"
}
```

**Transport-level Idempotency:** Clients may supply a client-minted `eventUuid` (UUIDv7 recommended).
When `eventUuid` is provided, `POST /api/v1/agent/events` performs duplicate detection backed by the
`event_queue.event_uuid` unique constraint. If this device already had an event with the same `eventUuid`
and `eventType` accepted, the endpoint returns `202 Accepted` with the existing `eventId` without enqueuing
a duplicate row. A different `eventType`, or an `eventUuid` another device already used, returns
`409 EVENT_UUID_CONFLICT`.
If `eventUuid` is omitted (legacy callers), the server mints a new UUIDv7.

**Processing and retries.** `internal/agent.Drainer` applies queued events asynchronously,
oldest first. An event that fails with a *fatal* error (malformed payload, invalid identifier,
ownership refusal, cycle, read-only target, ...) is marked `FAILED` on the first attempt. Any
other failure is *retryable*: the row stays `PENDING` and is deferred via
`event_queue.next_attempt_at` by an exponential backoff -- 5s after the first failed attempt,
doubling per attempt, capped at 1 hour -- and is marked `FAILED` only after 20 attempts (roughly
ten hours). A `FAILED` event is listed with its error and `agentId` on the server's Processing
page under "Agent events", where an admin can re-queue it with a fresh retry budget. A move,
delete or restore that a newer change to the same node has overtaken (a later processed event, or
the node being created, moved, trashed or restored since, by `/agent/rebase` or in the web UI) is superseded: it cannot be re-queued, and a
re-queued event is checked again before it is applied. A deferred row does not block the events
behind it. This is what lets a Tier-3
`EVENT_PATH_REBASED`/`EVENT_NODE_MOVED` sent while the agent is still copying the file into the
archive (`ErrArchiveFileNotYetPresent`) succeed once the copy lands, instead of failing within
seconds.

### 2.1. Resolve snapshot (`POST /api/v1/agent/resolve-snapshot`)

This is a synchronous, authenticated machine-agent operation, unlike the
asynchronous event queue. A `200 OK` confirms that all graph changes committed
in one transaction; a failed/incomplete request changes no edges. The body is
ordinary JSON (not the double-encoded `/events` envelope):

```json
{
  "agentId": "workstation-01",
  "scopeId": "<lowercase SHA-256 hex of credential-free database identity>",
  "timelines": [{
    "timelineId": "<Resolve timeline ID>",
    "nodeUuid": "<deterministic virtual UUID>",
    "filePath": "/virtual/resolve/<uuid>",
    "displayName": "Resolve: Master",
    "evidenceJson": {"timelineName": "Master"}
  }],
  "memberships": [{
    "timelineId": "<Resolve timeline ID>",
    "mediaFilePath": "D:\\Videos\\clip.mov",
    "sourceNodeUuid": "<indexed media UUID>",
    "evidenceJson": {
      "timelineId": "<Resolve timeline ID>",
      "mediaFilePath": "D:\\Videos\\clip.mov",
      "mediaFilePaths": ["D:\\Videos\\clip.mov", "D:\\Videos\\CLIP.mov"],
      "placements": [{"itemId": "<Resolve item ID>", "clipName": "clip.mov"}]
    }
  }],
  "legacyTimelineNodeUuids": [],
  "retireScopeId": ""
}
```

An unresolved membership omits `sourceNodeUuid` and `evidenceJson`; it remains
present in the database snapshot and protects its existing edge from removal.
For a previously resolved membership, `evidenceJson.mediaFilePaths` records
all original Resolve path aliases that were merged into the edge. An unresolved
membership protects the edge when its path matches either the primary
`mediaFilePath` or one of those recorded aliases. A path that has never been
recorded in the edge's evidence cannot be associated with that edge while it
is unresolved, so it does not suppress reconciliation of an unrelated removal.
A resolved membership whose `sourceNodeUuid` is unknown to the server, or names
a node that is not `ACTIVE` or `HIDDEN` (trashed or missing, for example), is
treated as unresolved too: it is counted in `unresolved`, its existing edge is
neither detached nor refreshed, and the other memberships are processed. It is
not a `SNAPSHOT_CONFLICT`. An unknown UUID names no node, so only the path
rules above can match it to an existing edge.
Resolved memberships must be unique by `(timelineId, sourceNodeUuid)`; agents
merge path aliases and repeated placements into one membership. Duplicate
source memberships are rejected before the transaction begins.
The server creates/updates Resolve timeline nodes, creates or refreshes
`PROJECT_SIDECAR` edges owned by `resolve_project_db`, and makes absent
unreviewed edges inactive (`is_active=0`) while retaining rows for audit.
Timeline evidence uses the `resolve_snapshot_evidence` metadata source, kept
separate from legacy queued-event metadata so a draining old event cannot
overwrite the synchronous snapshot slot.
Human-reviewed `CONFIRMED`/`REJECTED` edges are never changed; the response's
`reviewedConflicts` count prompts manual resolution. `legacyTimelineNodeUuids`
claims processed virtual-node events from the same agent during migration.

A successful snapshot may contain no timelines or memberships. This is
authoritative for the agent scope: prior automatic Resolve edges are
deactivated while virtual timeline nodes and human-reviewed edges are retained.
Failures while reading or transporting the snapshot happen before this
reconciliation and must not be represented as an empty snapshot.

They are deliberately reconciled with an empty desired set: current timelines
are already present in `timelines`, while obsolete or old-identity nodes are
retired atomically after their replacement edges are established.
`retireScopeId` deactivates unreviewed edges from a previously synced database
scope after a database switch. At most 10,000 memberships/timelines/legacy IDs
are accepted; oversized snapshots fail closed rather than truncating and
removing edges.

The response fields are `created`, `refreshed`, `removed`, `unchanged`,
`unresolved`, `reviewedConflicts`, and `matchedByFastHash`, `matchedByPath` and `matchedByName`
(member paths the server matched, by how). The request's `agentId` must match the
machine principal attached to the paired device that authenticated the
request -- issue #453 PR F removed the legacy env-bootstrap carve-out, so
there is no remaining path where a single credential can drive an arbitrary
`agent_id`. Timeline paths must resolve through a virtual `storage.Guard`
location.

Migration 26 retains inactive edges for audit. Its down migration refuses to
run while any inactive edge exists because the older schema cannot represent
that state; restoring a pre-migration backup is the safe rollback in that case.

#### Matching clips by fast hash (`resolveClipMatching`)

Send these fields only to a server that lists the capability. On a member it could not identify (no
`sourceNodeUuid`), a device may send `fastHash` (xxHash64, 16 hex characters) and `sizeBytes`; both
are ignored when `sourceNodeUuid` is set. The server matches them against `ACTIVE` and `HIDDEN`
nodes with that fast hash and exact size (current, or from before an in-place rewrite). An unknown
size on either side is no hash match. Originals outrank published copies, and only a single remaining
node is a match; otherwise the path step below still applies. A match is never disclosed: the
response carries counts only.

A member matched by fast hash creates a `resolve_project_db` edge with confidence `0.95`, `AUTO_ACCEPTED`, whose
evidence has `"matchedBy": "fast_hash"`. It is the member's `evidenceJson` when sent (validated like
a resolved member's), else `mediaFilePath` and `timelineId`. Several paths matching one node, or
matching a node the device identified in the same timeline, make one edge; the paths are recorded in
`mediaFilePaths` (and in `fastHashPaths` on an edge the device identified), and stay recorded while
later snapshots list them without identifying them. A match never lowers an edge's confidence, a
later `sourceNodeUuid` for the same pair raises an unreviewed edge to `1`, and `CONFIRMED` and
`REJECTED` edges are not changed. A match also never removes a stronger edge recorded for the same
path, fails the snapshot over another resolver's edge (it is left as is), or adds an edge that would
close a lineage cycle (the member stays unresolved).

`"dryRun": true` does the same work, rolls it back and returns the counts.

#### Matching clips by path or file name

A member that still has no source after `sourceNodeUuid` and the fast hash is matched by its
`mediaFilePath`, whether or not it sends hash fields; the device sends nothing extra. The rules are
those of project-file references: backslashes are accepted, then the exact path, the operator's
`pathRewrites` and earlier paths are tried, and last the file name (case-sensitive). Only `ACTIVE`
and `HIDDEN` files with the same extension are candidates, never a virtual node. Originals outrank
published copies, and an ambiguous path or name is no match. A member with both `fastHash` and
`sizeBytes` is never matched by name alone: the server does not have the bytes the device read.

| Matched by | `matchedBy` | Confidence | Review state |
|---|---|---|---|
| exact, rewritten or earlier path | `path` | `0.95` | `AUTO_ACCEPTED` |
| file name only | `file_name` | `0.70` | `NEEDS_REVIEW` |

The fast-hash rules above on evidence, several paths, stronger edges, other resolvers and cycles
apply to these matches too, except that a member without hash fields whose `evidenceJson` does not
name its own path and timeline has that evidence ignored rather than refused. A later `sourceNodeUuid`
or fast-hash match for the same pair raises an unreviewed edge to its confidence and to
`AUTO_ACCEPTED`; a match that raises no confidence leaves the review state, so a reset review stays in
the queue. A removed edge that only a file name finds again returns as a new proposal (`0.70`,
`NEEDS_REVIEW`). A `REJECTED` pair is not proposed again, a `CONFIRMED` one is left alone, and an edge
stays when its name later becomes ambiguous.

#### Render jobs (`resolveRenders`)

Send `renders` only to a server that lists the capability: one entry per finished job of Resolve's render queue
whose output is a finished film.

```json
"renders": [{
  "jobId": "<UUID of the render job>",
  "timelineId": "<a timelineId of this request>",
  "fastHash": "<xxHash64 of the output file, 16 hex characters>",
  "sizeBytes": 1468006400,
  "renderedAtUnix": 1760616000,
  "durationSeconds": 93.4,
  "mediaFilePaths": ["D:\\Videos\\clip.mov"]
}]
```

`durationSeconds` is the length of the job's frame range and `mediaFilePaths` are the clips inside that range,
spelled as in `memberships`. An entry with a missing or invalid field, an unknown `timelineId`, an empty path or
a repeated `jobId` is `400 VALIDATION_FAILED`. More than 10,000 entries, or paths in all entries together, is
`413`.

The server stores each job per agent, `scopeId` and `jobId`. The first version received is kept, so a later
change of the timeline does not change what a film was made from, and the job stays after Resolve drops it. Every
snapshot looks at all stored jobs of its agent and scope again, so a film or a clip that arrives later is linked
too, whether or not the request still lists the job. Jobs stay under the `scopeId` they were sent with: after a
database switch (`retireScopeId`) the old scope's jobs are no longer looked at.

The film is found like a clip matched by fast hash (exact hash and size, `ACTIVE` or `HIDDEN`, originals before
published copies, exactly one). It must also be a video whose probed duration is known and within 0.2 seconds of
`durationSeconds`; a file exported from a single clip is shorter and is left alone. The match is marked as a
film, without being moved, and gets a `USED_IN` edge (resolver `resolve_render`, confidence `1`, tier `1`,
`AUTO_ACCEPTED`) from each clip whose active `PROJECT_SIDECAR` edge of that timeline names one of the stored
paths and is `AUTO_ACCEPTED` or `CONFIRMED`. A `NEEDS_REVIEW` edge links nothing until it is confirmed. When a
clip is rejected on the timeline of any job that wrote the film, the next snapshot deactivates the unreviewed
`resolve_render` edge and none is made. `CONFIRMED` and `REJECTED` `USED_IN` edges and those of other resolvers
are never changed, and a clip and film that a `FINAL_EXPORT` edge already joins get no second relationship.

The response adds `filmsLinked` (stored jobs whose film was found) and `usedInCreated` (links added or restored
by this request). Neither the film nor the clips are named. `dryRun` covers renders as well.

#### Films found by timeline name

A request needs no new field for this. After reconciling, the server looks for a film for each timeline of the
request that has no `USED_IN` edge in any review state and no render job matched to a film. The timeline name
(`displayName` without `Resolve: `) is compared with the file names of live videos, ignoring case and extension,
with and without a trailing run of 8 digits. Default names such as `Timeline 1` are skipped. A video counts only
when it is not a published copy, has no camera model, is no clip of any timeline (no `PROJECT_SIDECAR` edge
into one) and has no clips linked by a manifest, a render job or an earlier confirmation. An unreviewed suggestion
for a file that was replaced since does not stop a new one.

When exactly one timeline and one such video have the name, the server adds one `USED_IN` edge from the timeline
to the video (resolver `resolve_timeline_name`, confidence `0.60`, tier `3`, `NEEDS_REVIEW`, evidence
`"matchedBy": "timeline_name"`). Nothing is marked as a film and no clip is linked until a person confirms it. A
rejected suggestion is not made again and links nothing.

The next snapshot that lists the timeline after the confirmation marks the video as a film and links the clips of
the timeline's current `AUTO_ACCEPTED` or `CONFIRMED` edges to it, with the same rules as render jobs and resolver
`resolve_timeline_name`. This happens once: a later change of the timeline changes nothing. A film that got its clips otherwise by then
is only marked. While the timeline has
no such clip edge, the server tries again on the next snapshot.

The response adds `filmsSuggested`, and `usedInCreated` includes the links made this way. `dryRun` covers both.


---

### 2.2. Catalog snapshot (`POST /api/v1/agent/catalog-snapshot`)

A synchronous snapshot of what one desktop photo catalog (Luminar Neo first)
says about the nodes the server knows: star ratings, pick and reject flags,
colour labels and edit state. Agent auth, like the other `/api/v1/agent/*`
routes: a browser session, a user token or a request without a valid
`X-API-Key` gets `401 AUTH_INVALID_KEY`; any other principal that reaches the
handler gets `403 AUTH_FORBIDDEN`. Everything commits in one transaction.

```json
{
  "catalog": { "app": "luminar-neo", "key": "<stable hash of the catalog path>" },
  "complete": true,
  "items": [{
    "nodeUuid": "<node UUID>",
    "rating": 5,
    "pick": "pick",
    "colorLabel": "Red",
    "edit": { "editedAt": 1797718673, "tools": ["AIEnhanceAdjustmentLayer"] }
  }]
}
```

Response (`200`): `{"applied": 1, "skippedUnknownNode": 0, "skippedInvalid": 0, "removed": 0}`.

- `catalog.app` is on an allow-list (`luminar-neo`, and `xmp-sidecar` for the
  edits a desktop agent reads from XMP sidecars; `catalog.Apps`). Both project
  the same way. `catalog.key`
  is 1 to 128 printable characters; `(app, key)` identifies one catalog.
- Every item field except `nodeUuid` is optional or null. `rating` is an
  integer 0 to 5 (0 or absent is none). `pick` is `"pick"`, `"reject"` or null.
  `colorLabel` is one of `Red`, `Yellow`, `Green`, `Blue`, `Purple` (any case).
  `edit.editedAt` is unix seconds; `edit.tools` has at most 50 entries of 1 to
  64 printable characters.
- Item input is untrusted. An item whose `nodeUuid` is unknown, or names a node
  that is archived, trashed or superseded, is counted in `skippedUnknownNode`.
  An item with an invalid value, a bad UUID or a `nodeUuid` already seen in the
  request (the first item wins) is counted in `skippedInvalid`. Neither fails
  the request.
- `complete: true` means the items are everything this catalog says: this
  catalog's annotations of nodes the request does not name are removed
  (`removed`), with their projected rows. A node named by a skipped item keeps
  its existing annotation. `complete: false` only upserts the given items. Other
  catalogs' annotations are never touched.
- A malformed body or envelope is `400 VALIDATION_FAILED`; more than 50 000
  items is `413 PAYLOAD_TOO_LARGE` and changes nothing.

The server stores one `catalog_annotations` row per `(app, key, node)` and
projects it: `rating`, `pick` and `colorLabel` into the `rating`, `pick` and
`label` asset fields (source `catalog`, precedence user > catalog > assistant >
embedded), a pick or reject also into the tag `pick` or `reject` (source `catalog`, precedence user >
assistant > catalog > embedded > auto > lineage; a tag the user removed is never
projected back). When several catalogs annotate a node, the catalog whose
annotation changed most recently and holds a non-empty value for a field wins
that field: a catalog that clears a field (rating 0, no pick, no label) stops
contributing it, so an older catalog's value for the node shows through. Edit state is kept in `catalog_annotations`
only. See [schema.md](schema.md) "Tags and annotations".

## 3. Event Payloads (`payload` JSON)

> **`storageLocationId` / `newStorageLocationId` / `targetStorageLocationId` are advisory and
> ignored.** `storage.Guard` exposes no lookup-by-ID, so a payload-supplied location ID is
> fundamentally unverifiable server-side; `storage_location_id` is always re-derived from the
> event's own file path via `storage.Guard.Resolve`. The fields are kept in the wire format so
> an existing agent payload still parses, but the server never trusts them. Similarly,
> `EVENT_EDGE_ATTACHED`'s `reviewState` is advisory and ignored for `AUTO_ACCEPTED`/empty (the
> server always derives `AUTO_ACCEPTED` vs. `NEEDS_REVIEW` from `confidence` and `tier` via the
> same per-tier threshold every other resolver uses, and from node ownership -- see §3.2) and is
> an outright error for `CONFIRMED`/`REJECTED` -- a human review decision is never the agent's to
> make.
>
> **A rebase targeting an `ARCHIVED` or `TRASHED` node_uuid always fails.** `EVENT_NODE_MOVED`,
> `EVENT_PATH_REBASED`, and `POST /api/v1/agent/rebase` all refuse to rebase a node whose
> `lifecycle_state` is `ARCHIVED` or `TRASHED`. An `ARCHIVED` node_uuid identifies a superseded
> version and a `TRASHED` one a deleted asset; a rebase sets the node `ACTIVE`, so it would
> resurrect either one. Restoring from trash is a human action in the web UI, or a device's `EVENT_NODE_RESTORED` for a trash that device caused (§3.7).
> `EVENT_NODE_MOVED`/`EVENT_PATH_REBASED` mark the event `FAILED` with `error_log` describing the
> refusal (`node is archived` / `node is trashed`); `POST /api/v1/agent/rebase` returns
> `404 Not Found` for both. An agent holding a stale `node_uuid` should treat either as terminal,
> not retry.
>
> **A device may only rebase, move or delete nodes it created itself.** The server records which
> paired device created each node (via `EVENT_NODE_CREATED`, `EVENT_VIRTUAL_NODE_CREATED`, an
> insert-on-unknown `EVENT_PATH_REBASED`/`POST /api/v1/agent/rebase`, or `POST /api/v1/agent/upload`
> that created a new node). `EVENT_NODE_MOVED`, `EVENT_NODE_DELETED`, `EVENT_PATH_REBASED` (on an
> existing node) and `POST /api/v1/agent/rebase` refuse any other node -- server-scanned nodes, web
> uploads and other devices' nodes: events are marked `FAILED` (not retried) and the HTTP endpoint
> returns `403 Forbidden`. `EVENT_EDGE_ATTACHED` into a child the device did not create is accepted
> but stored `NEEDS_REVIEW` (see §3.2). A content-dedup hit on upload points at somebody else's
> node and is not claimed by the uploader. Nodes created before this rule existed are attributed
> from their processed creation event when it is still in the queue; otherwise no device owns them.
>
> **Content dedup records a UUID alias.** An `EVENT_NODE_CREATED` (or an insert-on-unknown
> `EVENT_PATH_REBASED`) whose `fullHash` already belongs to a live (`ACTIVE`/`HIDDEN`) node does
> not create a second node. The device's `nodeUuid` is recorded instead as an alias of the
> existing node (`node_uuid_aliases`), so the device's follow-up calls naming its own UUID still
> resolve: `EVENT_EDGE_ATTACHED` attaches to the existing node; `EVENT_PATH_REBASED`,
> `EVENT_NODE_MOVED`, `EVENT_NODE_DELETED` and `POST /api/v1/agent/rebase` are acknowledged
> without changing the existing node (it is not the device's -- deleting a duplicate never trashes
> the original); `POST /api/v1/agent/node-status` reports the existing node's state. Only the
> device that recorded an alias can resolve it; for any other device the UUID is unknown.
>
> **Identifiers are validated.** `nodeUuid` must be a canonical UUID and `fullHash` 64 lowercase
> hex characters (`400 Bad Request` on the HTTP endpoint, a permanent event failure otherwise). A
> node's existing `full_hash` is never replaced by a different value (`409 Conflict` /
> permanent event failure); repeating the same value is accepted.

### 3.1. `EVENT_NODE_CREATED`

`internal/agent/types.go`'s `NodeCreatedPayload` is normative -- 20 fields in total (excluding
the deprecated, ignored `storageLocationId`); [contract/fixtures/event_node_created.json](contract/fixtures/event_node_created.json) shows
every one. Every field past `fastHash` is optional (a normal
scan-side probe failure or a client that can't compute one simply omits it), but omitting all of
them just means an agent-ingested master carries none of the promoted metadata a scan would
have given it.

```json
{
  "nodeUuid": "018f...",
  "filePath": "/storage/staging/raw_001.arw",
  "fileName": "raw_001.arw",
  "fileExt": ".arw",
  "sizeBytes": 48291040,
  "mtimeUnix": 1723985000,
  "fastHash": "0123456789abcdef",
  "fullHash": "b3f1c4d9e2a7568013c9a4d2e8f7b1063c5a9d7e2f4b8016938ac1d4e7f2b09a",
  "phash": 1152921504606846975,
  "cameraModel": "ILCE-7RM5",
  "cameraSerial": "4401923",
  "lensModel": "FE 24-70mm F2.8 GM II",
  "capturedAtUnix": 1723984900,
  "originalDocumentId": "xmp.did:018f2345-original",
  "documentId": "xmp.did:018f2345-current",
  "derivedFromId": "xmp.did:018f2345-parent",
  "filenameStem": "raw_001",
  "gpsLatitude": 48.858222,
  "gpsLongitude": 2.2945
}
```

### 3.2. `EVENT_EDGE_ATTACHED`

`sourceNodeUuid` is the parent and `targetNodeUuid` the child. Edges drive `graph_status`, metadata
inheritance and the Tier-3 ancestor walk that authorises prune, so the server holds a device to
these rules (issue #504). Every violation marks the event `FAILED` without retry:

- **UUIDs only.** Both nodes are named by canonical UUID. `sourceNodeId`/`targetNodeId` (integer
  row IDs) are refused if present at all, even next to valid UUIDs.
- **`relationshipType`** must be one of `DERIVED_FROM`, `FINAL_EXPORT`, `PROXY_OF`,
  `PROJECT_SIDECAR`, `DUPLICATE_OF`, `FRAME_OF`, `CAMERA_PAIR`, `USED_IN` (from a clip, the source,
  to a finished film, the target). Empty defaults to `DERIVED_FROM`.
  An edge with resolver `android_camera_pair` and type `DERIVED_FROM` (the phone's in-camera
  RAW+JPEG pair) is stored as `CAMERA_PAIR`, which never authorises pruning; the contract and the
  app are unchanged.
- **`tier`** is clamped to 1 or 2 (0 or absent means 1, anything above 2 is stored as 2). Tier 3's
  lower auto-accept threshold belongs to the server's own heuristics.
- **`confidence`** is required, in `(0, 1]`, and must be `>=` the `needsReviewFloor` (0.50).

How the edge is stored depends on who created the **target (child)** node:

- **The device created the target:** `reviewState` is `AUTO_ACCEPTED` when `confidence` reaches
  the tier's threshold (0.90 for tiers 1 and 2) and `NEEDS_REVIEW` below it, whoever created the
  source. An agent-created derived file pointing at a server-scanned master works as before.
- **The device did not create the target** (a server-scanned file, a web upload, another device's
  node): the edge is still recorded, but always `NEEDS_REVIEW`, whatever its confidence. It shows
  up in the review queue and authorises nothing -- no prune (a `NEEDS_REVIEW` edge never
  authorises one), no metadata inheritance -- until a human confirms it.

An edge that already exists is never overwritten, so a human `CONFIRMED`/`REJECTED` decision
always stands.

```json
{
  "sourceNodeUuid": "018f...-parent",
  "targetNodeUuid": "018f...-child",
  "relationshipType": "DERIVED_FROM",
  "confidence": 0.95,
  "tier": 2,
  "resolver": "xmp",
  "evidenceJson": {"xmpDocumentId": "xmp.did:12345"}
}
```

### 3.3. `EVENT_NODE_MOVED`

```json
{
  "nodeUuid": "018f...",
  "newFilePath": "/storage/staging/renamed_clip.mov",
  "newFileName": "renamed_clip.mov",
  "mtimeUnix": 1723985100
}
```

### 3.4. `EVENT_NODE_DELETED`

Every device delete carries a **scope**, the optional `scope` field of the payload:

- `"here"`: the file was removed on the device only. The event is marked `PROCESSED`; the server
  leaves the node, its file and linked exports untouched and records an `agent.deletion_ignored`
  activity audit entry with the device ID and server asset ID.
- `"everywhere"`: also trash the asset on the server (below). The device **need not own** the node:
  it may trash an asset another device or the server's own scan created. If the uuid is an alias
  (the device's upload was content-deduplicated onto an existing node, see `EVENT_NODE_CREATED`),
  the **canonical** node it was aliased onto is trashed. When the event newly trashes the node, the server records an
  `agent.deletion_applied` activity audit entry (`details`: `agentId`, `assetId`) and sets
  `node_trash_times.trashed_by_agent_id` to the device's agent ID. That column stays `NULL` for a
  trash from the web UI, MCP or the API, and is left alone for a node that was already trashed.
- `"review"`: keep the file, hide it from Immich and put it on the review list
  (`docs/curation.md` 6.3). Nothing is trashed. As with `everywhere`, the device **need not own**
  the node and an alias uuid acts on the canonical node. An open `DEVICE_DELETE` candidate is
  opened (or the device added to the one already open) and audited as `agent.deletion_review`. A
  manual publish on the file still wins, and edits of the file are not hidden. While publishing
  is off the candidate is kept and takes effect once it is turned on. A node that cannot be listed (trashed, or a companion
  file) records `agent.deletion_ignored`. `EVENT_NODE_RESTORED` from the same device withdraws the
  candidate; if another device also deleted the file, it stays until that one restores it too.
- **No `scope`** (older clients): the pairing's `delete_default` decides (see the handshake's
  `deleteAction`). `trash` behaves as `everywhere`; `hide_and_review` behaves as `review`, but
  only for nodes this device created; `ignore` and `ask` behave as `here`, because an old client
  cannot be asked. This legacy path keeps the earlier rules: only the device that
  created a node may report its deletion (the event fails
  permanently), and a content-deduplicated alias uuid is acknowledged without touching the
  canonical node.

Any other `scope` value is a malformed payload (the event fails permanently). `EVENT_NODE_DELETED`
for an unknown uuid fails with node-not-found whatever the scope.

Applying `everywhere` runs the existing soft delete:
- Sets `media_nodes.lifecycle_state = 'TRASHED'` (user-initiated; `MISSING` is reserved for
  scan-detected disappearance) and purges `remote_sync_state`.
- Trashes Tier-3 and read-only assets logically, leaving their files at the original paths.
  For files eligible for a move, the server uses `.trash/<rel_path-stem>.<node-uuid><ext>`
  in the storage location. Automated pruning ages those copies from the trash time in
  `node_trash_times`, using `trash.retentionDays` (30 days by default).
- Purges linked Tier 2 Immich exports immediately (moving export files into `.trash/` and deleting
  sync state) and triggers an Immich library rescan so the asset disappears from galleries right away.
  A copy written or adopted by publishing ([`curation.md`](curation.md) 4) is not moved here: the
  publish reconciler removes it shortly afterwards, and publishes it again if the asset is restored.
  Only exports linked by an `AUTO_ACCEPTED` or `CONFIRMED` `FINAL_EXPORT` / `immich_export` edge are
  purged; a `NEEDS_REVIEW` or `REJECTED` link is never followed, and neither is a `frame_set_result` link
  to a timelapse or panorama the camera rendered.

```json
{
  "nodeUuid": "018f...",
  "scope": "everywhere"
}
```

### 3.5. `EVENT_PATH_REBASED`

```json
{
  "nodeUuid": "018f...",
  "targetFilePath": "/storage/exports/final_cut.mov",
  "targetFileName": "final_cut.mov",
  "mtimeUnix": 1723985200,
  "sizeBytes": 104857600
}
```

`sizeBytes` is optional: a value greater than zero replaces the stored size.

### 3.6. `EVENT_VIRTUAL_NODE_CREATED`

Creates a virtual media node representing an integration project timeline (Resolve, Premiere, FCPXML). The node's `file_path` uses a conventional absolute prefix under the `resolve-virtual` storage location; Guard resolves it lexically without filesystem I/O.

**Payload fields:**

| Field | Type | Required | Description |
|---|---|---|---|
| `nodeUuid` | string | yes | Deterministic UUID (SHA256 of agentId + timelineName + databaseURL) |
| `filePath` | string | yes | Must resolve to a `virtual` storage location. Agent convention: `/virtual/resolve/<agentID>/<sanitized-name>-<8-hex hash>` (e.g. `/virtual/resolve/workstation-01/My%20Documentary-a2bb3478`) |
| `displayName` | string | yes | Human-readable label shown in the asset graph (uses raw timeline name) |
| `projectType` | string | no | One of `resolve_project`, `premiere_project`, `fcpxml_bundle`. Empty accepted for backward compat |
| `evidenceJson` | object | no | Optional evidence, a raw JSON object (timeline-level metadata) -- not a JSON-encoded string |

```json
{
  "nodeUuid": "018f...",
  "filePath": "/virtual/resolve/workstation-01/My%20Documentary-a2bb3478",
  "displayName": "Resolve: My Documentary",
  "projectType": "resolve_project",
  "evidenceJson": {"schemaMapping": "resolve-projectdb-1", "databaseUrl": "postgresql://...", "timelineName": "My Documentary"}
}
```

**Fatal errors (no retry):**
- `ErrVirtualPathNotVirtual`: `filePath` resolves to a non-virtual storage location
- `ErrCrossAgentCollision`: `filePath` already exists for a different agent
- `ErrMalformedPayload`: missing `nodeUuid` or `filePath`

### 3.7. `EVENT_NODE_RESTORED`

The device restored an asset from its own recycle bin. The payload has the same shape as
`EVENT_NODE_DELETED` without a scope:

```json
{
  "nodeUuid": "018f..."
}
```

The server restores the asset only when **this device caused the trash**: the node is `TRASHED` and
`node_trash_times.trashed_by_agent_id` equals the event's agent ID (set by an `EVENT_NODE_DELETED` with
scope `everywhere`, see §3.4). The restore is the one the web route runs: the file moves back from
`.trash/` to its path, the node is `ACTIVE` again and the linked exports that trash cascaded to are
restored. The server records an `agent.restore_applied` activity audit entry (`details`: `agentId`,
`assetId`).

A restore also takes back this device's `review` delete (§3.4): the open `DEVICE_DELETE` candidate
is withdrawn, the file returns to Immich and `agent.restore_applied` is recorded. While another
device that deleted it has not restored it, the candidate stays (`agent.restore_ignored`,
`deleted_by_other_device`).

Every other case is acknowledged (the event is `PROCESSED`, nothing changes) and recorded as an
`agent.restore_ignored` entry whose `details` also carry a `reason`:

| `reason` | Case |
|---|---|
| `trashed_by_other` | The node is trashed, but by the web UI, MCP, the API, a scan or another device. |
| `not_trashed` | The node is not trashed (already restored, or never trashed). |
| `deleted_by_other_device` | Another device's `review` delete still hides the file. |
| `archived` | The node is `ARCHIVED` (a superseded version); a device never restores one. |
| `purged` | The trash copy was permanently deleted by retention. |
| `trash_file_missing` | The file is gone from `.trash/`. |
| `superseded` | A newer version replaced the node. |
| `path_occupied` | Another live asset now occupies the node's path. |

An alias uuid (the device's upload was content-deduplicated onto an existing node, see §3) resolves
to the canonical node, which is restored when this device caused its trash. An unknown uuid fails
with node-not-found, as for `EVENT_NODE_DELETED`. A malformed payload fails permanently. No new
error code is added.

---

## 4. Direct Streaming Upload (`POST /api/v1/agent/upload`)

After authorization, uploads have no total transfer deadline. `http.readTimeoutSecs`
(default 15 seconds) bounds each body read while waiting for more data; it is
refreshed for every read and suspended during storage/metadata processing. The
ordinary write deadline is suspended until processing finishes. Reverse proxies
can still enforce their own request deadlines; configure those for the largest
clip and slowest supported link. The same policy applies to browser multipart
uploads (`POST /api/v1/upload`) and to the resumable (tus) mounts under
`/api/v1/agent/uploads/tus` and `/api/v1/uploads/tus`: each body read has its own idle budget, and
the total transfer has no deadline of its own.

Mobile companion apps and modern workstation agents stream raw binary media directly to the
server's Master Archive without intermediate staging mounts.

**Headers:**
- `X-Filename`: Original filename (e.g. `PXL_20260829_120000.jpg`).
- `X-Camera-Model`: Optional device model (e.g. `Pixel 9 Pro`). When omitted or empty and
  `ingest.namingTemplate` applies, the server probes the staged file with `exiftool` (falling back
  to `unknown_camera`). Client-supplied values win, except for companion files (`.xmp`, `.srt`,
  `.lrf`, `.aac`), which are placed in their matching master's directory regardless of camera model. A
  matching master is an already-uploaded, live file in the same storage location
  uploaded by the same device (or user, for non-agent uploads) whose stem (or full filename for
  `<name>.<ext>.xmp`) matches case-insensitively. An `.aac` companion requires a video match
  and prefers other video extensions over `.lrf`. Other companions require a non-companion
  match. The newest node ID wins among equally preferred matches. If none matches, the
  normal template applies.
- `X-Capture-Timestamp`: Optional capture Unix timestamp, used only when the file has no embedded
  capture time. The server dates an upload by, in order: the file's own EXIF/QuickTime time, this
  header, a date in the file name (WhatsApp `IMG-YYYYMMDD-WAnnnn`, `Screenshot_...`, `PXL_...`,
  `IMG_YYYYMMDD_HHMMSS`; a date-only name means 12:00, and a name time has no offset, so it is read
  like a zone-less EXIF time), then the upload time. The winner is recorded as the asset's capture
  time source: `client`, `filename` or `upload_time` (EXIF values keep their own source). A
  companion file (`.xmp`, `.srt`, `.lrf`, `.aac`) placed with its matching master follows the
  master's folder whatever the header says, but its own stored capture time still follows the same
  order, so a header on a companion is recorded as its time with source `client`.
- `X-Source-Folder`: Optional name of the card folder the file came from (`001_0189`), the
  immediate parent only, never a path. With `X-Filename` it identifies a timelapse or panorama
  frame, whose set folder is kept in the rendered path (see
  [Timelapse and panorama folders](configuration.md#timelapse-and-panorama-folders);
  `contract/fixtures/frame_set_paths.json` lists the cases client and server must agree on). A
  value other than three digits, `_` and four digits is ignored without an error.
- `X-Blake3-Hash`: Optional pre-computed 64-character BLAKE3 hex digest for integrity verification.
- `X-Storage-Location-Id`: Optional target `storage_locations.id` (see the handshake's
  `storageLocations`). Omitted, empty or `0` = the first writable `TIER3_MASTER_ARCHIVE`. A read-only,
  inactive or non-Tier-3 location is refused before the body is read (`403 READ_ONLY_TARGET` for a
  read-only one, `400 VALIDATION_FAILED` otherwise, as is a malformed value).
- `X-API-Key`: Machine API key.

**Request Body:** Raw binary octet stream.

**Response (`AgentUploadResponse` - Status 201 Created, or `200 OK` on a content dedup):**
```json
{
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "status": "UPLOADED",
  "bytesWritten": 48291040,
  "blake3Hash": "b3f1c4d9e2a7568013c9a4d2e8f7b1063c5a9d7e2f4b8016938ac1d4e7f2b09a",
  "relativePath": "2026/2026-08-29_Pixel-9-Pro/PXL_20260829_120000.jpg"
}
```

When the uploaded bytes match an existing node by content, the server stores nothing new and
returns `200 OK` with `status: "DEDUPLICATED"` (and an `X-Dedup: true` header) pointing at the
existing node; that node is not claimed by the uploader. The optional `X-Source-Path-Hash`
header is also read.

"Match by content" includes the bytes a node arrived with before the server rewrote its file in
place (metadata inheritance), so re-importing the untouched original deduplicates too. In that case
`blake3Hash` (and the tus `X-Blake3-Hash` header) is **not** the hash that was sent: it is the
node's current hash, or empty while the rewritten file has none (it may stay empty on a node the
full hash policy does not cover). A client must not
treat that difference on a `DEDUPLICATED` answer as a failed upload, and it is no evidence that the
sent bytes are stored. The same match applies to `check-content` (§9) and to the content dedup of
`EVENT_NODE_CREATED` and `EVENT_PATH_REBASED`. `POST /api/v1/agent/rebase` matches current hashes
only. The old hash never makes a node `verified`; `node-status` `verified` and `fullHash` always
describe the node's current bytes. Before deleting a local copy, compare the local hash with
`ingestFullHash` when `node-status` returns one (§6), otherwise with `fullHash`.

**Content the server has trashed.** When no live node holds the bytes but a *trashed* node does
(`lifecycleState: TRASHED`, not yet purged), the upload creates nothing and answers exactly like a
live dedup: `200 OK`, `status: "DEDUPLICATED"`, `X-Dedup: true`, the trashed node's `nodeUuid` and
`relativePath`, and nothing is left in storage. The trashed node is not restored, not claimed and
not given an uploader: restoring stays an explicit action in the web UI. Phones and workstation
agents are treated alike, over the single-request and the resumable route. A client that predates
this reads `DEDUPLICATED` as "already on the server" and stops offering the file, which is the
wanted outcome; a newer client reads `lifecycleState` to mark it "trashed on server". A live match
always wins over a trashed one with the same content. Once the node is purged (its bytes removed
for good), the same content is new again and uploads normally (`UPLOADED`). Browser uploads
(`POST /api/v1/upload`) are unchanged: a deliberate human upload of trashed content still creates a
new live node.

Every `DEDUPLICATED` answer carries `lifecycleState`: `ACTIVE` or `HIDDEN` for a live match,
`TRASHED` for the case above. It is omitted on `UPLOADED`.

```json
{
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "status": "DEDUPLICATED",
  "bytesWritten": 0,
  "blake3Hash": "b3f1c4d9e2a7568013c9a4d2e8f7b1063c5a9d7e2f4b8016938ac1d4e7f2b09a",
  "relativePath": "2026/2026-08-29_Pixel-9-Pro/PXL_20260829_120000.jpg",
  "lifecycleState": "TRASHED"
}
```

`relativePath` is always relative to the node's storage location root, slash-separated -- on a
`DEDUPLICATED` answer it is the existing node's path within its location, not the name the
duplicate was sent under, and never an absolute path. When the existing node's path cannot be
stated relative to its location root, the field is empty rather than absolute.

---

## 4.1. Resumable Uploads (`/api/v1/agent/uploads/tus`)

`POST /api/v1/agent/upload` above is one request: a dropped connection means starting a
multi-gigabyte file over. The same install also speaks the open [tus 1.0.0](https://tus.io)
resumable-upload protocol on `/api/v1/agent/uploads/tus`, for any mature tus client (iOS, Android,
Flutter, browser). Both paths ingest identically: same target rules, same naming template, same
BLAKE3 verification, same lineage and Immich export side effects.

**Authentication:** the same paired-device key (`X-API-Key`) as every other agent route -- the mount
is under `/api/v1/agent`, so `AgentChain` authenticates it. Signed requests (`agent.signedRequests`)
do not apply to this path, exactly like `/api/v1/agent/upload`: the PATCH body is the media stream,
which the signature contract was never defined for. Every method (`POST`, `HEAD`, `PATCH`,
`DELETE`, `OPTIONS`) is authenticated; an unauthenticated request is `401`. The browser mount
`/api/v1/uploads/tus` is identical except for the identity: forward-auth/session instead of the
device key, with `POST`/`PATCH`/`DELETE` gated on admin (as the multipart upload is) and `HEAD`
available to any authenticated principal (it only ever reveals that principal's own uploads).

**Create an upload** -- `POST /api/v1/agent/uploads/tus`

| Header | Required | Meaning |
|---|---|---|
| `Tus-Resumable` | yes | `1.0.0` |
| `Upload-Length` | yes | total bytes; the same limit as the single-request upload (50 GiB), so `413` beyond it |
| `Upload-Metadata` | yes | tus base64 pairs (see below); `filename` is required |
| `Content-Type: application/offset+octet-stream` | optional | creation-with-upload: start sending bytes in the same request |

branchDAM reads these `Upload-Metadata` keys (all tus base64-encoded values):

| Key | Meaning |
|---|---|
| `filename` | **required.** Original filename (`PXL_20260829_120000.jpg`). Rejected with `400` if it contains a path separator or `..`. |
| `storageLocationId` | target `storage_locations.id`. Omitted = the first writable `TIER3_MASTER_ARCHIVE`. A read-only or non-Tier-3 location is refused at creation, before a byte is transferred. |
| `applyNamingTemplate` | `true` (default) renders `ingest.namingTemplate`; `false` stores under `relativePath` (or the location root). |
| `relativePath` | subdirectory when `applyNamingTemplate=false`; `400` if it escapes the location root. |
| `cameraModel` | optional device model, used by the naming template (`Pixel 9 Pro`). When omitted or empty and `applyNamingTemplate=true`, the server probes the staged file (falling back to `unknown_camera`); client-supplied values win, except companion files (`.xmp`, `.srt`, `.lrf`, `.aac`) follow their matching master's directory. |
| `capturedAt` | optional client capture time as a Unix timestamp. The server dates the file by, in order: the staged file's own embedded capture time, this value when non-zero (source `client`), a date in the file name (source `filename`), then the current UTC time (source `upload_time`), whether or not `applyNamingTemplate` is `true`. Companion files (`.xmp`, `.srt`, `.lrf`, `.aac`) follow their matching master's directory. |
| `sourceFolder` | optional card folder name (`001_0189`), as `X-Source-Folder` above. Ignored if it is not three digits, `_` and four digits. The browser's multipart upload takes it as the `sourceFolder` form field or query parameter. |
| `blake3` | pre-computed 64-character hex BLAKE3 of the whole file; the server verifies it at completion and responds `400` on a mismatch. A hash that already exists in the library still short-circuits to `DEDUPLICATED`. |
| `sourcePathHash` | SHA-256 of the device-side path, for `GET /api/v1/agent/source-status`. |

The response is `201 Created` with a `Location` header pointing at the upload resource. The
`Location` is host-relative -- a path such as `/api/v1/agent/uploads/tus/<id>`, never a
`scheme://host` URL -- which tus 1.0.0 allows. Resolve it against the base URL you sent the `POST`
to, so behind a TLS-terminating proxy it stays on the `https://` origin you used; the server does
not need to trust `X-Forwarded-*` headers for that. The browser mount answers the same way
(`/api/v1/uploads/tus/<id>`).

**Resume** -- `HEAD <Location>` returns the current `Upload-Offset`; `PATCH <Location>` with
`Upload-Offset` and `Content-Type: application/offset+octet-stream` appends from there. Any number of
chunks, of any size, in any number of connections, is fine; a dropped connection costs only the
bytes that did not arrive. `DELETE <Location>` abandons the upload and frees its partial data.

The final `PATCH` ingests the file before it responds (`204 No Content`), so a `204` means the asset
is committed. Its response carries the result in headers, which saves a follow-up query:

| Response header | Meaning |
|---|---|
| `X-Node-Uuid` | the ingested (or deduplicated) media node |
| `X-Upload-Status` | `UPLOADED` or `DEDUPLICATED` |
| `X-Lifecycle-State` | on `DEDUPLICATED` only: the matched node's state, `ACTIVE`, `HIDDEN` or `TRASHED` (same as `lifecycleState` of the single-request upload, §4) |
| `X-Blake3-Hash` | the server-computed BLAKE3 of the bytes it stored |
| `X-Relative-Path` | the node's path relative to its storage location root (the `relativePath` of `POST /api/v1/agent/upload`; on `DEDUPLICATED`, the existing node's). Each `/`-separated segment is percent-encoded with Go's `url.PathEscape` and the segments are joined by `/`, so a space or non-ASCII filename survives as a header; decode by splitting on `/` and path-unescaping each segment (`url.PathUnescape` or equivalent -- not a form decoder, which would turn a literal `+` into a space). Omitted when the path cannot be stated relative to the location root. |

**Statuses:** `400` invalid metadata/filename/path/hash, `401` unauthenticated, `403` read-only target
or non-admin browser principal, `404` unknown upload (including an upload that belongs to another
device -- an upload ID is 128-bit random and only its creator may read, extend or delete it), `409`
offset mismatch or already-complete upload, `413` the declared or sent length exceeds the limit,
`422` (`ERR_SKIPPED_FILE`) camera preview or index file rejected before transfer,
`429` too many partial uploads open for this principal, `503` no writable location configured or
resumable uploads disabled.
Each error body names a code: see [tus error codes](#resumable-tus-upload-error-codes).

The ingest runs before the final `PATCH` responds, so a `204` always means the asset is committed.
When it fails, that response carries an error status and a code from
[tus error codes](#resumable-tus-upload-error-codes), and nothing is committed: the bytes stay staged.
A later `HEAD` on such an upload re-runs the ingest before it answers (so it never reports a finished
upload that was not ingested), and a `PATCH` retried at the full upload length completes it; a retry
like that counts as activity, so an upload the client keeps retrying does not expire. Classify the
failure by that table, not by the bare status: `ERR_CHECKSUM_MISMATCH` is a `400` that is worth
retrying with a fresh upload.

A `400`, `403`, `413` or `422` at completion is terminal for that upload: every retry runs the same
failing ingest, and `HEAD` answers with the error instead of an offset, so there is nothing to resume
from. `DELETE` it (and create a new one if the table says to retry). A recovered upload -- a `HEAD` or
`PATCH` that ingests after a failed final `PATCH` -- does not repeat the
`X-Node-Uuid`/`X-Upload-Status`/`X-Lifecycle-State`/`X-Blake3-Hash`/`X-Relative-Path` headers,
because tusd emits them only from the request that actually finishes the upload; a client that lost
the original `204` should query the node instead (`GET /api/v1/agent/check-content?fullHash=`, whose
`relativePath` is the same value).

**Partial data** lives on the server's `/data` volume, never inside a storage location, and is
reclaimed after 24 hours of inactivity (`DELETE` reclaims it immediately). A partial upload is not an
asset: it is never listed, indexed or pruned until its final `PATCH` ingests it.

**In-flight cap:** one principal (paired device or browser user) may hold at most 8 partial uploads at
a time, so a client stuck in a create/retry loop cannot fill the volume. A further `POST` while 8 are
open is `429 ERR_TOO_MANY_UPLOADS` (see [tus error codes](#resumable-tus-upload-error-codes)); finishing (`PATCH` to the full length), `DELETE` or expiry frees
the slot, and a retry after any of those succeeds.

---

## 4.2. Inbox (`/api/v1/agent/inbox`)

A device away from the network share sends finished exports and films into the server's inbox
([curation.md](curation.md#75-agent-api)). The server then treats them like files dropped into the
folder. The device is the one the API key belongs to; no header or body field names it, and it is
stored on the item with its kind (`agent` or `mobile`).

### Upload (`POST /api/v1/agent/inbox`)

The body is the raw file, one file per request. It is not resumable. Like
`POST /api/v1/agent/upload` it is not signed: it skips `agent.signedRequests` whenever that route
does. Body reads and the response follow the upload timeouts of section 4.

| Header | |
|---|---|
| `X-Filename` | Required. The original base name. A path, `..`, a control character, a name over 240 bytes, or a hidden or temporary name (`.x`, `~x`, `x~`, `*.tmp`, `*.part`) is `400 VALIDATION_FAILED`; a camera housekeeping file is `422 ERR_SKIPPED_FILE`. |
| `X-File-Mtime` | Required. The file's mtime in Unix seconds, kept on the inbox file. |
| `X-Blake3-Hash` | Optional. The body must match it (`400 CHECKSUM_MISMATCH`). Content the server already has can then be answered before the body is read. |

The file is staged under a temporary name the server does not take, verified, then moved into
place. It never replaces a file: if the name is taken it is stored as `name_1.ext`, `name_2.ext`,
... (`render.mov.dam.json` becomes `render_1.mov.dam.json`), while the item keeps the original
`fileName`. `.dam.json` manifests are accepted like any file. An interrupted upload leaves no
item. The limit is 50 GiB (`413 PAYLOAD_TOO_LARGE`); a `Content-Length` that does not fit the
inbox volume with a 1 GiB margin is `507 STORAGE_FULL`.

`201` creates an item:

```json
{"status": "RECEIVED", "itemId": 12, "state": "WAITING", "blake3Hash": "…", "bytesWritten": 1048576}
```

`200` with `X-Dedup: true` means the server already had these bytes, and nothing new was stored
(`bytesWritten` is `0` when the body was not read):

- They wait in the inbox: `itemId`, `state` and `reason` of that item, the caller's own if it has
  one. If only another device (or the share) sent them, the id is not in the caller's list.
- A library file provably holds them: `state` `FILED` with `nodeUuid` and `lifecycleState`;
  `itemId` only when the caller has a filed item for that node. A node whose file is gone or
  damaged does not count, and the upload is taken.
- Only a trashed node records them: the same answer with `lifecycleState` `TRASHED`. Re-sending
  trashed content does not bring it back.

### List (`GET /api/v1/agent/inbox`)

The calling device's own items (at most 500, open ones first, newest first), so it can show held
files. It is a signed request when `agent.signedRequests` is on.

```json
{"items": [{"itemId": 12, "fileName": "IMG_1.jpg", "sizeBytes": 1048576, "blake3Hash": "…",
  "state": "HELD", "reason": "no_match", "createdAt": 1760000000, "updatedAt": 1760000010}]}
```

`state` is `WAITING`, `HELD`, `FILED`, `DISMISSED` or `FAILED`; `reason` is `no_match`,
`duplicate_unverified`, `several_matches`, `too_many_candidates`, `missing_capture_data`, `final_manifest`, `render_missing`,
`duplicate`, `edit`, `final`,
`read_error`, `filing_failed` or `remove_failed`, and may gain values. A
`FILED` item has the `nodeUuid` it was filed against. An item whose file is removed from the inbox
without being filed disappears from the list, unless it is `DISMISSED`. A file that is
overwritten in the folder is no longer the device's, and leaves its list too.

---

## 5. Path Rebase Endpoint (`POST /api/v1/agent/rebase`)

> **Rebasing a target inside Tier 3 (`TIER3_MASTER_ARCHIVE`) succeeds if and only if the file
> already exists there.** This is the required `LOCAL_STAGING → CENTRAL_TIER3` scenario,
> resolved in issue #167: the workstation agent copies the bytes into the archive itself, then
> calls this endpoint (or sends `EVENT_NODE_MOVED`/`EVENT_PATH_REBASED`) purely to update
> `media_nodes.file_path`/`storage_location_id`. This endpoint never performs the copy and never
> writes to the archive -- the existence check is a stat (`storage.Guard.Exists`), never a write.
> (Tier 3 itself is writable by default for server-governed ingest -- `POST /api/v1/agent/upload`
> and the `.trash/` buffer write there -- so this is about what *rebase* does, not a read-only
> archive guarantee.) A Tier 3 target whose file is not yet present is
> refused with `400 Bad Request` (HTTP) / retried with backoff (queue, see §2 "Processing and
> retries"; marked `FAILED` only if the file is still missing after the last attempt), so the
> agent must finish copying before calling the HTTP endpoint. Any other read-only tier has no such exemption and is
> always refused.

Rebasing a known node never replaces its `fullHash`. If the rebase changes the path, mtime or size,
the server has not read the reported file yet, so `node-status` reports `verified: false` until it
has; repeating a rebase that changes nothing keeps `verified` (§6). A `sizeBytes` greater than
zero replaces the stored size; leave it out and the stored size is kept.

Errors (codes per [Errors](#errors)): `400` for an invalid `nodeUuid`/`fullHash`
(`VALIDATION_FAILED`), a target path outside storage (`PATH_OUTSIDE_STORAGE`), a reserved
target path (`PATH_RESERVED`), a read-only target (`READ_ONLY_TARGET`) or a Tier-3 target whose file is not there yet (`ARCHIVE_FILE_NOT_PRESENT`);
`403` if the node was not created by the calling device (`NOT_NODE_OWNER`); `404` for an `ARCHIVED`
or `TRASHED` node (`NODE_NOT_FOUND`); `409` (`PATH_CONFLICT`) if another live node already holds
the target path; `409` (`HASH_CONFLICT`) if the node already has a different
`fullHash`, or if an unknown `nodeUuid` would be inserted with a `fullHash` another live node
already holds. That second `409` carries the existing node's UUID in an extra `existingNodeUuid`
field of the envelope:

```json
{
  "title": "Conflict",
  "status": 409,
  "detail": "content already exists as node 018f2345-6789-7abc-def0-123456789abc",
  "code": "HASH_CONFLICT",
  "existingNodeUuid": "018f2345-6789-7abc-def0-123456789abc"
}
```

The response `status` is `REBASED` for an existing node, `CREATED` when an unknown `nodeUuid` was
inserted, or `ALIASED` when `nodeUuid` is this device's alias of an existing node (its
`EVENT_NODE_CREATED` was content-deduplicated, §3): nothing is changed, `id`/`nodeUuid` name the
existing node and `storageLocationId`/`filePath` are empty. The alias is resolved before
`targetPath` is checked, so an aliased rebase is acknowledged whatever its target, never refused
with `READ_ONLY_TARGET` or `ARCHIVE_FILE_NOT_PRESENT`; `EVENT_PATH_REBASED` for an aliased UUID is
likewise acknowledged without checking its target.

**Request (`AgentRebaseInput`):**
```json
{
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "targetPath": "/storage/exports/render.mov",
  "mtimeUnix": 1723985000,
  "fileName": "render.mov",
  "fileExt": ".mov",
  "sizeBytes": 104857600,
  "fastHash": "fedcba9876543210"
}
```

**Response (`AgentRebaseOutput` - Status 200 OK):**
```json
{
  "id": 42,
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "storageLocationId": 2,
  "filePath": "/storage/exports/render.mov",
  "status": "REBASED"
}
```

---

## 6. Node Status Endpoint (`POST /api/v1/agent/node-status`)

> **The first agent-reachable read endpoint.** Every other `/api/v1/agent/*` route is
> write-oriented (submit an event, record a rebase, or -- for `handshake` -- report watermarks
> about events the agent itself submitted). This one exists so an agent can ask the server what
> it currently knows about a batch of `NodeUUID`s it already has locally, without resolving a
> filesystem path and without touching `storage.Guard` at all -- it is a pure
> `media_nodes`/`storage_locations` read. Added to let `branchdam-agent`'s own `prune` subcommand
> decide whether it's safe to delete its local-edit mirror of a file it already durably archived:
> only once the server reports the node `ACTIVE`/`HIDDEN` and hash-verified.

**Request (`AgentNodeStatusInput`)**, must be non-empty and capped at 400 UUIDs per call (`400 Bad Request` otherwise):
```json
{
  "nodeUuids": ["018f2345-6789-7abc-def0-123456789abc", "018f2345-6789-7abc-def0-123456789abd"]
}
```

**Response (`AgentNodeStatusOutput` - Status 200 OK):**
```json
{
  "statuses": [
    {
      "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
      "found": true,
      "lifecycleState": "ACTIVE",
      "tier": "TIER3_MASTER_ARCHIVE",
      "verified": true,
      "fullHash": "b3f1c4d9e2a7568013c9a4d2e8f7b1063c5a9d7e2f4b8016938ac1d4e7f2b09a"
    },
    {
      "nodeUuid": "018f2345-6789-7abc-def0-123456789abd",
      "found": false,
      "verified": false
    }
  ]
}
```

`verified` mirrors `ListPrunableNodes`' own eligibility predicate exactly: `full_hash` non-NULL,
64 hex characters (BLAKE3-256), and **server-computed** (#505). A `fullHash` a device supplied in
an `EVENT_NODE_CREATED`/`EVENT_PATH_REBASED` event or a `POST /agent/rebase` is only *asserted*:
`verified` stays `false` for it until the server's background re-hash worker (`internal/rehash`)
has re-read the file and matched it, which normally happens within minutes
of the node landing (a hash that does not match never becomes verified). The worker reads nodes
on every active, non-virtual storage location, whatever its tier, one file at a time in node
order, so a newly landed file waits behind any backlog -- hours to days on a large archive; see
[`operations.md`](operations.md). A node on a virtual location has no bytes and stays
`verified: false`. Bytes sent through
`POST /agent/upload` are hashed by the server while streaming and are verified at once: the hash
is the server's own, taken over the bytes as it received and wrote them, though not over a re-read
of the stored file afterwards. Clients
that gate local deletion on `verified` therefore wait a little longer after an event-based ingest.
`verified` vouches for the node's hash, not for where the node is: check `tier` for that. A
verified node outside Tier 3 never authorises the server's own pruning.
Moving a node has the same effect: after an
`EVENT_NODE_MOVED`, `EVENT_PATH_REBASED` or `POST /agent/rebase` that changes the path, mtime or
size, `verified` goes back to `false` until the server has read the file at the new path and
matched the stored hash. Repeating a report that
changes nothing keeps it. `fullHash` is the node's stored BLAKE3-256 `full_hash`, so a
client about to delete its local copy can compare it with the hash it computed itself rather than
trusting `verified` alone; it is omitted when the node is not found or has no full hash (added
alongside the existing fields -- older clients simply ignore it). `found: false` is not an error
-- it just means no `media_nodes` row currently has that `node_uuid`.

When a requested UUID is the calling device's alias of an existing node (content dedup, §3), the
entry keeps the requested `nodeUuid`, adds `canonicalNodeUuid` naming the existing node, and
reports that node's `lifecycleState`/`tier`/`verified`.

`ingestFullHash` is the BLAKE3-256 of the bytes as the node was ingested. The server keeps it
once it rewrites the file in place (metadata inheritance, location stamping), because that
rewrite clears `fullHash` and the hash backfill later stores the hash of the *rewritten* bytes.
It is omitted when the node was never rewritten (or was rewritten before the server kept it and
no later duplicate upload recovered it). A client that recorded the hash of the file at ingest
(`prune`) compares its local hash with `ingestFullHash` when it is present, and with `fullHash`
otherwise. It is only a comparison aid: it never feeds `verified`, and neither `node-status`
`verified` nor the server's own Tier-1 prune eligibility ever accepts an ingest hash in place of
a server-computed current `fullHash`.

---

## 7. Telemetry Endpoint (`POST /api/v1/agent/telemetry`)

> **Workstation Scratch & Cache Telemetry.** Allows connected workstation agents to periodically
> report scratch storage health, capacity metrics (breakdown across render caches, ingest mirrors,
> proxies, and free space), and prune run statistics back to the server without exposing
> filesystem paths or mounting drives.

**Request (`AgentTelemetryInput`):**
```json
{
  "agentId": "workstation-macbook-01",
  "clientVersion": "1.1.0",
  "timestampUnix": 1724846400,
  "scratchStorage": {
    "mountPath": "D:\\ResolveScratch",
    "totalBytes": 2000398934016,
    "freeBytes": 450398934016,
    "usedBytes": 1550000000000,
    "mirrorsSizeBytes": 320000000000,
    "renderCacheSizeBytes": 850000000000,
    "proxiesSizeBytes": 280000000000,
    "prunableBytes": 410000000000
  },
  "pruneStats": {
    "lastPruneTimestampUnix": 1724842800,
    "lastReclaimedBytes": 125000000000,
    "lastPruneDurationMs": 3420,
    "prunedItemCounts": {
      "mirrors": 14,
      "renderCacheProjects": 3,
      "proxies": 8
    }
  }
}
```

`agentId` is required and must equal the agent id of the paired device that authenticated the
request (`403 agent id mismatch` otherwise), as on `/handshake` and `/events`: telemetry is stored
per `agentId`, so one device can't overwrite another device's row.

**Phones: the optional `mobile` block.** A paired phone adds a `mobile` object next to
`scratchStorage` (older payloads without it are unchanged). `scratchStorage` stays required, so a
phone fills `totalBytes`/`freeBytes`/`usedBytes` with its own storage and sends `0`/`""` for the
workstation-only fields.
```json
"mobile": {
  "pendingQueueCount": 12,
  "failedQueueCount": 2,
  "backedUpBytes": 8000000000,
  "backedUpCount": 640,
  "safeToFreeBytes": 6000000000,
  "safeToFreeCount": 500,
  "batteryLevel": 35,
  "isCharging": true,
  "networkType": "wifi"
}
```
- `pendingQueueCount`, `failedQueueCount`: upload queue entries waiting and failed.
- `backedUpBytes`/`backedUpCount`: local items the server holds.
- `safeToFreeBytes`/`safeToFreeCount`: what the device believes can go from its local storage. The
  server does not take this as is: Storage health shows the smaller of this figure, the backed-up
  figure and what the server itself holds from the device with a server-computed hash (live nodes
  the device created whose `full_hash_provenance` source is `SERVER`).
- `batteryLevel` is `0`-`100`; `networkType` is `wifi`, `cellular` or `none`. Counts and bytes are
  `>= 0`. A value out of range is a `422` validation error.

A request with `mobile` is stored in `agent_mobile_telemetry` (one row per `agentId`) and does not
create a workstation scratch row. Both a handshake and a telemetry post record the pairing's
last-seen time. `GET /api/v1/storage-health` returns the phones in a `phones` array (see below).

**Response (`AgentTelemetryOutput` - Status 200 OK):**
```json
{
  "ok": true,
  "acknowledgedAtUnix": 1724846401
}
```

*Persistence & Dashboard Integration:* The endpoint persists the latest agent telemetry
snapshot into the `agent_scratch_telemetry` table (upsert keyed on `agent_id`) and broadcasts
an SSE nudge to connected web dashboard clients. Telemetry is queried via
`GET /api/v1/storage-health` (augmented `agents` array) or `GET /api/v1/storage-health/agents`,
surfaced on the Storage Health dashboard with real-time capacity gauges, render cache/mirror
breakdown, prune run metrics, and low space / critical space / stale status alerts, and can be
dismissed via `DELETE /api/v1/storage-health/agents/{agentId}`. Each scratch entry includes
`label`, populated from the active pairing's `friendly_label` (`""` when the pairing is unknown
or revoked).

*Phones:* `GET /api/v1/storage-health` also returns `phones`, one entry per active pairing whose
telemetry marked it `PHONE` (sent a `mobile` block) or that has an `agent_mobile_telemetry` row
(a telemetry post without `mobile` marks the pairing a workstation for good, even after its
scratch card is dismissed): `agentId`, `label` (the pairing's friendly label), `pairedAtUnix`,
`lastSeenUnix`, `lastUploadUnix` and `uploadCount` (from the nodes the device created; `0` means
never), `isStale` (no report for 24 h) and, once it has reported, `telemetry` with the latest
figures.

*Unreported pairings:* `GET /api/v1/storage-health` also returns `unreported`, one entry per
active pairing with no `device_pairing_kind` row, no scratch telemetry row, and no mobile
telemetry row: `agentId`, `label` (the pairing's friendly label), `pairedAtUnix`, `lastSeenUnix`,
`lastUploadUnix` and `uploadCount`. The server does not guess whether these pairings are
workstations or phones until their first status report arrives.

---

## 8. Agent Discovery & Ping (`POST /api/v1/agent/hello`)

A lightweight connectivity and version check endpoint for agent clients. Does not query the database, touch the event queue, or record state.

**Authentication:** Requires an Agent Machine Principal: the device's paired API key in `X-API-Key`, like every other `/api/v1/agent/*` route (`Authorization: Bearer` is not read here).

**Request:** Empty JSON object (`{}`).

**Response (Status 200 OK):**
```json
{
  "ok": true,
  "version": "v0.20.0"
}
```

---

## 9. Content Verification Pre-Flight (`GET /api/v1/agent/check-content`)

Lets companion apps and workstation agents ask, before copying or uploading a file, whether its
content is already in the library as a live node (`ACTIVE` or `HIDDEN`; `ARCHIVED`, `MISSING` and
`TRASHED` nodes don't count as `found`). Content held only by a *trashed* node that is not yet
purged is reported separately (`trashed`, below). It has two modes, chosen by which hash is sent.

**Authentication:** Requires an Agent Machine Principal.

**Query Parameters:**
- `fullHash` (optional): 64-character hex BLAKE3-256 digest of the file. When present, the server
  does the definitive lookup and `fastHash`/`sizeBytes` are format-checked but otherwise ignored.
- `fastHash` (optional): 16-character hex xxHash64 `FastHash` (the sampled hash of
  `internal/hashing.FastHash`). Sent **without** `fullHash`, it runs the fast pre-screen.
- `sizeBytes` (optional, `>= 0`): file size in bytes, narrowing the fast pre-screen. `0` or absent
  means "unknown"; a stored node whose `size_bytes` is `0` (an event that omitted the size) is also
  treated as unknown and can still match.

At least one of `fullHash` and `fastHash` is required (`400 Bad Request` otherwise). Hex is
accepted in either case.

### Fast pre-screen (`fastHash` without `fullHash`)

Answers whether a live node, or a trashed node that is not yet purged, *may* have the same content -- a fast-hash hit, and a size hit when
both sides know the size -- using the partial indexes `ix_media_nodes_fast_hash` and
`ix_media_nodes_ingest_fast_hash`. It never says which node
matched: no `nodeUuid`, `filePath`, `lifecycleState` or `indexingStatus`, because a 64-bit fast
hash is not proof of identical content and the endpoint must not disclose other devices' paths on
the strength of one. `found` is always `false` in this mode.

```json
{
  "found": false,
  "possibleMatch": true
}
```

A node also matches on the `ingest_fast_hash` and `ingest_size_bytes` it had before the server
rewrote its file in place (§4), so the untouched original still answers `possibleMatch: true` and
proceeds to `fullHash` confirmation (nodes rewritten before migration `00084` have NULL ingest
columns and match only their current hash and size).

A trashed, unpurged node counts here too (by `fast_hash`/size, or `ingest_fast_hash`/size), so
the client confirms with `fullHash` before it sends the bytes; the answer does not say whether the
match is live or trashed. A purged node never matches.

On `possibleMatch: true` the client computes the full hash (ideally while it streams the file,
so the source is read only once) and confirms with a `fullHash` request. On
`possibleMatch: false` there is no live or trashed node currently holding that content and the client can
proceed.

### Full-hash lookup (`fullHash` present)

Unchanged from earlier servers apart from the added `possibleMatch` field, which mirrors `found`.
A live node also matches on the hash it had before the server rewrote its file in place (§4), and
that match is answered exactly like a current-hash match: same response, no new node, no collision
rename (an `ingest_full_hash` hit on a node whose current `full_hash` differs is still `found:
true`; a current-hash match wins when both exist). So `found: true` does not mean the file on the
server has these exact bytes. Before deleting a local copy, require `node-status` `verified`
**and** a `fullHash` equal to the local hash (or, when present, `ingestFullHash`).

**Trashed content.** When no live node matches but a trashed node that is not yet purged does
(by `full_hash` or the hash it had before a rewrite), the answer is:

```json
{
  "found": false,
  "possibleMatch": false,
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "trashed": true
}
```

`found` keeps meaning "a live node": callers that resolve edge ends with it must not link to a
trashed node, so it stays `false` and no path, `lifecycleState` or `indexingStatus` is reported.
`trashed` is omitted otherwise. A client should not upload these bytes: the upload would be
answered `DEDUPLICATED` with `lifecycleState: "TRASHED"` (§4). Once the node is purged the content
is new again (`found: false`, no `trashed`). A live match always wins over a trashed one.

Nodes rewritten before the server kept the ingest hash have none. Migration `00097` recovers it
where a collision-renamed copy proves it: a live `<stem>_<N><ext>` (`N` of one or two digits) next
to a live, rewritten `<stem><ext>` in the same directory and uploaded by the same device donates
its `full_hash`. Nothing is trashed; the leftover copies stay for the owner to remove.

**Response When Found (Status 200 OK):**
```json
{
  "found": true,
  "possibleMatch": true,
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "filePath": "/storage/archive/2026/2026-08-29_Pixel-9-Pro/PXL_20260829_120000.jpg",
  "relativePath": "2026/2026-08-29_Pixel-9-Pro/PXL_20260829_120000.jpg",
  "lifecycleState": "ACTIVE",
  "indexingStatus": "INDEXED_FULL"
}
```

`filePath` is the node's absolute server-side path (`media_nodes.file_path`). `relativePath` is
that path relative to the node's storage location root, slash-separated -- the same value an upload
reports as `relativePath` -- and is present only when `found` is true and the path lies inside the
location root. `indexingStatus` is
one of `PENDING`, `INDEXED_SHALLOW`, `INDEXED_FULL` or `INDEX_FAILED`.

**Response When Not Found (Status 200 OK):**
```json
{
  "found": false,
  "possibleMatch": false
}
```

---

## 10. Source Path Status Check (`GET /api/v1/agent/source-status`)

Determines whether a local file path on a workstation or mobile device has already been ingested into the library. Relies on the client-supplied `X-Source-Path-Hash` recorded during streaming ingest.

**Authentication:** Requires an Agent Machine Principal.

**Query Parameters:**
- `sourcePathHash` (required): 64-character hex SHA-256 hash of the normalized workstation/device file path.
- `sourcePath`: Alias for `sourcePathHash` (supported for backwards compatibility; if both are specified, they must match).

**Response When Tracked (Status 200 OK):**
```json
{
  "tracked": true,
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "filePath": "/storage/archive/2026/2026-08-29_Pixel-9-Pro/PXL_20260829_120000.jpg",
  "indexingStatus": "INDEXED_FULL",
  "lifecycleState": "ACTIVE"
}
```

**Response When Not Tracked (Status 200 OK):**
```json
{
  "tracked": false
}
```

*Note:* Files ingested prior to migration `00015` or uploaded without the `X-Source-Path-Hash` header have a NULL `source_path_hash` column and will return `tracked: false`. Clients should fall back to `GET /api/v1/agent/check-content` (BLAKE3) when `tracked: false`.

---

## 10.1. Asset List (`GET /api/v1/agent/assets`)

Lists the live assets the server holds, from every source, including ones this device never uploaded. It backs a device's "what is on the server" view. The request is signed like the other agent GETs (see "Request signing").

**Authentication:** Requires an Agent Machine Principal (a paired device key). The route sits under the agent prefix, so it is authenticated by the agent chain only: a browser session, a user token or any request without a valid `X-API-Key` gets `401 AUTH_INVALID_KEY`.

**Query Parameters:**
- `limit`: page size, 1-500 (default 100). An integer outside that range is `400 VALIDATION_FAILED`; a non-integer value is `422 VALIDATION_FAILED`.
- `cursor`: the opaque `nextCursor` of the previous page; omit it for the first page. An invalid or tampered cursor is `400 VALIDATION_FAILED`.
- `q`: optional substring of the file name, case-insensitive (ASCII letters; `%` and `_` are literal).

**Rows:** nodes with `lifecycleState` `ACTIVE` or `HIDDEN` only. `TRASHED`, `ARCHIVED` and superseded nodes are left out, and so are companions folded under a live parent (`.srt`/`.lrf` proxies, `.xmp` sidecars, companion audio, accepted frame stills, accepted camera RAW+JPEG pairs), the same as in the web asset list. Rows are ordered newest first by `(indexedAtUnix, node id)`. The cursor encodes that key of the last row, so a node ingested between two page requests sorts ahead of the cursor: paging never repeats or skips a row, and the new node shows up on the next walk from the first page.

**Response (Status 200 OK):**
```json
{
  "items": [
    {
      "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
      "fullHash": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
      "fileName": "PXL_20260829_120000.jpg",
      "sizeBytes": 3145728,
      "mimeType": "image/jpeg",
      "capturedAtUnix": 1788004800,
      "indexedAtUnix": 1788005000,
      "lifecycleState": "ACTIVE",
      "verified": true,
      "tier": "TIER3_MASTER_ARCHIVE"
    }
  ],
  "nextCursor": "MTc4ODAwNTAwMDo0MjQy"
}
```

- `nextCursor` is `""` on the last page.
- `fullHash` is the BLAKE3-256 hex that `check-content` matches; it is `""` while the node has no full hash yet.
- `capturedAtUnix` is `0` when the capture time is unknown.
- `verified` is the same value `node-status` reports (a server-computed full hash).
- `tier` is the storage tier of the node's location (e.g. `TIER3_MASTER_ARCHIVE`).

---

## 10.2. Asset Content (`GET /api/v1/agent/assets/{nodeUuid}/content`)

Streams the stored master of one asset to a paired device, so the device can download something the server holds but it does not (a server-only asset, or one it reclaimed). The request is signed like the other agent GETs (see "Request signing").

**Authentication:** Requires an Agent Machine Principal (a paired device key). A browser session, a user token or a request without a valid `X-API-Key` gets `401 AUTH_INVALID_KEY`; any other principal that reaches the handler gets `403 AUTH_FORBIDDEN`.

**Path Parameter:**
- `nodeUuid`: the `nodeUuid` of an item from `GET /api/v1/agent/assets`.

**Servable nodes:** exactly the nodes the asset list would list: `ACTIVE` or `HIDDEN`, not superseded, and not a companion folded under a live parent. Anything else (unknown UUID, `TRASHED`, `ARCHIVED`, `MISSING`, a folded companion) is `404 NOT_FOUND`, as is a node whose file is no longer on disk. Only the stored master is served; there are no renditions or transcodes.

**Response (Status 200 OK, or 206 Partial Content):** the raw file bytes, streamed from disk and never buffered whole. `Range` (including `If-Range`) is supported, `Accept-Ranges: bytes` is sent, and a ranged request returns `206` with `Content-Range`.

- `Content-Type`: the node's MIME type, from the same file-extension map as the asset list's `mimeType`. Active-content types (HTML, JS, CSS, XML) are served as `application/octet-stream`, and SVG is served as `image/svg+xml` and always as a download.
- `Content-Length`: the number of bytes in this response.
- `Content-Disposition: attachment; filename*=UTF-8''<percent-encoded fileName>`.
- `ETag`: stable until the node changes.
- `X-Blake3-Hash`: the node's `fullHash` (BLAKE3-256 hex), present when the node has one.

**Verification:** a client MUST compute the BLAKE3-256 of the bytes it received and compare it with `fullHash` (the asset list item, or `X-Blake3-Hash`) before keeping the file, and discard the download on a mismatch. For a ranged download, verify the assembled file. A node whose `fullHash` is empty has no hash to verify against yet.

---

## 10.3. Asset Detail (`GET /api/v1/agent/assets/{nodeUuid}`)

Returns the details of one live asset, for a device's detail screen. It exposes the metadata the asset list leaves out, but nothing about places or people: no GPS or location, no people, no faces. The request is signed like the other agent GETs (see "Request signing").

**Authentication:** Requires an Agent Machine Principal (a paired device key); a browser session, a user token or a missing key gets `401 AUTH_INVALID_KEY`, as on the asset list.

**Visibility:** the same as the asset list: `lifecycleState` `ACTIVE` or `HIDDEN`, not superseded, not a companion folded under a live parent. Anything else, and any unknown UUID, is `404 NODE_NOT_FOUND`.

**Response (Status 200 OK):** every field of an asset list item (section 10.1), plus:
```json
{
  "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
  "fullHash": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "fileName": "A001_C002.MOV",
  "sizeBytes": 1048576,
  "mimeType": "video/quicktime",
  "capturedAtUnix": 1759990000,
  "indexedAtUnix": 1760000000,
  "lifecycleState": "ACTIVE",
  "verified": true,
  "tier": "TIER3_MASTER_ARCHIVE",
  "capturedAt": "2025-10-09T08:06:40+02:00",
  "captureTimeSource": "exif_local",
  "cameraMake": "Canon",
  "cameraModel": "EOS R5",
  "lensModel": "RF24-70mm F2.8 L IS USM",
  "width": 1920,
  "height": 1080,
  "durationMs": 12500,
  "thumbState": "READY",
  "tags": ["holiday", "sunset"]
}
```

- `capturedAt` is the clock-offset-corrected capture time (the one the web shows) as RFC 3339 in the recorded capture time zone (UTC when none is recorded); `""` when the capture time is unknown. `capturedAtUnix` is the raw stored capture time, as in the asset list, so for a node with a camera clock offset the two are different instants: show `capturedAt`, and use `capturedAtUnix` only to match the list.
- `captureTimeSource` names where the capture time came from; `""` when not recorded.
- `cameraMake`, `cameraModel` and `lensModel` are `""` when unknown.
- `width` and `height` are the size as displayed (orientation and rotation applied); `0` when unknown.
- `durationMs` is the duration of a video or audio file in milliseconds; `0` for anything else or when unknown.
- `thumbState` is the thumbnail's state on the server.
- `tags` are the tag names, sorted; `[]` when there are none.

---

## 10.4. Collections (`GET /api/v1/agent/collections`)

Lists the collections (saved searches) the paired device's owner can see in the web app: their own plus every shared one, from the same visibility query as `GET /api/v1/collections`. A pairing with no owner (or one revoked mid-request) sees shared collections only. It backs a device's "pick a collection, see which of my photos in that range are not on the server" view. The request is signed like the other agent GETs (see "Request signing").

**Authentication:** Requires an Agent Machine Principal (a paired device key); a browser session, a user token or a missing key gets `401 AUTH_INVALID_KEY`.

**Response (Status 200 OK):**
```json
{
  "items": [
    {
      "id": 7,
      "name": "Lisbon trip",
      "shared": false,
      "capturedFrom": "2026-08-10T00:00:00+02:00",
      "capturedTo": "2026-08-25T00:00:00+02:00",
      "hasOtherFilters": false,
      "queryValid": true
    }
  ]
}
```

- Items are ordered by `name`, then `id`.
- `capturedFrom` / `capturedTo` are the stored query's values verbatim (RFC 3339 instants, half-open `[capturedFrom, capturedTo)`); `""` when that bound is absent.
- A device can only apply the capture range. `hasOtherFilters` is `true` when the stored query has any key besides `capturedFrom`/`capturedTo` (a tag, a person, a place...), the collection has hand-picked INCLUDE/EXCLUDE items, or the stored query is empty (a hand-picked-only collection, which matches nothing but its INCLUDE items), so the range alone over-approximates the collection: the device should present its phone-side view as approximate. When `false`, the range is the whole definition.
- `queryValid` is `false` when the stored query no longer validates (the server answers 422 for that collection's assets); its range values are then `""` and `hasOtherFilters` is always `true`, so a blank range is never read as "matches everything".
- Uploading a photo whose capture time falls in the range already makes it join the collection through its filter; there is no upload-into-collection call, and devices cannot write collections.

## 10.5. Asset Thumbnail (`GET /api/v1/agent/assets/{nodeUuid}/thumbnail`)

Serves the cached JPEG thumbnail of an asset from the asset list, so a device can show a picture of something it does not hold locally. The request is signed like the other agent GETs (see "Request signing").

**Authentication:** Requires an Agent Machine Principal (a paired device key). A browser session, a user token or a missing/invalid `X-API-Key` gets `401 AUTH_INVALID_KEY`. A device key is still refused on the browser route `/api/v1/assets/{id}/thumbnail`.

**Path Parameter:**
- `nodeUuid`: the `nodeUuid` from `GET /api/v1/agent/assets`.

**Response (Status 200 OK):** the JPEG bytes with `Content-Type: image/jpeg`, an `ETag` (it changes when the thumbnail is regenerated) and `Cache-Control: private, no-cache`. Send `If-None-Match` to revalidate; an unchanged thumbnail answers `304 Not Modified`.

**Not found (`404 NOT_FOUND`):** an unknown UUID, a node the asset list would not list (`TRASHED`, `ARCHIVED`, superseded, or a companion folded under a live parent), or a node without a `READY` thumbnail (not generated yet, failed or unsupported). The server never generates a thumbnail on request. If a `READY` thumbnail's cache file has gone missing, the request answers 404 and the server queues the thumbnail for regeneration, the same as the browser route; ask again later.

---

## 10.6. Removals (`GET /api/v1/agent/removals`, `POST /api/v1/agent/removals/ack`)

When an asset is trashed on the server with `removeFromDevices` (`POST /api/v1/assets/{id}/trash`, the MCP `trash_asset` tool, or the `trash.removeFromDevicesDefault` setting when the request leaves it out), the server queues one removal for every node that trash moved to the trash (the master and any linked exports or frames the trash cascaded over) on each active, non-revoked pairing that created the node or holds a content-dedup alias for it. A device that never held the node gets nothing, and neither does the device whose own `EVENT_NODE_DELETED` caused the trash. Restoring the asset on the server cancels the removals that are still `pending`.

Both routes need an Agent Machine Principal, are signed like the other agent routes, and are scoped to the caller: a device can neither list nor acknowledge another device's removals.

A removal is a request, not an order. A phone must ask the user before deleting (Android `createDeleteRequest` and iOS `deleteAssets` both need a system confirmation); the desktop agent removes only its own local edit copy (`ingest.localEditRoot`), never a file in the user's own folders.

### List (`GET /api/v1/agent/removals`)

**Query Parameters:**
- `limit`: page size, 1-500 (default 100). Outside that range is `400 VALIDATION_FAILED`.
- `cursor`: the opaque `nextCursor` of the previous page; omit it for the first page. An invalid cursor is `400 VALIDATION_FAILED`.

**Response (Status 200 OK):** the caller's `pending` removals, oldest first.
```json
{
  "items": [
    {
      "id": 42,
      "nodeUuid": "018f2345-6789-7abc-def0-123456789abc",
      "fileName": "PXL_20260829_120000.jpg",
      "trashedAt": 1788005000
    }
  ],
  "nextCursor": ""
}
```

- `id` is the removal id to acknowledge.
- `nodeUuid` is the uuid the device knows the node by: the one it created the node with, or the alias uuid the server recorded when it deduplicated the device's upload.
- `fileName` is the node's file name; `trashedAt` is when it was trashed (Unix seconds).
- `nextCursor` is `""` on the last page.

### Acknowledge (`POST /api/v1/agent/removals/ack`)

**Request Body:**
```json
{"results": [{"id": 42, "result": "removed"}]}
```

`results` holds at most 500 entries. `result` is one of:

| `result` | Meaning |
|---|---|
| `removed` | The device removed its copy. |
| `declined` | The user said no (a phone's system confirmation was refused). |
| `not_found` | The device no longer has the file. |
| `kept_modified` | The device kept its copy because it changed since the server last saw it. |

Any other value is `400 VALIDATION_FAILED`; nothing is recorded then. The server stamps the removal's `resolved_at`.

**Response (Status 200 OK):**
```json
{"recorded": 1, "ignored": [43]}
```

`recorded` counts the removals moved to the reported state. `ignored` lists the ids that were not one of the caller's `pending` removals (another device's, unknown, already acknowledged or cancelled by a restore); they are left unchanged.

---

## 11. Import Progress Reporting (`PUT /api/v1/agent/imports/{runId}`)

Reports the full, idempotent progress snapshot for an agent-side import run so the server's **Ingest → Jobs** page can display active, paused, stalled, and recently finished imports.

**Authentication:** Requires an Agent Machine Principal (`auth.KindMachine`); the agent id is taken from the authenticated principal, never from the body.

**Path Parameter:**
- `runId` (required): 1–64 characters matching `[A-Za-z0-9_-]`, generated once per import run by the agent.

**Request (`ImportSnapshot`):**
```json
{
  "source": "/Users/me/Videos/card-01",
  "state": "running",
  "startedAt": "2026-12-09T23:11:27Z",
  "filesDone": 6,
  "filesTotal": 68,
  "filesFailed": 0,
  "filesQueued": 0,
  "bytesDone": 1300000000,
  "bytesTotal": 5600000000,
  "currentFile": "DJI_20260808074156_0259_D.MP4",
  "currentPhase": "uploading",
  "currentBytesDone": 138000000,
  "currentBytesTotal": 193000000
}
```

- `source`: 1–1024 characters (display-only; never used to resolve storage locations or filesystem paths).
- `state`: one of `running`, `paused`, `finished`, `cancelled`, `failed`.
- `startedAt`: RFC 3339 timestamp.
- `filesDone`, `filesTotal`, `filesFailed`, `filesQueued`, `bytesDone`, `bytesTotal`: non-negative integers.
- `currentFile`, `currentPhase`, `currentBytesDone`, `currentBytesTotal`: optional. `currentFile` is at most 1024 characters, `currentPhase` is at most 32 characters (e.g., `hashing`, `checking`, `uploading`), and byte counts must not be negative.

**Response:** `204 No Content` on success.

**Limits & Retention:**
- The registry is in memory and is lost on restart. Agents re-send running snapshots every few seconds.
- A new `runId` replaces other `running` and `paused` runs from the same agent whose `source` strings match exactly.
- The registry holds up to 8 runs per agent. If it is still full after superseding matching runs, the oldest non-running run is evicted. If all 8 are `running`, the server returns `429 Too Many Requests` with `TOO_MANY_IMPORTS`.
- Runs expire 1 hour after their last update when `finished`, `cancelled`, or `failed`, 6 hours when `paused`, and 24 hours when `running`.
- `running` and `paused` runs with no update for 2 minutes are flagged `stalled: true` on `GET /api/v1/imports`.

The Jobs page uses `DELETE /api/v1/imports/{agentId}/{runId}` to dismiss stalled runs. Any signed-in user who can view the list can call this browser endpoint. It returns `204 No Content` when it removes the registry entry and `404 Not Found` when the run is already absent or expired. If the agent reports the run again, it reappears in the list.

---

## 12. Companion Device Pairing Management

Companion pairing mints per-device API keys for `/api/v1/agent/*` access without sharing user passwords or forward-proxy credentials.

All management endpoints require an authenticated administrator session (`auth.RequireAdmin`).

| Endpoint | Method | Description |
|---|---|---|
| `/api/v1/companion/pairings` | `POST` | Mint a new device pairing. Returns the plaintext API key (shown once) and QR pairing payload. Sets `owner_user_id` to the calling admin. |
| `/api/v1/companion/pairings` | `GET` | List all registered companion device pairings, their enabled state, last seen timestamps, and client names. |
| `/api/v1/companion/pairings/{id}` | `GET` | Retrieve details for a specific companion pairing. |
| `/api/v1/companion/pairings/{id}/rotate` | `POST` | Rotate device API key. Previous keys keep working for the grace window (or until the device adopts the new key -- see [Key rotation delivery](#key-rotation-delivery)); returns the new plaintext token. Errors: `404` unknown pairing; `409` revoked pairing (re-pair the device instead). |
| `/api/v1/companion/pairings/{id}/revoke` | `POST` | Revoke device access immediately. Enforces a 401 Unauthorized response on subsequent agent calls. Errors: `404` unknown pairing. |
| `/api/v1/companion/pairings/{id}` | `PATCH` | Set a pairing's `deleteDefault` (`ignore`, `trash`, `ask` or `hide_and_review`, the last one only while publishing is on, else 422; body `{"deleteDefault": "..."}`): what a device delete without a scope does on the server. New pairings start on `ask`. Admin only; audited as `DELETE_DEFAULT_SET` (details `old`, `new`). Allowed on revoked pairings. Errors: `404` unknown pairing; `422` unknown value. The list and detail responses carry `deleteDefault` too. |
| `/api/v1/companion/pairings/{id}/rename` | `POST` | Update a pairing's operator-facing `friendlyLabel`. Allowed on revoked pairings too (history rename is harmless). Empty labels are rejected (Huma `minLength` → 422). Audited as `LABEL_RENAMED`. |
| `/api/v1/companion/pairings/{id}/credentials` | `GET` | Re-open the full credential set (QR SVG, pairing URL, parsed API key + preview) for an existing pairing's current key. Requires an authenticated admin session (`requireSettingsAdmin` — same gate as `GET /api/v1/settings`, stricter than the global `auth.RequireAdmin` GET bypass). Each successful read is audited fail-closed as `CREDENTIALS_REVEALED` before the response is served; response is `Cache-Control: private, no-store`. `keyPreview` is always the newest active key's last-4 from the DB (never key material). `apiKey`/`pairingUrl` are empty when the row has no sealed `pairing_url` (keyless server or pre-migration legacy row). `sealingEnabled` is whether a `BRANCHDAM_SECRET_KEY` box is configured on this server *right now* (not row provenance); with an empty `pairingUrl` the SPA uses it as `false` = keyless vs `true` = legacy row — rotate to seal. Errors: `404` unknown pairing; `410` revoked/expired (no active key); `409` sealed under a different `BRANCHDAM_SECRET_KEY`; `500` sealed credentials exist but no key is configured (same detail as `GET qr.svg` when the box is unset). |
| `/api/v1/companion/pairings/{id}` | `DELETE` | Delete device pairing record and its key history. Requires the pairing to be revoked first (`POST /revoke`), returning `409 Conflict` otherwise. |
| `/api/v1/companion/pairings/{id}/audit` | `GET` | Retrieve audit events (creation, key rotation, revocation, IP changes, label renames, credential reveals) for a pairing. |
| `/api/v1/companion/pairings/{id}/qr.svg` | `GET` | Raw `image/svg+xml` QR code for seamless optical onboarding from mobile companion cameras. Requires an authenticated admin session (`requireSettingsAdmin` — same gate as `GET /{id}/credentials`; this PR newly applies that gate, stricter than the global `auth.RequireAdmin` GET bypass). Also records a fail-closed `CREDENTIALS_REVEALED` audit row (channel `qr_svg`). Errors: `404` unknown pairing; `410` revoked/expired; `409` sealed under a different `BRANCHDAM_SECRET_KEY`; `500` sealed credentials exist but no key is configured (same actionable detail as `GET /{id}/credentials`). |
