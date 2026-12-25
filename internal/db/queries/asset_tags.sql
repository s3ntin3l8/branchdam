-- name: ListAssetTags :many
SELECT id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id
FROM asset_tags
WHERE node_id = ?1
ORDER BY tag ASC;

-- name: GetAssetTag :one
SELECT id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id
FROM asset_tags
WHERE node_id = ?1 AND tag = ?2;

-- name: InsertAssetTag :one
INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, pat_id)
VALUES (?1, ?2, ?3, ?4, ?5)
RETURNING id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id;

-- name: DeleteAssetTag :execrows
DELETE FROM asset_tags WHERE node_id = ?1 AND tag = ?2;

-- name: ClaimAssetTag :one
-- A writer re-adding a tag held by a lower source takes the row. A person
-- (source user) takes any non-user row; an assistant takes a projected one
-- (catalog, embedded, auto, lineage). pat_id follows the writer, so a revert deletes
-- only what an assistant wrote, and the projection columns are cleared.
UPDATE asset_tags
SET source = sqlc.arg('source'), created_by_user_id = sqlc.arg('created_by_user_id'), pat_id = sqlc.narg('pat_id'),
    confidence = NULL, model = NULL, source_node_id = NULL
WHERE node_id = sqlc.arg('node_id') AND tag = sqlc.arg('tag')
  AND source NOT IN ('user', sqlc.arg('source'))
RETURNING id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id;

-- name: ListTagCounts :many
-- Same live-node predicate as ListMediaNodes: not archived, not
-- trashed, not superseded.
SELECT t.tag, COUNT(*) AS count
FROM asset_tags t
JOIN media_nodes n ON n.id = t.node_id
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
GROUP BY t.tag
ORDER BY t.tag ASC;

-- name: DeleteAssistantTags :many
-- Only assistant rows. Returns the node of every deleted row so the caller
-- can re-derive what a lower source (embedded, lineage) would project there.
DELETE FROM asset_tags
WHERE source = 'assistant'
  AND (pat_id = sqlc.narg('pat_id') OR sqlc.narg('pat_id') IS NULL)
  AND (created_at >= sqlc.narg('since_unix') OR sqlc.narg('since_unix') IS NULL)
RETURNING node_id;

-- name: HideAssetTag :exec
-- A person removed the tag: no projection adds it back (asset_tags_hidden).
INSERT INTO asset_tags_hidden (node_id, tag) VALUES (?1, ?2)
ON CONFLICT (node_id, tag) DO NOTHING;

-- name: UnhideAssetTag :execrows
DELETE FROM asset_tags_hidden WHERE node_id = ?1 AND tag = ?2;

-- name: IsAssetTagHidden :one
-- Whether a person removed the tag from the node (asset_tags_hidden).
SELECT EXISTS (SELECT 1 FROM asset_tags_hidden WHERE node_id = ?1 AND tag = ?2) AS hidden;

-- name: ListKeywordMetadata :many
-- The embedded keyword lists of the given nodes (a JSON array of ids).
-- Values are a JSON array of strings (probe.ParseKeywords).
SELECT node_id, key, value FROM node_metadata
WHERE key IN ('XMP:Subject', 'XMP:HierarchicalSubject', 'IPTC:Keywords')
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, key;

-- name: ListNodeTagSources :many
-- Every tag row of the given nodes (a JSON array of ids) with its source.
SELECT node_id, tag, source FROM asset_tags
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, tag;

-- name: ListEmbeddedTagCandidates :many
-- Every node the embedded projection could touch: it carries keyword
-- metadata or an embedded row. Used by the one-time global backfill
-- (internal/sync), which refreshes them in batches.
SELECT DISTINCT node_id FROM node_metadata
WHERE key IN ('XMP:Subject', 'XMP:HierarchicalSubject', 'IPTC:Keywords')
UNION
SELECT DISTINCT node_id FROM asset_tags WHERE source = 'embedded'
ORDER BY node_id;

-- name: DeleteEmbeddedTag :exec
DELETE FROM asset_tags WHERE node_id = ?1 AND tag = ?2 AND source = 'embedded';

-- name: UpsertEmbeddedTag :execrows
-- A file keyword. Outranks auto and lineage, never user, assistant or
-- catalog, and never re-adds a tag a person removed.
INSERT INTO asset_tags (node_id, tag, source, created_by_user_id)
SELECT sqlc.arg(node_id), sqlc.arg(tag), 'embedded', sqlc.arg(created_by_user_id)
WHERE NOT EXISTS (SELECT 1 FROM asset_tags_hidden h WHERE h.node_id = sqlc.arg(node_id) AND h.tag = sqlc.arg(tag))
ON CONFLICT (node_id, tag) DO UPDATE SET
    source = 'embedded', created_by_user_id = excluded.created_by_user_id, pat_id = NULL,
    confidence = NULL, model = NULL, source_node_id = NULL
