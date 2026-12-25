-- Queries behind GET /readyz. Keep them trivial: the writer check holds the
-- single writer connection for as long as PingDatabase takes.

-- name: PingDatabase :one
SELECT 1;

-- name: CountActiveStorageLocations :one
SELECT COUNT(*) FROM storage_locations WHERE is_active = 1;
