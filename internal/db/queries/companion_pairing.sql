-- Companion pairing queries. The handlers in internal/httpapi/companion_pairings.go
-- and the KeyLookup callback in internal/pairing/service.go both go through
-- these -- no raw SQL outside this file (per the project's sqlc convention,
-- documented in CONTRIBUTING.md).
--
-- All positional params use bare ?1/?2/?3 (not sqlc.arg(name)) per AGENTS.md's
-- "SQL Syntax Traps" note.

-- name: CreateDevicePairing :one
-- Inserts the pairing row and returns it. The HTTP layer wraps this with
-- the matching KEY_MINTED audit insert in the same tx (see pairing.Service).
-- user_id is the owner FK from migration 00020; nullable so legacy
-- pairings pre-dating that migration stay valid.
-- pairing_url (migration 00034) carries the sealed branchdam:// payload
-- (or NULL when BRANCHDAM_SECRET_KEY is unset -- see the migration
-- comment); qr_svg is likewise sealed before the insert when a box is
-- configured. Sealing happens in pairing.Service, not here.
--
-- RETURNING includes user_id (the owner column) so the result struct
-- matches the new DevicePairing shape introduced by migration 00019
-- (otherwise sqlc creates a separate CreateDevicePairingRow struct that
-- breaks the service call sites, which expect the DevicePairing type).
INSERT INTO device_pairings (
    agent_id, friendly_label, created_at, created_by, qr_svg, user_id, pairing_url, delete_default
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, 'ask'
)
RETURNING id, agent_id, friendly_label, created_at, created_by, revoked_at, qr_svg, user_id, pairing_url, delete_default;

-- name: GetDevicePairingByID :one
-- user_id included so service methods that re-read a pairing inside a
-- transaction (e.g. RenamePairing) can reconstruct the full Pairing
-- struct for the audit/response without a second query.
SELECT id, agent_id, friendly_label, created_at, created_by, revoked_at, qr_svg, user_id, pairing_url, delete_default
FROM device_pairings
WHERE id = ?1;

-- name: GetDevicePairingByAgentID :one
-- Used by the handshake's pendingRotation hint to load the pairing by
-- the agent_id attached to the request's Principal.
SELECT id, agent_id, friendly_label, created_at, created_by, revoked_at, qr_svg, user_id, pairing_url, delete_default
FROM device_pairings
WHERE agent_id = ?1;

-- name: ListDevicePairings :many
-- One row per pairing with a count of currently-active keys (NULL -> 0)
-- and the earliest unexpired-but-soon-to-expire key (NULL if all keys
-- are permanent or none). Used by the SPA's list view to render the
-- grace-window countdown for in-progress rotations.
SELECT
    p.id, p.agent_id, p.friendly_label, p.created_at, p.created_by, p.revoked_at, p.delete_default,
    COALESCE((
        SELECT COUNT(*) FROM device_pairing_keys k
        WHERE k.pairing_id = p.id
          AND k.revoked_at IS NULL
          AND (k.expires_at IS NULL OR k.expires_at > unixepoch())
    ), 0) AS active_key_count,
    (
        SELECT MIN(k.expires_at) FROM device_pairing_keys k
        WHERE k.pairing_id = p.id
          AND k.revoked_at IS NULL
          AND k.expires_at IS NOT NULL
          AND k.expires_at > unixepoch()
    ) AS next_expiry_unix,
    (
        SELECT MAX(k.created_at) FROM device_pairing_keys k
        WHERE k.pairing_id = p.id
    ) AS last_key_at,
    u.disabled_at AS owner_disabled_at
FROM device_pairings p
LEFT JOIN users u ON u.id = p.user_id
ORDER BY p.created_at DESC, p.id DESC
LIMIT ?1 OFFSET ?2;

-- name: CountDevicePairings :one
SELECT COUNT(*) FROM device_pairings;

-- name: RevokeDevicePairing :exec
-- Sets revoked_at on the pairing (does NOT touch keys -- the HTTP layer
-- also revokes every key for the pairing in the same tx).
UPDATE device_pairings
SET revoked_at = ?2
WHERE id = ?1
  AND revoked_at IS NULL;

-- name: CreateDevicePairingKey :one
INSERT INTO device_pairing_keys (
    pairing_id, key_lookup_hash, key_preview, created_at
) VALUES (
    ?1, ?2, ?3, ?4
)
RETURNING id, pairing_id, key_lookup_hash, key_preview, created_at,
          expires_at, revoked_at, rotation_sealed_key, awaiting_adoption, adopted_at;

