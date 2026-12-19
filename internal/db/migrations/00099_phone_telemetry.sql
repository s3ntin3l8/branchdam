-- +goose Up
-- Paired-phone health on Storage health.
--
-- agent_mobile_telemetry is the sibling of agent_scratch_telemetry for a
-- phone: the latest report from the optional `mobile` block of
-- POST /api/v1/agent/telemetry, one row per agent_id (no history). The
-- device's free/total/used space is stored here too, so a phone never
-- writes a workstation scratch row. battery_level is 0-100 and
-- network_type is wifi, cellular or none (both validated at the route).
-- reported_at is the server's receive time, which the stale flag uses so a
-- phone with a wrong clock cannot look fresh. No FK and no trigger, like
-- agent_scratch_telemetry: the row survives a pairing being revoked.
CREATE TABLE agent_mobile_telemetry (
    agent_id            TEXT    PRIMARY KEY,
    timestamp_unix      INTEGER NOT NULL,
    total_bytes         INTEGER NOT NULL DEFAULT 0,
    free_bytes          INTEGER NOT NULL DEFAULT 0,
    used_bytes          INTEGER NOT NULL DEFAULT 0,
    pending_queue_count INTEGER NOT NULL DEFAULT 0,
    failed_queue_count  INTEGER NOT NULL DEFAULT 0,
    backed_up_bytes     INTEGER NOT NULL DEFAULT 0,
    backed_up_count     INTEGER NOT NULL DEFAULT 0,
    safe_to_free_bytes  INTEGER NOT NULL DEFAULT 0,
    safe_to_free_count  INTEGER NOT NULL DEFAULT 0,
    battery_level       INTEGER NOT NULL DEFAULT 0,
    is_charging         INTEGER NOT NULL DEFAULT 0,
    network_type        TEXT    NOT NULL DEFAULT 'none',
    reported_at         INTEGER NOT NULL
);

-- Last time a pairing's device reached the server (handshake or
-- telemetry), one row per agent_id, absent until the first contact. A side
-- table rather than a device_pairings column keeps that table's shape (and
-- the sqlc DevicePairing model the pairing queries return) unchanged.
CREATE TABLE device_pairing_seen (
    agent_id     TEXT    PRIMARY KEY,
    last_seen_at INTEGER NOT NULL
);

-- What a pairing's telemetry says it is. Written on every telemetry post
-- (PHONE with a `mobile` block, WORKSTATION without), and not touched by the
-- Storage health "dismiss" of a workstation's scratch row, so a dismissed
-- workstation cannot be mistaken for a phone that never reported. Pairings
-- with no row are of unknown kind. Existing scratch rows seed WORKSTATION.
CREATE TABLE device_pairing_kind (
    agent_id TEXT PRIMARY KEY,
    kind     TEXT NOT NULL CHECK (kind IN ('PHONE', 'WORKSTATION'))
);
INSERT INTO device_pairing_kind (agent_id, kind)
SELECT agent_id, 'WORKSTATION' FROM agent_scratch_telemetry;

-- The Phones card counts and dates each pairing's uploads by agent_id.
CREATE INDEX node_creators_agent_created_idx ON node_creators (agent_id, created_at);

-- +goose Down
DROP INDEX node_creators_agent_created_idx;
DROP TABLE device_pairing_kind;
DROP TABLE device_pairing_seen;
DROP TABLE agent_mobile_telemetry;