WHERE asset_tags.source IN ('auto', 'lineage');

-- name: ListDerivedTagLineage :many
-- The lineage rows the graph calls for. Tags follow lineage down only:
-- parent (edge source) to child (edge target) over active, accepted
-- PROXY_OF/DERIVED_FROM/FINAL_EXPORT/CAMERA_PAIR edges between live nodes, chaining
-- (master -> render -> export -> proxy). The walk starts from every
-- non-lineage row on a live node. A node reachable from several parents
-- gets the union; origin_id is the originating node (lowest id on a tie).
-- FRAME_OF is left out on purpose: the frames of a set do not take the first
-- frame's tags. A hidden tag stops the copy at that node and below it. UNION (not UNION
-- ALL) ends a cycle: nothing enforces a DAG.
WITH RECURSIVE live_edge AS (
    SELECT e.source_node_id AS parent_id, e.target_node_id AS child_id
    FROM media_edges e
    JOIN media_nodes p ON p.id = e.source_node_id
    JOIN media_nodes c ON c.id = e.target_node_id
    WHERE e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND p.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND p.superseded_by IS NULL
      AND c.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND c.superseded_by IS NULL
), walk(node_id, tag, origin_id) AS (
    SELECT t.node_id AS node_id, t.tag AS tag, t.node_id AS origin_id
    FROM asset_tags t JOIN media_nodes n ON n.id = t.node_id
    WHERE t.source <> 'lineage'
      AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
    UNION
    SELECT le.child_id AS node_id, w.tag AS tag, w.origin_id AS origin_id
    FROM walk w JOIN live_edge le ON le.parent_id = w.node_id
    WHERE NOT EXISTS (SELECT 1 FROM asset_tags_hidden h WHERE h.node_id = le.child_id AND h.tag = w.tag)
)
SELECT walk.node_id AS node_id, walk.tag AS tag, CAST(min(walk.origin_id) AS INTEGER) AS origin_id
FROM walk
WHERE walk.node_id <> walk.origin_id
  AND NOT EXISTS (SELECT 1 FROM asset_tags x WHERE x.node_id = walk.node_id AND x.tag = walk.tag AND x.source <> 'lineage')
GROUP BY walk.node_id, walk.tag
ORDER BY walk.node_id, walk.tag;

-- name: ListLineageTags :many
SELECT node_id, tag, source_node_id FROM asset_tags WHERE source = 'lineage'
ORDER BY node_id, tag;

-- name: ListTagLineageScope :many
-- The given nodes (a JSON array of ids) and every node below them over the
-- edges ListDerivedTagLineage follows: the nodes whose lineage rows a tag
-- write on the given nodes can change.
WITH RECURSIVE live_edge AS (
    SELECT e.source_node_id AS parent_id, e.target_node_id AS child_id
    FROM media_edges e
    JOIN media_nodes p ON p.id = e.source_node_id
    JOIN media_nodes c ON c.id = e.target_node_id
    WHERE e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND p.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND p.superseded_by IS NULL
      AND c.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND c.superseded_by IS NULL
), down(node_id) AS (
    SELECT CAST(j.value AS INTEGER) AS node_id FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)) j
    UNION
    SELECT le.child_id AS node_id FROM down d JOIN live_edge le ON le.parent_id = d.node_id
)
SELECT CAST(down.node_id AS INTEGER) AS node_id FROM down ORDER BY down.node_id;

