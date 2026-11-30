-- Tag rules: a CLIP text prompt that assigns a tag (source auto) to every
-- indexed node scoring at or above threshold. See internal/smartsearch
-- (rules.go) and docs/smart-search.md.

-- name: ListTagRules :many
SELECT id, tag, prompt, threshold, enabled, created_by_user_id, created_at, updated_at
FROM tag_rules
ORDER BY id;

-- name: ListEnabledTagRules :many
SELECT id, tag, prompt, threshold, enabled, created_by_user_id, created_at, updated_at
FROM tag_rules
WHERE enabled = 1
ORDER BY id;

-- name: GetTagRule :one
SELECT id, tag, prompt, threshold, enabled, created_by_user_id, created_at, updated_at
FROM tag_rules
WHERE id = ?1;

-- name: InsertTagRule :one
INSERT INTO tag_rules (tag, prompt, threshold, enabled, created_by_user_id)
VALUES (?1, ?2, ?3, ?4, ?5)
RETURNING id, tag, prompt, threshold, enabled, created_by_user_id, created_at, updated_at;

-- name: UpdateTagRule :one
UPDATE tag_rules
SET tag = sqlc.arg(tag), prompt = sqlc.arg(prompt), threshold = sqlc.arg(threshold),
    enabled = sqlc.arg(enabled), updated_at = unixepoch()
WHERE id = sqlc.arg(id)
RETURNING id, tag, prompt, threshold, enabled, created_by_user_id, created_at, updated_at;

-- name: DeleteTagRule :execrows
DELETE FROM tag_rules WHERE id = ?1;

-- name: ListAutoTagsIn :many
-- The auto rows of the given nodes (a JSON array of ids).
SELECT node_id, tag, confidence, model FROM asset_tags
WHERE source = 'auto'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, tag;

-- name: ListAutoTagNodeIDs :many
-- Every node holding an auto row: the rule sweep reconciles them too, so a
-- deleted or disabled rule's rows go even where the node is not indexed.
SELECT DISTINCT node_id FROM asset_tags WHERE source = 'auto' ORDER BY node_id;

-- name: UpsertAutoTag :execrows
-- A machine tag. Outranks lineage only: never replaces a user, assistant or
-- embedded row, and never re-adds a tag a person removed.
INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, confidence, model)
SELECT sqlc.arg(node_id), sqlc.arg(tag), 'auto', sqlc.arg(created_by_user_id),
       CAST(sqlc.arg(confidence) AS REAL), CAST(sqlc.arg(model) AS TEXT)
WHERE NOT EXISTS (SELECT 1 FROM asset_tags_hidden h WHERE h.node_id = sqlc.arg(node_id) AND h.tag = sqlc.arg(tag))
ON CONFLICT (node_id, tag) DO UPDATE SET
    source = 'auto', created_by_user_id = excluded.created_by_user_id, pat_id = NULL,
    confidence = excluded.confidence, model = excluded.model, source_node_id = NULL
WHERE asset_tags.source IN ('auto', 'lineage');

-- name: DeleteAutoTag :exec
DELETE FROM asset_tags WHERE node_id = ?1 AND tag = ?2 AND source = 'auto';
