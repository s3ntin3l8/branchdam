-- "Move to archive" for renders already in exports (docs/curation.md 5.4):
-- the pending removal of the exports file, and what carries over to the
-- archive node.

-- name: InsertArchiveMove :exec
INSERT INTO archive_moves (
    source_node_id, archive_node_id, path, size_bytes, mtime_ns, full_hash, archive_hash,
    manifest_node_id, manifest_path, manifest_size_bytes, manifest_mtime_ns, manifest_hash,
    manifest_copy_path
) VALUES (
    sqlc.arg(source_node_id), sqlc.arg(archive_node_id), sqlc.arg(path), sqlc.arg(size_bytes),
    sqlc.arg(mtime_ns), sqlc.arg(full_hash), sqlc.arg(archive_hash), sqlc.arg(manifest_node_id),
    sqlc.arg(manifest_path), sqlc.arg(manifest_size_bytes), sqlc.arg(manifest_mtime_ns),
    sqlc.arg(manifest_hash), sqlc.arg(manifest_copy_path)
);

-- name: ListPendingArchiveMoves :many
SELECT * FROM archive_moves WHERE state = 'PENDING' ORDER BY id;

-- name: GetLatestArchiveMove :one
SELECT * FROM archive_moves WHERE source_node_id = sqlc.arg(source_node_id) ORDER BY id DESC LIMIT 1;

-- name: SetArchiveMoveState :execrows
UPDATE archive_moves SET state = sqlc.arg(state), note = sqlc.arg(note), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND state = 'PENDING';

-- name: CountOtherLiveNodesByFullHash :one
SELECT COUNT(*) FROM media_nodes
WHERE full_hash = sqlc.arg(full_hash) AND lifecycle_state IN ('ACTIVE', 'HIDDEN') AND id <> sqlc.arg(node_id);

-- name: ReleaseExportFullHash :exec
-- Only one live node may hold a full hash, and it is the archive's from now
-- on. Like any file the server writes into exports, this one keeps none.
UPDATE media_nodes
SET full_hash = NULL, indexing_status = 'INDEXED_SHALLOW', updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND full_hash IS NOT NULL;

-- name: CopyAssetTags :exec
INSERT OR IGNORE INTO asset_tags (node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), t.tag, t.source, t.created_by_user_id, t.pat_id, t.created_at,
       t.confidence, t.model, t.source_node_id
FROM asset_tags AS t WHERE t.node_id = sqlc.arg(from_id);

-- name: CopyHiddenAssetTags :exec
INSERT OR IGNORE INTO asset_tags_hidden (node_id, tag)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), t.tag FROM asset_tags_hidden AS t WHERE t.node_id = sqlc.arg(from_id);

-- name: CopyAssetAnnotations :exec
INSERT INTO asset_annotations (node_id, kind, text, source, model, created_by_user_id, pat_id, created_at, updated_at)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), a.kind, a.text, a.source, a.model, a.created_by_user_id, a.pat_id,
       a.created_at, a.updated_at
FROM asset_annotations AS a WHERE a.node_id = sqlc.arg(from_id) ORDER BY a.id;

-- name: CopyAssetFields :exec
-- A person's, an assistant's and a catalog's value replace what the new
-- file's own metadata projected for the same source.
INSERT OR REPLACE INTO asset_fields (node_id, field, value, source, user_id, updated_at)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), f.field, f.value, f.source, f.user_id, f.updated_at
FROM asset_fields AS f WHERE f.node_id = sqlc.arg(from_id) AND f.source <> 'embedded';

-- name: CopyCatalogAnnotations :exec
INSERT OR IGNORE INTO catalog_annotations (app, catalog_key, node_id, rating, pick, color_label, edited_at, edit_tools_json, updated_at, revision)
SELECT c.app, c.catalog_key, CAST(sqlc.arg(to_id) AS INTEGER), c.rating, c.pick, c.color_label, c.edited_at,
       c.edit_tools_json, c.updated_at, c.revision
FROM catalog_annotations AS c WHERE c.node_id = sqlc.arg(from_id);

-- name: CopyNodePeople :exec
-- A name a person confirmed on a face becomes theirs: the faces of the new
-- file are detected afresh.
INSERT OR REPLACE INTO node_people (node_id, person_name, source, immich_person_id, source_node_id, created_at)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), p.person_name,
       CASE WHEN p.source IN ('faces', 'faces_proxy') AND EXISTS (
           SELECT 1 FROM face_appearances AS a JOIN face_clusters AS c ON c.id = a.cluster_id
           WHERE a.node_id = p.node_id AND a.assigned_by = 'user' AND c.person_name = p.person_name
       ) THEN 'user' ELSE p.source END,
       p.immich_person_id, p.source_node_id, p.created_at
FROM node_people AS p WHERE p.node_id = sqlc.arg(from_id);

-- name: CopyHiddenNodePeople :exec
INSERT OR IGNORE INTO node_people_hidden (node_id, person_name)
SELECT CAST(sqlc.arg(to_id) AS INTEGER), p.person_name FROM node_people_hidden AS p WHERE p.node_id = sqlc.arg(from_id);

-- name: DeactivateEdgesBetween :exec
-- The exports file is not a parent or a version of its own archive copy. A
-- link a person reviewed stays.
UPDATE media_edges SET is_active = 0
WHERE ((source_node_id = sqlc.arg(a) AND target_node_id = sqlc.arg(b))
    OR (source_node_id = sqlc.arg(b) AND target_node_id = sqlc.arg(a)))
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');
