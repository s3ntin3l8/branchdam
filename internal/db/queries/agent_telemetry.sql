-- name: ListAgentScratchTelemetry :many
SELECT
    t.agent_id,
    t.client_version,
    t.timestamp_unix,
    t.mount_path,
    t.total_bytes,
    t.free_bytes,
    t.used_bytes,
    t.mirrors_size_bytes,
    t.render_cache_size_bytes,
    t.proxies_size_bytes,
    t.prunable_bytes,
    t.last_prune_timestamp_unix,
    t.last_reclaimed_bytes,
    t.last_prune_duration_ms,
    t.pruned_item_counts,
    t.updated_at,
    CAST(COALESCE(p.friendly_label, '') AS TEXT) AS label
FROM agent_scratch_telemetry t
LEFT JOIN device_pairings p ON p.agent_id = t.agent_id AND p.revoked_at IS NULL
ORDER BY t.agent_id ASC;

-- name: GetAgentScratchTelemetry :one
SELECT *
FROM agent_scratch_telemetry
WHERE agent_id = ?1;

-- name: UpsertAgentScratchTelemetry :one
INSERT INTO agent_scratch_telemetry (
    agent_id,
    client_version,
    timestamp_unix,
    mount_path,
    total_bytes,
    free_bytes,
    used_bytes,
    mirrors_size_bytes,
    render_cache_size_bytes,
    proxies_size_bytes,
    prunable_bytes,
    last_prune_timestamp_unix,
    last_reclaimed_bytes,
    last_prune_duration_ms,
    pruned_item_counts,
    updated_at
) VALUES (
    ?1, ?2, ?3, ?4,
    ?5, ?6, ?7,
    ?8, ?9, ?10, ?11,
    ?12, ?13, ?14, ?15,
    unixepoch()
)
ON CONFLICT (agent_id) DO UPDATE SET
    client_version = excluded.client_version,
    timestamp_unix = excluded.timestamp_unix,
    mount_path = excluded.mount_path,
    total_bytes = excluded.total_bytes,
    free_bytes = excluded.free_bytes,
    used_bytes = excluded.used_bytes,
    mirrors_size_bytes = excluded.mirrors_size_bytes,
    render_cache_size_bytes = excluded.render_cache_size_bytes,
    proxies_size_bytes = excluded.proxies_size_bytes,
    prunable_bytes = excluded.prunable_bytes,
    last_prune_timestamp_unix = excluded.last_prune_timestamp_unix,
    last_reclaimed_bytes = excluded.last_reclaimed_bytes,
    last_prune_duration_ms = excluded.last_prune_duration_ms,
    pruned_item_counts = excluded.pruned_item_counts,
    updated_at = unixepoch()
RETURNING *;

-- name: DeleteAgentScratchTelemetry :exec
DELETE FROM agent_scratch_telemetry
WHERE agent_id = ?1;

-- name: UpsertAgentMobileTelemetry :exec
INSERT INTO agent_mobile_telemetry (
    agent_id, timestamp_unix,
    total_bytes, free_bytes, used_bytes,
    pending_queue_count, failed_queue_count,
    backed_up_bytes, backed_up_count,
    safe_to_free_bytes, safe_to_free_count,
    battery_level, is_charging, network_type,
    reported_at
) VALUES (
    ?1, ?2,
    ?3, ?4, ?5,
    ?6, ?7,
    ?8, ?9,
    ?10, ?11,
    ?12, ?13, ?14,
    unixepoch()
)
ON CONFLICT (agent_id) DO UPDATE SET
    timestamp_unix = excluded.timestamp_unix,
    total_bytes = excluded.total_bytes,
    free_bytes = excluded.free_bytes,
    used_bytes = excluded.used_bytes,
    pending_queue_count = excluded.pending_queue_count,
    failed_queue_count = excluded.failed_queue_count,
    backed_up_bytes = excluded.backed_up_bytes,
    backed_up_count = excluded.backed_up_count,
    safe_to_free_bytes = excluded.safe_to_free_bytes,
    safe_to_free_count = excluded.safe_to_free_count,
    battery_level = excluded.battery_level,
    is_charging = excluded.is_charging,
    network_type = excluded.network_type,
    reported_at = unixepoch();

-- name: ListAgentMobileTelemetry :many
SELECT *
FROM agent_mobile_telemetry
ORDER BY agent_id ASC;

-- name: TouchDevicePairingSeen :exec
-- Records that the pairing's device just reached the server (handshake or
-- telemetry). A revoked or unknown pairing records nothing.
INSERT INTO device_pairing_seen (agent_id, last_seen_at)
SELECT p.agent_id, unixepoch()
FROM device_pairings p
WHERE p.agent_id = ?1
  AND p.revoked_at IS NULL