-- name: ListDerivedTagLineageIn :many
-- ListDerivedTagLineage restricted to the given nodes (a JSON array of ids,
-- from ListTagLineageScope). The walk only starts from tag rows on those
-- nodes' ancestors (and the nodes themselves), the only rows that can reach
-- them, and only descends into nodes in up (every node on a path from an
-- ancestor to a scope node is itself an ancestor of it), so a tag write
-- costs its scope plus their ancestors, not the ancestors' whole subtrees.
WITH RECURSIVE live_edge AS (
    SELECT e.source_node_id AS parent_id, e.target_node_id AS child_id
    FROM media_edges e
    JOIN media_nodes p ON p.id = e.source_node_id
    JOIN media_nodes c ON c.id = e.target_node_id
    WHERE e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND p.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND p.superseded_by IS NULL
      AND c.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND c.superseded_by IS NULL
), scope(node_id) AS (
    SELECT CAST(j.value AS INTEGER) AS node_id FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)) j
), up(node_id) AS (
    SELECT s.node_id AS node_id FROM scope s
    UNION
    SELECT le.parent_id AS node_id FROM up u JOIN live_edge le ON le.child_id = u.node_id
), walk(node_id, tag, origin_id) AS (
    SELECT t.node_id AS node_id, t.tag AS tag, t.node_id AS origin_id
    FROM asset_tags t JOIN media_nodes n ON n.id = t.node_id
    WHERE t.source <> 'lineage'
      AND t.node_id IN (SELECT up.node_id FROM up)
      AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
    UNION
    SELECT le.child_id AS node_id, w.tag AS tag, w.origin_id AS origin_id
    FROM walk w JOIN live_edge le ON le.parent_id = w.node_id
    WHERE NOT EXISTS (SELECT 1 FROM asset_tags_hidden h WHERE h.node_id = le.child_id AND h.tag = w.tag)
      AND le.child_id IN (SELECT up.node_id FROM up)
)
SELECT walk.node_id AS node_id, walk.tag AS tag, CAST(min(walk.origin_id) AS INTEGER) AS origin_id
FROM walk
WHERE walk.node_id <> walk.origin_id
  AND walk.node_id IN (SELECT scope.node_id FROM scope)
  AND NOT EXISTS (SELECT 1 FROM asset_tags x WHERE x.node_id = walk.node_id AND x.tag = walk.tag AND x.source <> 'lineage')
GROUP BY walk.node_id, walk.tag
ORDER BY walk.node_id, walk.tag;

-- name: ListLineageTagsIn :many
-- The lineage rows of the given nodes (a JSON array of ids).
SELECT node_id, tag, source_node_id FROM asset_tags
WHERE source = 'lineage'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY node_id, tag;

-- name: DeleteLineageTag :exec
DELETE FROM asset_tags WHERE node_id = ?1 AND tag = ?2 AND source = 'lineage';

-- name: InsertLineageTag :execrows
-- Lineage is the lowest source: it never replaces a row, and a node already
-- holding the tag keeps its own row.
INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, source_node_id)
VALUES (?1, ?2, 'lineage', ?3, ?4)
ON CONFLICT (node_id, tag) DO NOTHING;

-- name: ListAssetAnnotations :many
SELECT id, node_id, kind, text, source, model, created_by_user_id, pat_id, created_at, updated_at
FROM asset_annotations
WHERE node_id = ?1
ORDER BY kind ASC, source ASC, id ASC;

-- name: UpsertAssetDescription :one
INSERT INTO asset_annotations (node_id, kind, text, source, model, created_by_user_id, pat_id)
VALUES (?1, 'description', ?2, ?3, ?4, ?5, ?6)
ON CONFLICT (node_id, source) WHERE kind = 'description' DO UPDATE SET
    text = excluded.text,
    model = excluded.model,
    created_by_user_id = excluded.created_by_user_id,
    pat_id = excluded.pat_id,
    updated_at = unixepoch()
RETURNING id, node_id, kind, text, source, model, created_by_user_id, pat_id, created_at, updated_at;

-- name: UpdateAssistantNote :one
-- Replaces the oldest assistant note on a node. Only source = 'assistant'
-- rows are touched, so a user note is never overwritten.
UPDATE asset_annotations SET
    text = ?2,
    model = ?3,
    created_by_user_id = ?4,
    pat_id = ?5,
    updated_at = unixepoch()
WHERE id = (SELECT a.id FROM asset_annotations a
            WHERE a.node_id = ?1 AND a.kind = 'note' AND a.source = 'assistant'
            ORDER BY a.id LIMIT 1)
RETURNING id, node_id, kind, text, source, model, created_by_user_id, pat_id, created_at, updated_at;

-- name: InsertAssetNote :one
INSERT INTO asset_annotations (node_id, kind, text, source, model, created_by_user_id, pat_id)
VALUES (?1, 'note', ?2, ?3, ?4, ?5, ?6)
RETURNING id, node_id, kind, text, source, model, created_by_user_id, pat_id, created_at, updated_at;

-- name: DeleteAssistantAnnotations :many
DELETE FROM asset_annotations
WHERE source = 'assistant'
  AND (pat_id = sqlc.narg('pat_id') OR sqlc.narg('pat_id') IS NULL)
  AND (created_at >= sqlc.narg('since_unix') OR sqlc.narg('since_unix') IS NULL)
RETURNING node_id;
