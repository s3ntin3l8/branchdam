-- name: SetDeviceNodeOrigin :exec
-- Records that a paired device created a node. agent_id must be the
-- authenticated principal, never a payload field. The kind comes from the
-- device's last telemetry and stays NULL until it has posted one. First
-- writer wins.
INSERT INTO node_origins (node_id, kind, agent_id)
VALUES (
    sqlc.arg(node_id),
    (SELECT CASE k.kind WHEN 'PHONE' THEN 'mobile' ELSE 'agent' END
     FROM device_pairing_kind k WHERE k.agent_id = CAST(sqlc.arg(agent_id) AS TEXT)),
    CAST(sqlc.arg(agent_id) AS TEXT)
)
ON CONFLICT (node_id) DO NOTHING;

-- name: SetNodeOrigin :exec
-- Records a source that is no device (browser or scan). First writer wins.
INSERT INTO node_origins (node_id, kind)
VALUES (sqlc.arg(node_id), sqlc.arg(kind))
ON CONFLICT (node_id) DO NOTHING;

-- name: CopyNodeOrigin :exec
-- Gives a successor node the origin of the node it supersedes.
INSERT INTO node_origins (node_id, kind, agent_id)
SELECT CAST(sqlc.arg(to_node_id) AS INTEGER), o.kind, o.agent_id
FROM node_origins o
WHERE o.node_id = sqlc.arg(from_node_id)
ON CONFLICT (node_id) DO NOTHING;

-- name: FillDeviceOriginKind :many
-- A device's telemetry says what it is: fill in the kind on the nodes it
-- created before that was known. Rows with a kind are never changed.
UPDATE node_origins
SET kind = CASE CAST(sqlc.arg(pairing_kind) AS TEXT) WHEN 'PHONE' THEN 'mobile' ELSE 'agent' END
WHERE agent_id = CAST(sqlc.arg(agent_id) AS TEXT) AND kind IS NULL
RETURNING node_id;

-- name: GetNodeOrigin :one
SELECT * FROM node_origins WHERE node_id = ?1;