-- name: GetDevicePairingKeyByHash :one
-- The hot path: KeyLookup runs this on every authenticated agent request.
-- UNIQUE index on key_lookup_hash keeps it O(log n). Active means
-- revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now).
-- A disabled owner is NOT filtered here: owner_disabled_at is returned
-- so AgentChain can tell it apart from an unknown key. NULL for an
-- enabled owner and for a pairing with no owner.
SELECT sqlc.embed(k), u.disabled_at AS owner_disabled_at
FROM device_pairing_keys k
JOIN device_pairings p ON p.id = k.pairing_id
LEFT JOIN users u ON u.id = p.user_id
WHERE k.key_lookup_hash = ?1
  AND p.revoked_at IS NULL
  AND k.revoked_at IS NULL
  AND (k.expires_at IS NULL OR k.expires_at > unixepoch())
LIMIT 1;

-- name: GetDevicePairingKeyByID :one
SELECT id, pairing_id, key_lookup_hash, key_preview, created_at,
       expires_at, revoked_at, rotation_sealed_key, awaiting_adoption, adopted_at
FROM device_pairing_keys
WHERE id = ?1;

-- name: ListKeysByPairing :many
SELECT id, pairing_id, key_lookup_hash, key_preview, created_at,
       expires_at, revoked_at, rotation_sealed_key, awaiting_adoption, adopted_at
FROM device_pairing_keys
WHERE pairing_id = ?1
ORDER BY created_at DESC, id DESC;

-- name: NewestActiveKeyForPairing :one
-- Used by /agent/handshake to find the device's newest unexpired key that
-- the caller hasn't been told about yet. ?2 is the caller's current
-- key_id; we filter strictly newer (created_at, id) so the caller is
-- never told about an older key they already missed or were using before.
-- Returns no rows (sql.ErrNoRows) when the caller is already on the
-- newest active key.
SELECT k.id, k.pairing_id, k.key_lookup_hash, k.key_preview, k.created_at,
       k.expires_at, k.revoked_at, k.rotation_sealed_key, k.awaiting_adoption, k.adopted_at
FROM device_pairing_keys k
WHERE k.pairing_id = ?1
  AND k.revoked_at IS NULL
  AND (k.expires_at IS NULL OR k.expires_at > unixepoch())
  AND k.id <> ?2
  AND (
    k.created_at > (SELECT created_at FROM device_pairing_keys WHERE id = ?2)
    OR (
      k.created_at = (SELECT created_at FROM device_pairing_keys WHERE id = ?2)
      AND k.id > ?2
    )
  )
ORDER BY k.created_at DESC, k.id DESC
LIMIT 1;

-- name: ActiveKeyPreviewForPairing :one
-- Newest still-active key's key_preview for credential re-display when
-- pairing_url is NULL (keyless server or pre-00034 legacy row). Last-4
-- only -- never key material. No rows when every key is revoked/expired.
SELECT k.key_preview
FROM device_pairing_keys k
WHERE k.pairing_id = ?1
  AND k.revoked_at IS NULL
  AND (k.expires_at IS NULL OR k.expires_at > unixepoch())
ORDER BY k.created_at DESC, k.id DESC
LIMIT 1;

-- name: SetActiveKeyExpirations :exec
-- Rotation: set expires_at on every currently-active key for this pairing
-- that doesn't already have one. Idempotent -- re-running after the same
-- clock has no effect.
UPDATE device_pairing_keys
SET expires_at = ?2
WHERE pairing_id = ?1
  AND revoked_at IS NULL
  AND expires_at IS NULL;

-- name: RevokeAllKeysForPairing :exec
-- Also drops any sealed rotation copy (00043): a revoked pairing's keys
-- must never be delivered.
UPDATE device_pairing_keys
SET revoked_at = ?2, rotation_sealed_key = NULL, awaiting_adoption = 0
WHERE pairing_id = ?1
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > ?2);

-- name: InsertPairingAudit :exec
INSERT INTO companion_pairing_audit (
    pairing_id, actor, event, details, created_at
) VALUES (
    ?1, ?2, ?3, ?4, ?5
);

-- name: ListPairingAudit :many
-- Offset pagination. Audit log for a single pairing is bounded (a few
-- hundred events over the lifetime of a device, never tens of thousands),
-- so offset drift isn't a concern the way it is for the unbounded
-- audit_queue edge-review list.
SELECT id, pairing_id, actor, event, details, created_at
FROM companion_pairing_audit
WHERE pairing_id = ?1
ORDER BY created_at DESC, id DESC
LIMIT ?2 OFFSET ?3;

