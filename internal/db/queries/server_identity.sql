-- name: EnsureServerID :exec
-- Keeps an existing id: the first insert wins for the life of the database.
INSERT INTO server_identity (id, server_id) VALUES (1, sqlc.arg(server_id))
ON CONFLICT (id) DO NOTHING;

-- name: GetServerID :one
SELECT server_id FROM server_identity WHERE id = 1;
