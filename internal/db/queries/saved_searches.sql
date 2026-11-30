-- saved_searches: smart collections (00058_saved_searches.sql). A row is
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
       u.username AS owner_name
FROM saved_searches AS s
JOIN users AS u ON u.id = s.user_id
WHERE s.id = ?1 AND (s.user_id = ?2 OR s.shared = 1);

-- name: ListVisibleSavedSearches :many
-- The caller's own collections plus every shared one, by name then id.
SELECT s.id AS id, s.user_id AS user_id, s.name AS name, s.query_json AS query_json,
       s.shared AS shared, s.created_at AS created_at, s.updated_at AS updated_at,
       u.username AS owner_name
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
