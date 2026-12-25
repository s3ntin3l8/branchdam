-- name: EnqueueAgentEvent :one
-- Backs POST /api/v1/agent/events: persists and returns 202 in increment 1.
-- Actually draining/processing these rows ships with the deferred
-- workstation-agent increment -- this table and endpoint exist now so that
-- increment is additive, not a schema migration.
INSERT INTO event_queue (event_uuid, agent_id, event_type, payload_json, status)
VALUES (?1, ?2, ?3, ?4, 'PENDING')
RETURNING id, event_uuid, agent_id, event_type, payload_json, status, retry_count, error_log, created_at, processed_at;

-- name: ListPendingAgentEvents :many
-- Claims only rows whose retry backoff has elapsed (next_attempt_at <= now,
-- unix seconds from the drainer's clock). A row deferred by
-- ScheduleAgentEventRetry stays PENDING but is skipped until then, so it
-- neither blocks the queue head nor burns its retry budget in seconds.
SELECT id, event_uuid, agent_id, event_type, payload_json, status, retry_count, error_log, created_at, processed_at, first_failed_at
FROM event_queue
WHERE status = 'PENDING' AND next_attempt_at <= sqlc.arg(now_unix)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(batch_limit);

-- name: MarkAgentEventProcessed :exec
UPDATE event_queue
SET status = 'PROCESSED', processed_at = unixepoch(), error_log = NULL
WHERE id = ?1;

-- name: MarkAgentEventFailed :exec
UPDATE event_queue
SET status = 'FAILED', processed_at = unixepoch(), error_log = ?2
WHERE id = ?1;

-- name: ScheduleAgentEventRetry :exec
-- Records one more failed attempt and defers the row until next_attempt_at
-- (unix seconds), computed by the drainer's exponential backoff.
UPDATE event_queue
SET retry_count = retry_count + 1, error_log = ?2, next_attempt_at = ?3
WHERE id = ?1;

-- name: GetAgentEventByUUIDAndAgent :one
SELECT id, event_uuid, agent_id, event_type, payload_json, status, retry_count, error_log, created_at, processed_at, next_attempt_at
FROM event_queue
WHERE event_uuid = ?1 AND agent_id = ?2;

-- name: GetLatestProcessedAgentEventByAgent :one
SELECT id, event_uuid, agent_id, event_type, payload_json, status, retry_count, error_log, created_at, processed_at
FROM event_queue
WHERE agent_id = ?1 AND status = 'PROCESSED'
ORDER BY processed_at DESC, id DESC
LIMIT 1;

-- name: CountPendingAgentEvents :one
SELECT COUNT(*)
FROM event_queue
WHERE status = 'PENDING';

-- name: CountAgentEventsByStatus :many
SELECT status, COUNT(*) AS total
FROM event_queue
GROUP BY status;

-- name: CountFailedAgentEventsByAgent :one
-- Permanently failed rows of one device, reported in its handshake.
SELECT COUNT(*)
FROM event_queue
WHERE status = 'FAILED' AND agent_id = sqlc.arg(agent_id);

-- name: CountDueAgentEvents :one
-- PENDING rows ListPendingAgentEvents would claim right now. DrainAll stops
-- once this reaches 0 even if deferred rows remain PENDING.
SELECT COUNT(*)
FROM event_queue
WHERE status = 'PENDING' AND next_attempt_at <= sqlc.arg(now_unix);

-- name: CountFailedAgentEvents :one
SELECT COUNT(*)
FROM event_queue
WHERE status = 'FAILED';

-- name: ListFailedAgentEvents :many
SELECT id, event_uuid, agent_id, event_type, error_log, retry_count, created_at, processed_at
FROM event_queue
WHERE status = 'FAILED'
ORDER BY id
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: ListFailedAgentEventIDs :many
SELECT id
FROM event_queue
WHERE status = 'FAILED'
ORDER BY id;

-- name: IsAgentEventSuperseded :one
-- 1 when a newer change has overtaken a move, delete or restore, so that
-- applying it now would undo that change: a later PROCESSED event from the
-- same device for the same node, or a change since the event first failed (the
-- node created, moved, trashed or restored by /agent/rebase or the web UI).
-- A change stamped in the same second or the next as an OLDER queued event of
-- that device and node was made by that event, which the failed one follows,
-- so it does not count. Other event types are idempotent and never superseded.
-- The json_valid guards are for rows that failed because their payload is
-- malformed.
SELECT CAST(COALESCE(
    f.event_type IN ('EVENT_NODE_MOVED', 'EVENT_PATH_REBASED', 'EVENT_NODE_DELETED', 'EVENT_NODE_RESTORED')
    AND (
        EXISTS (
            SELECT 1 FROM event_queue AS l
            WHERE l.id > f.id AND l.status = 'PROCESSED' AND l.agent_id = f.agent_id
              AND CASE f.event_type
                      WHEN 'EVENT_NODE_DELETED' THEN l.event_type IN ('EVENT_NODE_RESTORED', 'EVENT_NODE_MOVED', 'EVENT_PATH_REBASED', 'EVENT_NODE_CREATED', 'EVENT_VIRTUAL_NODE_CREATED')
                      WHEN 'EVENT_NODE_RESTORED' THEN l.event_type = 'EVENT_NODE_DELETED'
                      ELSE l.event_type IN ('EVENT_NODE_RESTORED', 'EVENT_NODE_MOVED', 'EVENT_PATH_REBASED', 'EVENT_NODE_CREATED', 'EVENT_VIRTUAL_NODE_CREATED')
                  END
              AND CASE WHEN json_valid(l.payload_json) THEN json_extract(l.payload_json, '$.nodeUuid') END
                  = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END
        )
        OR EXISTS (
            -- The node the event names, directly or through this device's
            -- content alias.
            SELECT 1 FROM media_nodes AS n
            WHERE n.node_uuid IN (
                    CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END,
                    (SELECT al.node_uuid FROM node_uuid_aliases AS al
                     WHERE al.agent_id = f.agent_id
                       AND al.alias_uuid = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END))
              AND (
                  (f.event_type <> 'EVENT_NODE_RESTORED' AND (
                      -- created
                      (n.created_at > COALESCE(f.first_failed_at, f.processed_at)
                       AND NOT EXISTS (
                           SELECT 1 FROM event_queue AS ec
                           WHERE ec.id < f.id AND ec.status = 'PROCESSED' AND ec.agent_id = f.agent_id
                             AND ec.processed_at BETWEEN n.created_at AND n.created_at + 1
                             AND CASE WHEN json_valid(ec.payload_json) THEN json_extract(ec.payload_json, '$.nodeUuid') END
                                 = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END))
                      -- restored in the web UI
                      OR EXISTS (
                          SELECT 1 FROM actor_audit AS a
                          WHERE a.resource_type = 'asset' AND a.resource_id = CAST(n.id AS TEXT)
                            AND a.event = 'asset.restored'
                            AND a.created_at > COALESCE(f.first_failed_at, f.processed_at))
                      -- restored by the device, possibly by a lower-id event
                      -- that ran after the failure
                      OR EXISTS (
                          SELECT 1 FROM actor_audit AS ar
                          WHERE ar.resource_type = 'asset' AND ar.resource_id = CAST(n.id AS TEXT)
                            AND ar.event = 'agent.restore_applied'
                            AND ar.created_at > COALESCE(f.first_failed_at, f.processed_at)
                            AND NOT EXISTS (
                                SELECT 1 FROM event_queue AS er
                                WHERE er.id < f.id AND er.status = 'PROCESSED' AND er.agent_id = f.agent_id
                                  AND er.event_type = 'EVENT_NODE_RESTORED'
                                  AND er.processed_at BETWEEN ar.created_at AND ar.created_at + 1
                                  AND CASE WHEN json_valid(er.payload_json) THEN json_extract(er.payload_json, '$.nodeUuid') END
                                      = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END))
                  ))
                  -- trashed
                  OR (f.event_type <> 'EVENT_NODE_DELETED' AND EXISTS (
                      SELECT 1 FROM node_trash_times AS t
                      WHERE t.node_id = n.id AND t.trashed_at > COALESCE(f.first_failed_at, f.processed_at)
                        AND NOT EXISTS (
                            SELECT 1 FROM event_queue AS et
                            WHERE et.id < f.id AND et.status = 'PROCESSED' AND et.agent_id = f.agent_id
                              AND et.processed_at BETWEEN t.trashed_at AND t.trashed_at + 1
                              AND CASE WHEN json_valid(et.payload_json) THEN json_extract(et.payload_json, '$.nodeUuid') END
                                  = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END)))
                  -- moved
                  OR (f.event_type <> 'EVENT_NODE_RESTORED' AND EXISTS (
                      SELECT 1 FROM node_path_history AS h
                      WHERE h.node_id = n.id AND h.replaced_at > COALESCE(f.first_failed_at, f.processed_at)
                        AND NOT EXISTS (
                            SELECT 1 FROM event_queue AS em
                            WHERE em.id < f.id AND em.status = 'PROCESSED' AND em.agent_id = f.agent_id
                              AND em.processed_at BETWEEN h.replaced_at AND h.replaced_at + 1
                              AND CASE WHEN json_valid(em.payload_json) THEN json_extract(em.payload_json, '$.nodeUuid') END
                                  = CASE WHEN json_valid(f.payload_json) THEN json_extract(f.payload_json, '$.nodeUuid') END)))
              )
        )
    ), 0) AS INTEGER) AS superseded
FROM event_queue AS f
WHERE f.id = sqlc.arg(id);

-- name: RequeueFailedAgentEvent :execrows
-- Puts one FAILED row back to PENDING with a fresh retry budget. Callers
-- check IsAgentEventSuperseded first, in the same transaction.
UPDATE event_queue
SET status = 'PENDING', retry_count = 0, next_attempt_at = 0,
    first_failed_at = COALESCE(first_failed_at, processed_at), processed_at = NULL
WHERE id = sqlc.arg(id) AND status = 'FAILED';