-- name: UpdateDevicePairingCredentials :exec
-- Refresh the cached QR SVG and sealed pairing URL after a key rotation
-- (or during the boot backfill that seals legacy plaintext SVGs). Both
-- values are computed/sealed outside the transaction (in pairing.Service)
-- so this UPDATE is a pure byte/string-write with no crypto dependency.
-- pairing_url is NULL whenever BRANCHDAM_SECRET_KEY is unset -- the
-- column never holds plaintext key material (migration 00034).
UPDATE device_pairings
SET qr_svg = ?2, pairing_url = ?3
WHERE id = ?1;

-- name: UpdateDevicePairingFriendlyLabel :exec
-- Rename an existing pairing's operator-facing label. friendly_label is
-- deliberately NOT unique (migration 00017 comment): two pairings may
-- share a label; only agent_id is UNIQUE.
UPDATE device_pairings
SET friendly_label = ?2
WHERE id = ?1;

-- name: GetDevicePairingQRSVG :one
-- Returns just the qr_svg column for the ActiveQRSVG hot path. Skips
-- the row-wide scan if all the caller wants is the bytes.
SELECT qr_svg
FROM device_pairings
WHERE id = ?1;

-- name: ListPairingSecrets :many
-- Boot backfill scan (pairing.Service.BackfillSealedCredentials): every
-- pairing that has credential material at rest, so the service can seal
-- any row still holding a plaintext qr_svg. pairing_url is only ever
-- NULL or sealed, so it is read for completeness but never re-written
-- here (the plaintext key for a legacy row is not recoverable).
SELECT id, qr_svg, pairing_url
FROM device_pairings
WHERE qr_svg IS NOT NULL;

-- name: CountPairingAudit :one
SELECT COUNT(*) FROM companion_pairing_audit WHERE pairing_id = ?1;

-- name: DeletePairingAuditForPairing :exec
DELETE FROM companion_pairing_audit WHERE pairing_id = ?1;

-- name: DeletePairingKeysForPairing :exec
DELETE FROM device_pairing_keys WHERE pairing_id = ?1;

-- name: DeleteDevicePairing :exec
DELETE FROM device_pairings WHERE id = ?1;

-- name: MarkKeyAwaitingAdoption :exec
-- Rotation (00043): flags the freshly minted key ?1 as awaiting adoption
-- and stores its sealed plaintext ?2 (NULL on a keyless server) for
-- delivery through the handshake.
UPDATE device_pairing_keys
SET awaiting_adoption = 1, rotation_sealed_key = ?2
WHERE id = ?1;

-- name: ClearSupersededRotationSecrets :exec
-- Rotation (00043): only the pairing's newest key is ever delivered, so
-- an earlier rotation's sealed copy (pairing ?1, any key but ?2) is
-- dropped. The flag stays: a device that already received that key may
-- still adopt it.
UPDATE device_pairing_keys
SET rotation_sealed_key = NULL
WHERE pairing_id = ?1
  AND id <> ?2
  AND rotation_sealed_key IS NOT NULL;

-- name: AdoptRotatedKey :execrows
-- The device authenticated with rotation-minted key ?1 for the first
-- time (00043). Zero rows when another request already adopted it.
UPDATE device_pairing_keys
SET awaiting_adoption = 0, adopted_at = ?2, rotation_sealed_key = NULL
WHERE id = ?1
  AND awaiting_adoption = 1;

-- name: RetireKeysOlderThan :execrows
-- Adoption (00043): revoke every still-active key of pairing ?1 older
-- than the adopted key ?2, at ?3. Keys newer than it (a later rotation
-- the device has not picked up yet) are left alone. Expired keys are
-- skipped, matching RevokeAllKeysForPairing and the table's
-- revoked_at <= expires_at CHECK.
UPDATE device_pairing_keys
SET revoked_at = ?3, rotation_sealed_key = NULL, awaiting_adoption = 0
WHERE pairing_id = ?1
  AND id < ?2
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > ?3);

-- name: SetDevicePairingDeleteDefault :exec
-- Admin edit of a pairing's device-delete default (PATCH /companion/pairings/{id}).
UPDATE device_pairings
SET delete_default = ?2
WHERE id = ?1;

-- name: FillNullDevicePairingDeleteDefaults :execrows
-- One-time startup fill (#1260): rows still NULL take the value derived from
-- the legacy agent.trashOnDeviceDeletion switch. The IS NULL guard is
-- load-bearing: it never overwrites a value an admin set.
UPDATE device_pairings
SET delete_default = ?1
WHERE delete_default IS NULL;
