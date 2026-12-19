-- +goose Up
-- Removals queued to devices when a server trash applies everywhere (#1261).
-- One row per (device, node): the device holds a copy (it created the node, or
-- holds a content-dedup alias for it) and is asked to remove it. device_node_uuid
-- is the uuid the device knows the node by (its node_creators uuid, or its
-- node_uuid_aliases.alias_uuid). agent_id is free text like node_creators.agent_id
-- (no FK to device_pairings). Rows are never deleted: state records the outcome.
CREATE TABLE device_removals (
    id               INTEGER PRIMARY KEY,
    agent_id         TEXT    NOT NULL,
    node_id          INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    device_node_uuid TEXT    NOT NULL,
    created_at       INTEGER NOT NULL DEFAULT (unixepoch()),
    state            TEXT    NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'removed', 'declined', 'not_found', 'kept_modified', 'cancelled')),
    resolved_at      INTEGER,
    CHECK ((state = 'pending') = (resolved_at IS NULL))
);

-- At most one pending removal per device and node, so a repeated trash cannot
-- queue a second prompt.
CREATE UNIQUE INDEX ux_device_removals_pending
    ON device_removals (agent_id, node_id) WHERE state = 'pending';
CREATE INDEX ix_device_removals_node ON device_removals (node_id) WHERE state = 'pending';

-- +goose Down
DROP INDEX IF EXISTS ix_device_removals_node;
DROP INDEX IF EXISTS ux_device_removals_pending;
DROP TABLE device_removals;
