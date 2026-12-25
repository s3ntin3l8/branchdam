-- published_copies and publish_dirty: the publish reconciler
-- (docs/curation.md 4).

-- name: MarkPublishDirty :exec
INSERT INTO publish_dirty (node_id)
VALUES (sqlc.arg(node_id))
ON CONFLICT (node_id) DO UPDATE SET generation = generation + 1;

-- name: ListPublishDirty :many
SELECT node_id, generation FROM publish_dirty ORDER BY node_id;

-- name: ClearPublishDirty :exec
-- A node marked again since it was read keeps its mark.
DELETE FROM publish_dirty
WHERE node_id = sqlc.arg(node_id) AND generation = sqlc.arg(generation);

-- name: ClearAllPublishDirty :exec
-- While publishing is off nothing reads the marks.
DELETE FROM publish_dirty;

-- name: CountPublishDirty :one
SELECT COUNT(*) FROM publish_dirty;

-- name: ListPublishCandidateNodeIDs :many
-- Every file the daily full pass looks at: the sources of copies, and the
-- files a person made a choice about.
SELECT source_node_id AS node_id FROM published_copies
UNION
SELECT node_id FROM publish_overrides
ORDER BY 1;

-- name: ListUnfinishedPublishNodeIDs :many
-- Copies an interrupted pass left behind, and failures due for a retry
-- (next_retry_unix is 0 when there is nothing to retry).
SELECT source_node_id FROM published_copies
WHERE state IN ('PENDING', 'REMOVING')
   OR (next_retry_unix > 0 AND next_retry_unix <= sqlc.arg(now))
ORDER BY source_node_id;

-- name: ListSupersededPublishSources :many
-- Copies whose source was replaced by a newer version of the same file.
SELECT p.id, CAST(n.superseded_by AS INTEGER) AS successor_id
FROM published_copies p
JOIN media_nodes n ON n.id = p.source_node_id
WHERE n.superseded_by IS NOT NULL
ORDER BY p.id;

-- name: RebindPublishedCopy :execrows
-- Moves a copy, and its reserved path, to the successor of its source.
UPDATE published_copies
SET source_node_id = sqlc.arg(successor_id), updated_at = unixepoch()
WHERE published_copies.id = sqlc.arg(id)
  AND NOT EXISTS (SELECT 1 FROM published_copies o WHERE o.source_node_id = sqlc.arg(successor_id));

-- name: GetPublishedCopyBySource :one
SELECT * FROM published_copies WHERE source_node_id = sqlc.arg(source_node_id);

-- name: PublishPathReserved :one
SELECT CAST(EXISTS (SELECT 1 FROM published_copies WHERE path = sqlc.arg(path)) AS INTEGER) AS reserved;

-- name: IsPublishedCopyNode :one
SELECT CAST(EXISTS (SELECT 1 FROM published_copies WHERE copy_node_id = sqlc.arg(node_id)) AS INTEGER) AS is_copy;

-- name: ReservePublishedCopy :one
INSERT INTO published_copies (
    source_node_id, path, method, source_hash, size_bytes, mtime_unix,
    state, error, retry_count, next_retry_unix
) VALUES (
    sqlc.arg(source_node_id), sqlc.arg(path), sqlc.arg(method), sqlc.arg(source_hash),
    sqlc.arg(size_bytes), sqlc.arg(mtime_unix), sqlc.arg(state), sqlc.arg(error),
    sqlc.arg(retry_count), sqlc.arg(next_retry_unix)
)
RETURNING *;

-- name: SetPublishedCopyPending :exec
-- What is about to be written, recorded before the file exists. For a
-- preview the hash, size and mtime are those of the written file, and
-- input_hash says what it was made from.
UPDATE published_copies
SET state = 'PENDING', source_hash = sqlc.arg(source_hash), size_bytes = sqlc.arg(size_bytes),
    mtime_unix = sqlc.arg(mtime_unix), input_hash = sqlc.arg(input_hash), error = '',
    updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: SetPublishedCopyPublished :exec
UPDATE published_copies
SET state = 'PUBLISHED', method = sqlc.arg(method), copy_node_id = sqlc.arg(copy_node_id),
    source_hash = sqlc.arg(source_hash), size_bytes = sqlc.arg(size_bytes),
    mtime_unix = sqlc.arg(mtime_unix), error = '', retry_count = 0, next_retry_unix = 0,
    updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: SetPublishedCopyState :exec
UPDATE published_copies
SET state = sqlc.arg(state), error = sqlc.arg(error), retry_count = sqlc.arg(retry_count),
    next_retry_unix = sqlc.arg(next_retry_unix), updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: SetPublishedCopyForeign :exec
-- A file publishing did not write is at the path. Forgetting what was
-- written keeps any later pass from taking it for the copy.
UPDATE published_copies
SET state = 'CONFLICT', error = sqlc.arg(error), source_hash = '', retry_count = 0,
    next_retry_unix = 0, updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: AdoptPublishedNode :exec
-- The node at a published path describes the file just written there. The
-- perceptual hash, probed metadata and preview clip of earlier bytes no
-- longer count; the clip worker queues a 'NONE' video again.
UPDATE media_nodes
SET lifecycle_state = 'ACTIVE', size_bytes = sqlc.arg(size_bytes), mtime_unix = sqlc.arg(mtime_unix),
    fast_hash = sqlc.arg(fast_hash), full_hash = NULL, indexing_status = 'INDEXED_SHALLOW',
    phash = NULL, probe_fingerprint = '',
    preview_clip_state = 'NONE', preview_clip_version = '', preview_clip_attempts = 0,
    preview_clip_next_attempt_unix = 0,
    last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: CountPublishedCopiesByState :many
SELECT state, COUNT(*) AS total FROM published_copies GROUP BY state ORDER BY state;

-- name: ListPublishProblems :many
SELECT id, source_node_id, path, state, error FROM published_copies
WHERE state IN ('CONFLICT', 'FAILED') OR error <> ''
ORDER BY updated_at DESC, id DESC
LIMIT sqlc.arg('limit');
