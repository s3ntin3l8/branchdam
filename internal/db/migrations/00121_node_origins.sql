-- +goose Up
-- Where each node's file came from (docs/curation.md 2.2): the kind of
-- source and, for a paired device, its agent_id. Written in the transaction
-- that creates the node; the first writer wins. kind is NULL for a device
-- whose kind is not known yet (no telemetry post). 'inbox' is reserved for
-- the inbox intake.
CREATE TABLE node_origins (
    node_id    INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    kind       TEXT CHECK (kind IN ('mobile', 'agent', 'browser', 'scan', 'inbox')),
    agent_id   TEXT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);
-- The device filter and the telemetry backfill of NULL kinds.
CREATE INDEX node_origins_agent_idx ON node_origins (agent_id);

-- Nodes with a recorded creator came from that device; the rest get no row.
INSERT INTO node_origins (node_id, kind, agent_id, created_at)
SELECT n.id,
       CASE k.kind WHEN 'PHONE' THEN 'mobile' WHEN 'WORKSTATION' THEN 'agent' END,
       c.agent_id,
       c.created_at
FROM node_creators c
JOIN media_nodes n ON n.node_uuid = c.node_uuid
LEFT JOIN device_pairing_kind k ON k.agent_id = c.agent_id
ORDER BY n.id;

-- +goose Down
DROP TABLE node_origins;