ON CONFLICT (agent_id) DO UPDATE SET last_seen_at = excluded.last_seen_at;

-- name: SetDevicePairingClientVersion :execrows
-- Records the clientVersion of the device's latest handshake. Run after
-- TouchDevicePairingSeen, which creates the row for a live pairing. Reports
-- 0 rows when nothing changed.
UPDATE device_pairing_seen
SET client_version = ?2
WHERE agent_id = ?1
  AND client_version <> ?2;

-- name: ListDevicePairingClientVersions :many
SELECT agent_id, client_version
FROM device_pairing_seen
WHERE client_version <> '';

-- name: SetDevicePairingKind :exec
-- Records what kind of device a pairing is, from its latest telemetry: PHONE
-- when the post carried a `mobile` block, WORKSTATION otherwise. Unlike the
-- scratch row this survives a dismiss, so a dismissed workstation never
-- turns into a phone card.
INSERT INTO device_pairing_kind (agent_id, kind)
VALUES (?1, ?2)
ON CONFLICT (agent_id) DO UPDATE SET kind = excluded.kind;

-- name: ListPhonePairings :many
-- The pairings the Phones card shows: active ones whose telemetry marked
-- them a PHONE, or that have an agent_mobile_telemetry row. Pairings of
-- unknown kind with no reports are returned by ListUnreportedPairings so
-- unreported desktops are never mislabelled as phones. Upload figures come
-- from node_creators (indexed by agent_id); verified_* is what the server
-- itself holds from this device: live nodes the device created whose
-- full_hash is server-computed.
SELECT
    p.agent_id,
    p.friendly_label,
    p.created_at AS paired_at,
    CAST(COALESCE((SELECT sn.last_seen_at FROM device_pairing_seen sn WHERE sn.agent_id = p.agent_id), 0) AS INTEGER) AS last_seen_at,
    CAST((SELECT COUNT(*) FROM node_creators nc WHERE nc.agent_id = p.agent_id) AS INTEGER) AS upload_count,
    CAST(COALESCE((SELECT MAX(nc.created_at) FROM node_creators nc WHERE nc.agent_id = p.agent_id), 0) AS INTEGER) AS last_upload_at,
    CAST((SELECT COUNT(*)
          FROM node_creators nc
          JOIN media_nodes n ON n.node_uuid = nc.node_uuid
          JOIN full_hash_provenance fp ON fp.node_id = n.id
          WHERE nc.agent_id = p.agent_id
            AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
            AND fp.full_hash = n.full_hash
            AND fp.source = 'SERVER') AS INTEGER) AS verified_count,
    CAST(COALESCE((SELECT SUM(n.size_bytes)
          FROM node_creators nc
          JOIN media_nodes n ON n.node_uuid = nc.node_uuid
          JOIN full_hash_provenance fp ON fp.node_id = n.id
          WHERE nc.agent_id = p.agent_id
            AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
            AND fp.full_hash = n.full_hash
            AND fp.source = 'SERVER'), 0) AS INTEGER) AS verified_bytes
FROM device_pairings p
WHERE p.revoked_at IS NULL
  AND (
    p.agent_id IN (SELECT k.agent_id FROM device_pairing_kind k WHERE k.kind = 'PHONE')
    OR p.agent_id IN (SELECT m.agent_id FROM agent_mobile_telemetry m)
  )
ORDER BY p.friendly_label ASC, p.id ASC;

-- name: ListUnreportedPairings :many
-- Active pairings with no device_pairing_kind row, no scratch telemetry row,
-- and no mobile telemetry row. The server does not guess whether they are
-- workstations or phones until their first status report arrives.
SELECT
    p.agent_id,
    p.friendly_label,
    p.created_at AS paired_at,
    CAST(COALESCE((SELECT sn.last_seen_at FROM device_pairing_seen sn WHERE sn.agent_id = p.agent_id), 0) AS INTEGER) AS last_seen_at,
    CAST((SELECT COUNT(*) FROM node_creators nc WHERE nc.agent_id = p.agent_id) AS INTEGER) AS upload_count,
    CAST(COALESCE((SELECT MAX(nc.created_at) FROM node_creators nc WHERE nc.agent_id = p.agent_id), 0) AS INTEGER) AS last_upload_at
FROM device_pairings p
WHERE p.revoked_at IS NULL
  AND p.agent_id NOT IN (SELECT k.agent_id FROM device_pairing_kind k)
  AND p.agent_id NOT IN (SELECT s.agent_id FROM agent_scratch_telemetry s)
  AND p.agent_id NOT IN (SELECT m.agent_id FROM agent_mobile_telemetry m)
ORDER BY p.friendly_label ASC, p.id ASC;
