-- saved_searches: smart collections (00060_saved_searches.sql). A row is
-- visible to its owner, and to everyone when shared = 1. Every read by id
-- takes the caller and applies the same visibility rule, so a private
-- collection of another user is indistinguishable from a missing one.

-- name: CreateSavedSearch :one
INSERT INTO saved_searches (user_id, name, query_json, shared, created_at, updated_at)
VALUES (?1, ?2, ?3, ?4, unixepoch(), unixepoch())
RETURNING *;

-- name: GetVisibleSavedSearch :one
-- One collection by id if the caller (?2) owns it or it is shared.
SELECT s.id AS id, s.user_id AS user_id, s.name AS name, s.query_json AS query_json,
       s.shared AS shared, s.created_at AS created_at, s.updated_at AS updated_at,
       s.publish_enabled AS publish_enabled,
       u.username AS owner_name,
       (SELECT COUNT(*) FROM saved_search_items AS i
          JOIN media_nodes AS n ON n.id = i.node_id
         WHERE i.saved_search_id = s.id AND i.mode = 'INCLUDE'
           AND n.superseded_by IS NULL
           AND NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = n.id)) AS included_count,
       (SELECT COUNT(*) FROM saved_search_items AS i
          JOIN media_nodes AS n ON n.id = i.node_id
         WHERE i.saved_search_id = s.id AND i.mode = 'EXCLUDE'
           AND n.superseded_by IS NULL
           AND NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = n.id)) AS excluded_count
FROM saved_searches AS s
JOIN users AS u ON u.id = s.user_id
WHERE s.id = ?1 AND (s.user_id = ?2 OR s.shared = 1);

-- name: ListVisibleSavedSearches :many
-- The caller's own collections plus every shared one, by name then id.
SELECT s.id AS id, s.user_id AS user_id, s.name AS name, s.query_json AS query_json,
       s.shared AS shared, s.created_at AS created_at, s.updated_at AS updated_at,
       s.publish_enabled AS publish_enabled,
       u.username AS owner_name,
       (SELECT COUNT(*) FROM saved_search_items AS i
          JOIN media_nodes AS n ON n.id = i.node_id
         WHERE i.saved_search_id = s.id AND i.mode = 'INCLUDE'
           AND n.superseded_by IS NULL
           AND NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = n.id)) AS included_count,
       (SELECT COUNT(*) FROM saved_search_items AS i
          JOIN media_nodes AS n ON n.id = i.node_id
         WHERE i.saved_search_id = s.id AND i.mode = 'EXCLUDE'
           AND n.superseded_by IS NULL
           AND NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = n.id)) AS excluded_count
FROM saved_searches AS s
JOIN users AS u ON u.id = s.user_id
WHERE s.user_id = ?1 OR s.shared = 1
ORDER BY s.name, s.id;

-- name: UpdateSavedSearch :one
-- Owner-only: no row when ?2 does not own collection ?1.
UPDATE saved_searches
SET name = ?3, query_json = ?4, shared = ?5, updated_at = unixepoch()
WHERE id = ?1 AND user_id = ?2
RETURNING *;

-- name: DeleteSavedSearch :execrows
-- Repeats the visibility rule (owner ?2, or shared) so a collection made
-- private after the handler's check is never deleted by someone else.
DELETE FROM saved_searches WHERE id = ?1 AND (user_id = ?2 OR shared = 1);

-- name: UpsertSavedSearchItem :execrows
-- One hand-picked node (00085). Setting the other mode flips the row.
INSERT INTO saved_search_items (saved_search_id, node_id, mode, added_by_user_id, created_at)
VALUES (?1, ?2, ?3, ?4, unixepoch())
ON CONFLICT (saved_search_id, node_id) DO UPDATE
SET mode = excluded.mode, added_by_user_id = excluded.added_by_user_id, created_at = excluded.created_at
WHERE saved_search_items.mode <> excluded.mode;

-- name: ListSavedSearchIncludedIDs :many
SELECT node_id FROM saved_search_items WHERE saved_search_id = ?1 AND mode = 'INCLUDE';

-- name: CopySavedSearchItems :exec
-- Carries a superseded node's items to its successor, in every collection.
-- A row the successor already has is kept.
INSERT INTO saved_search_items (saved_search_id, node_id, mode, added_by_user_id, created_at)
SELECT i.saved_search_id, CAST(sqlc.arg('successor_id') AS INTEGER), i.mode, i.added_by_user_id, i.created_at
FROM saved_search_items AS i
WHERE i.node_id = sqlc.arg('superseded_id')
ON CONFLICT (saved_search_id, node_id) DO NOTHING;

-- name: DeleteSavedSearchItems :exec
-- Run before DeleteSavedSearch in the same transaction, under the same
-- visibility rule (owner ?2, or shared).
DELETE FROM saved_search_items
WHERE saved_search_items.saved_search_id = ?1
  AND EXISTS (SELECT 1 FROM saved_searches AS s
              WHERE s.id = ?1 AND (s.user_id = ?2 OR s.shared = 1));
