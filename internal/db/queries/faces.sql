-- name: ListFaceScanCandidates :many
-- Originals the face worker still has to scan, in node-id order after
-- after_id (keyset). An original is a live image or video that is not on an
-- exports tier and is not the target of an active, accepted PROXY_OF or
-- FINAL_EXPORT edge (proxies inherit their master's people; exports keep the
-- Immich import). A frame set's rendered result (a frame_set_result edge) is
-- a camera original, not an export, so that edge does not count. Rescanned
-- when the file changed (stamp is mtime_unix:size_bytes) or the model
-- changed; a FAILED scan is retried until it has failed 3 times for the same
-- stamp, model and sampling. A video is also rescanned when the scan version
-- and frame sampling it was scanned with (s.sampling, see faces.Sampling)
-- differ from the current one (sampling); a still image never is. Until the
-- rescan replaces them, its faces stay as they are. .lrf is a DJI
-- low-res proxy and is left out.
-- Timelapse and panorama sets are left out whole (first frame and frames,
-- any active FRAME_OF edge that is not REJECTED): hundreds of near-identical
-- stills would fill People with duplicate faces.
SELECT n.id, n.node_uuid, n.file_path, n.file_ext,
       CAST(CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT) AS TEXT) AS stamp,
       CAST(CASE WHEN s.state = 'FAILED' AND s.model = sqlc.arg('model')
                      AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
                      AND NOT COALESCE((lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
                           AND s.sampling <> sqlc.arg('sampling')), 0)
                 THEN s.attempts ELSE 0 END AS INTEGER) AS attempts
FROM media_nodes n
JOIN storage_locations l ON l.id = n.storage_location_id
LEFT JOIN face_scan_state s ON s.node_id = n.id
WHERE n.id > sqlc.arg('after_id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND l.tier <> 'TIER2_EXPORTS'
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
        AND e.resolver <> 'frame_set_result')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (s.node_id IS NULL
       OR s.model <> sqlc.arg('model')
       OR s.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
           AND s.sampling <> sqlc.arg('sampling'))
       OR (s.state = 'FAILED' AND s.attempts < 3))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: CountFaceScanBacklog :one
-- How many originals ListFaceScanCandidates would still return (status):
-- unscanned, changed, retryable, and videos waiting for a rescan because
-- their recorded scan version or sampling differs from the current one.
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations l ON l.id = n.storage_location_id
LEFT JOIN face_scan_state s ON s.node_id = n.id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND l.tier <> 'TIER2_EXPORTS'
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
        AND e.resolver <> 'frame_set_result')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (s.node_id IS NULL
       OR s.model <> sqlc.arg('model')
       OR s.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
           AND s.sampling <> sqlc.arg('sampling'))
       OR (s.state = 'FAILED' AND s.attempts < 3));

-- name: UpsertFaceScanState :exec
INSERT INTO face_scan_state (node_id, state, reason, attempts, model, stamp, sampling, frames, sample_step_ms, scanned_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    state = excluded.state, reason = excluded.reason, attempts = excluded.attempts,
    model = excluded.model, stamp = excluded.stamp, sampling = excluded.sampling,
    frames = excluded.frames,
    -- A FAILED or SKIPPED pass keeps the faces and frame rows of the last
    -- completed scan, so it keeps that scan's step too.
    sample_step_ms = CASE WHEN excluded.state = 'DONE' THEN excluded.sample_step_ms ELSE face_scan_state.sample_step_ms END,
    scanned_at = unixepoch();

-- name: CountFaceScanStates :many
SELECT state, COUNT(*) AS count FROM face_scan_state GROUP BY state ORDER BY state;

-- name: DeleteFaceScanState :execrows
DELETE FROM face_scan_state WHERE node_id = ?1;

-- name: DeleteAllFaceScanStates :execrows
DELETE FROM face_scan_state;

-- name: ListFaceClusters :many
-- Every cluster, id order, for the matcher.
SELECT id, person_name, hidden, embedding_sum, n FROM face_clusters ORDER BY id;

-- name: ListFaceClusterMemberEmbeddings :many
-- The counted members (not NEEDS_REVIEW proposals) of every cluster, for the
-- matcher, in a stable order.
SELECT cluster_id, node_id, assigned_by, embedding FROM face_appearances
WHERE cluster_id IS NOT NULL AND state IN ('ASSIGNED', 'UNNAMED')
ORDER BY cluster_id, id;

-- name: ListFaceClusterMemberEmbeddingsForClusters :many
-- The counted members (not NEEDS_REVIEW proposals) of the listed clusters,
-- for RematchTx so it does not decode unrelated clusters' embeddings.
SELECT cluster_id, embedding FROM face_appearances
WHERE cluster_id IN (SELECT value FROM json_each(CAST(sqlc.arg('cluster_ids') AS TEXT)))
  AND state IN ('ASSIGNED', 'UNNAMED')
ORDER BY cluster_id, id;

-- name: GetFaceCluster :one
SELECT id, person_name, hidden, embedding_sum, n, created_at, updated_at FROM face_clusters WHERE id = ?1;

-- name: GetFaceClusterByName :one
SELECT id, person_name, hidden, embedding_sum, n, created_at, updated_at
FROM face_clusters WHERE person_name = sqlc.arg('name') COLLATE NOCASE;

-- All writes to face_clusters and face_appearances must go through
-- internal/faces/store.go so the worker's clusterGen snapshot invalidation
-- stays accurate.

-- name: InsertFaceCluster :one
INSERT INTO face_clusters (person_name, embedding_sum, n) VALUES (?1, ?2, ?3)
RETURNING id;

-- name: UpdateFaceClusterSum :exec
UPDATE face_clusters SET embedding_sum = ?2, n = ?3, updated_at = unixepoch() WHERE id = ?1;

-- name: SetFaceClusterName :exec
UPDATE face_clusters SET person_name = ?2, updated_at = unixepoch() WHERE id = ?1;

-- name: SetFaceClusterHidden :execrows
UPDATE face_clusters SET hidden = ?2, updated_at = unixepoch() WHERE id = ?1;

-- name: DeleteFaceCluster :execrows
DELETE FROM face_clusters WHERE id = ?1;

-- name: DeleteRejectionsOfEmptyFaceClusters :exec
-- An unnamed cluster with no face left (every member rejected, moved or
-- rescanned away) is noise. Its rejections go first so
-- DeleteEmptyFaceClusters can remove it. Named clusters are never removed
-- automatically: a person's name is only dropped by that person's own
-- action (DeleteFaceClusterIfEmpty, audited) or by forgetting them.
DELETE FROM face_rejections
WHERE cluster_id IN (SELECT c.id FROM face_clusters c
                     WHERE c.n = 0 AND c.person_name IS NULL
                       AND NOT EXISTS (SELECT 1 FROM face_appearances a WHERE a.cluster_id = c.id));

-- name: DeleteEmptyFaceClusters :execrows
DELETE FROM face_clusters
WHERE n = 0 AND person_name IS NULL
  AND NOT EXISTS (SELECT 1 FROM face_appearances a WHERE a.cluster_id = face_clusters.id)
  AND NOT EXISTS (SELECT 1 FROM face_rejections r WHERE r.cluster_id = face_clusters.id);

-- name: DeleteRejectionsOfClusterIfEmpty :exec
DELETE FROM face_rejections
WHERE face_rejections.cluster_id = CAST(sqlc.arg('cluster') AS INTEGER)
  AND (SELECT c.n FROM face_clusters c WHERE c.id = CAST(sqlc.arg('cluster') AS INTEGER)) = 0
  AND NOT EXISTS (SELECT 1 FROM face_appearances a WHERE a.cluster_id = CAST(sqlc.arg('cluster') AS INTEGER));

-- name: DeleteFaceClusterIfEmpty :one
-- A person's own reject or move took the last face of a cluster: remove
-- it (named or not, since an empty cluster can never match again) and
-- return its name for the audit log.
DELETE FROM face_clusters
WHERE face_clusters.id = CAST(sqlc.arg('cluster') AS INTEGER) AND face_clusters.n = 0
  AND NOT EXISTS (SELECT 1 FROM face_appearances a WHERE a.cluster_id = face_clusters.id)
  AND NOT EXISTS (SELECT 1 FROM face_rejections r WHERE r.cluster_id = face_clusters.id)
RETURNING id, person_name;

-- name: DeleteFaceRejection :exec
-- A person put the face back into a cluster they once ruled out.
DELETE FROM face_rejections WHERE appearance_id = ?1 AND cluster_id = ?2;

-- name: DeleteAllFaceClusters :execrows
DELETE FROM face_clusters;

-- name: InsertFaceAppearance :one
INSERT INTO face_appearances (node_id, cluster_id, embedding, best_score, best_frame_ms,
                              x1, y1, x2, y2, first_ms, last_ms, frames,
                              state, assigned_by, similarity, model)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16)
RETURNING id;

-- name: GetFaceAppearance :one
SELECT id, node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2,
       first_ms, last_ms, frames, state, assigned_by, similarity, model, created_at, moved_by_hand
FROM face_appearances WHERE id = ?1;

-- name: ListFaceAppearancesForNode :many
SELECT id, node_id, cluster_id, embedding, state FROM face_appearances WHERE node_id = ?1 ORDER BY id;

-- name: ListFaceAppearanceIDsForCluster :many
SELECT id, embedding, state FROM face_appearances WHERE cluster_id = ?1 ORDER BY id;

-- name: ListUnnamedUnhiddenFaceAppearances :many
SELECT a.id, a.node_id, a.cluster_id, a.embedding
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
JOIN media_nodes n ON n.id = a.node_id
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
WHERE a.state = 'UNNAMED'
  AND c.person_name IS NULL
  AND c.hidden = 0
ORDER BY a.id;

-- name: ListFaceSingles :many
-- The faces that are the only one of a visible, unnamed cluster: what hiding
-- a person may collect. A cluster with a second appearance of any state is
-- left out, and so is a face on an asset the people page does not count
-- (archived, trashed or superseded).
SELECT a.id, a.node_id, a.cluster_id, a.embedding
FROM face_clusters c
JOIN face_appearances a ON a.cluster_id = c.id AND a.state = 'UNNAMED'
JOIN media_nodes m ON m.id = a.node_id
  AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND m.superseded_by IS NULL
WHERE c.person_name IS NULL AND c.hidden = 0 AND c.n = 1
  AND NOT EXISTS (SELECT 1 FROM face_appearances o
                  WHERE o.cluster_id = c.id AND o.id <> a.id)
ORDER BY a.id;

-- name: UpdateFaceAppearanceAssignment :exec
UPDATE face_appearances SET cluster_id = ?2, state = ?3, assigned_by = ?4, similarity = ?5 WHERE id = ?1;

-- name: AssignUnnamedAppearancesInCluster :exec
-- A person named an unnamed cluster: its members become that person's.
UPDATE face_appearances SET state = 'ASSIGNED', assigned_by = 'user'
WHERE cluster_id = ?1 AND state = 'UNNAMED';

-- name: MoveFaceAppearancesToCluster :exec
-- Merging cluster from into into. Counted members (ASSIGNED, UNNAMED) take
-- into's state; proposals (NEEDS_REVIEW) follow along as proposals.
UPDATE face_appearances
SET cluster_id = CAST(sqlc.arg('into_id') AS INTEGER),
    state = CASE WHEN state = 'NEEDS_REVIEW' THEN 'NEEDS_REVIEW'
                 WHEN CAST(sqlc.arg('into_named') AS INTEGER) = 1 THEN 'ASSIGNED' ELSE 'UNNAMED' END,
    assigned_by = CASE WHEN state = 'NEEDS_REVIEW' THEN NULL
                       WHEN CAST(sqlc.arg('into_named') AS INTEGER) = 1 THEN coalesce(assigned_by, 'user') ELSE NULL END
WHERE cluster_id = CAST(sqlc.arg('from_id') AS INTEGER);

-- name: InsertFaceAppearanceFrame :exec
INSERT INTO face_appearance_frames (appearance_id, frame_ms, x1, y1, x2, y2, score)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
ON CONFLICT (appearance_id, frame_ms) DO NOTHING;

-- name: UpdateFaceAppearanceSpan :exec
-- A kept face absorbing a fresh track: its time span, best frame and box
-- follow the new scan.
UPDATE face_appearances SET first_ms = ?2, last_ms = ?3, frames = ?4,
    best_frame_ms = ?5, best_score = ?6, x1 = ?7, y1 = ?8, x2 = ?9, y2 = ?10
WHERE id = ?1;

-- name: DeleteFaceAppearanceFrames :exec
DELETE FROM face_appearance_frames WHERE appearance_id = ?1;

-- name: DeleteFaceAppearanceFramesForCluster :exec
DELETE FROM face_appearance_frames
WHERE appearance_id IN (SELECT id FROM face_appearances WHERE cluster_id = ?1);

-- name: DeleteAllFaceAppearanceFrames :exec
DELETE FROM face_appearance_frames;

-- name: ListFaceAppearanceFrameMs :many
-- The sampled times (ms, ascending) of the listed appearances; appearance_ids
-- is a JSON array.
SELECT appearance_id, frame_ms FROM face_appearance_frames
WHERE appearance_id IN (SELECT value FROM json_each(CAST(sqlc.arg('appearance_ids') AS TEXT)))
ORDER BY appearance_id, frame_ms;

-- name: ListFaceAppearanceFrameBoxes :many
-- The box (fractions of the displayed frame) and score at each sampled time of
-- the listed appearances; appearance_ids is a JSON array.
SELECT appearance_id, frame_ms, x1, y1, x2, y2, score FROM face_appearance_frames
WHERE appearance_id IN (SELECT value FROM json_each(CAST(sqlc.arg('appearance_ids') AS TEXT)))
ORDER BY appearance_id, frame_ms;

-- name: ListFaceAppearanceTimesForNodes :many
-- The sampled times of every counted face (ASSIGNED, UNNAMED) on the listed
-- nodes, one row per time; a face without frame rows is seen at its best
-- frame only. Backs the one-person-per-frame rule; node_ids is a JSON array.
-- The + keeps SQLite on the node_id index: the state index would read every
-- counted face of the library.
SELECT a.id, a.node_id, a.cluster_id, a.state, a.assigned_by, a.similarity,
       CAST(coalesce(f.frame_ms, a.best_frame_ms) AS INTEGER) AS frame_ms
FROM face_appearances a
LEFT JOIN face_appearance_frames f ON f.appearance_id = a.id
WHERE a.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
  AND +a.state IN ('ASSIGNED', 'UNNAMED')
ORDER BY a.id, f.frame_ms;

-- name: ListFaceRepeatedAssignments :many
-- Node and named, visible person with more than one assigned face there: the
-- only places two of that person's faces can share a frame.
SELECT a.node_id, a.cluster_id
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
WHERE a.state = 'ASSIGNED' AND c.person_name IS NOT NULL AND c.hidden = 0
GROUP BY a.node_id, a.cluster_id
HAVING COUNT(*) > 1
ORDER BY a.node_id, a.cluster_id;

-- name: ListFaceSampleSteps :many
-- The spacing (ms) between sampled frames of the scan that stored each node's
-- faces; node_ids is a JSON array.
SELECT node_id, sample_step_ms FROM face_scan_state
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)));

-- name: DeleteFaceAppearance :exec
DELETE FROM face_appearances WHERE id = ?1;

-- name: DeleteFaceAppearancesForCluster :many
DELETE FROM face_appearances WHERE cluster_id = ?1 RETURNING id;

-- name: DeleteAllFaceAppearances :many
DELETE FROM face_appearances RETURNING id;

-- name: InsertFaceRejection :exec
INSERT INTO face_rejections (appearance_id, cluster_id) VALUES (?1, ?2)
ON CONFLICT (appearance_id, cluster_id) DO NOTHING;

-- name: ListFaceRejectionsForAppearance :many
SELECT cluster_id FROM face_rejections WHERE appearance_id = ?1;

-- name: ListFaceAppearancesRejectingCluster :many
-- The faces a person said are not this cluster.
SELECT appearance_id FROM face_rejections WHERE cluster_id = ?1 ORDER BY appearance_id;

-- name: DeleteFaceRejectionsForAppearance :exec
DELETE FROM face_rejections WHERE appearance_id = ?1;

-- name: DeleteFaceRejectionsForCluster :exec
DELETE FROM face_rejections WHERE cluster_id = ?1;

-- name: DeleteFaceRejectionsForClusterMembers :exec
DELETE FROM face_rejections
WHERE appearance_id IN (SELECT fa.id FROM face_appearances fa WHERE fa.cluster_id = sqlc.arg('cluster_id'));

-- name: DeleteAllFaceRejections :exec
DELETE FROM face_rejections;

-- name: DeleteStaleFacePeople :execrows
-- node_people rows from faces that no assigned appearance of a named,
-- visible cluster explains any more (renamed, hidden, forgotten, rejected).
DELETE FROM node_people
WHERE source = 'faces' AND NOT EXISTS (
    SELECT 1 FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
    WHERE a.node_id = node_people.node_id AND a.state = 'ASSIGNED'
      AND c.hidden = 0 AND c.person_name = node_people.person_name);

-- name: InsertMissingFacePeople :execrows
-- One faces row per node and named, visible person among its assigned
-- appearances. A name a person removed from the node (node_people_hidden)
-- is never re-added; a name the node already has from another source
-- (immich, user, lineage) is left as it is.
INSERT INTO node_people (node_id, person_name, source)
SELECT DISTINCT a.node_id, c.person_name, 'faces'
FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
WHERE a.state = 'ASSIGNED' AND c.hidden = 0 AND c.person_name IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                  WHERE h.node_id = a.node_id AND h.person_name = c.person_name)
ON CONFLICT (node_id, person_name) DO NOTHING;

-- name: DeleteStaleFacesProxyPeople :execrows
-- faces_proxy rows whose master edge (or camera pair) or master faces row
-- is gone.
DELETE FROM node_people
WHERE source = 'faces_proxy' AND NOT EXISTS (
    SELECT 1 FROM v_face_inheritance i
    JOIN node_people m ON m.node_id = i.master_id AND m.source = 'faces'
                      AND m.person_name = node_people.person_name
    WHERE i.master_id = node_people.source_node_id
      AND i.node_id = node_people.node_id);

-- name: InsertMissingFacesProxyPeople :execrows
-- A proxy shows the same picture as its master, and a paired RAW as its
-- JPEG (v_face_inheritance): copy the master's faces people to each (lowest
-- master id wins when there are several).
INSERT INTO node_people (node_id, person_name, source, source_node_id)
SELECT i.node_id, m.person_name, 'faces_proxy', min(i.master_id)
FROM v_face_inheritance i
JOIN node_people m ON m.node_id = i.master_id AND m.source = 'faces'
WHERE NOT EXISTS (SELECT 1 FROM node_people_hidden h
                  WHERE h.node_id = i.node_id AND h.person_name = m.person_name)
GROUP BY i.node_id, m.person_name
ON CONFLICT (node_id, person_name) DO NOTHING;

-- name: DeleteAllFacePeople :execrows
DELETE FROM node_people WHERE source IN ('faces', 'faces_proxy');

-- name: ListFaceClusterSummaries :many
-- The people page: named clusters first (by name), then unnamed by size.
-- include_hidden = 1 ignores hidden and lists hidden people after all the
-- visible ones. CountFaceClusters repeats the WHERE clause.
-- count is members (ASSIGNED or UNNAMED); review counts open proposals.
-- cover is the member with the best detection score. All three count live
-- assets only (not archived, trashed or superseded), like the review queue;
-- the matcher's embedding_sum still includes every member.
SELECT c.id, c.person_name, c.hidden,
       CAST((SELECT COUNT(*) FROM face_appearances a
             JOIN media_nodes ln ON ln.id = a.node_id
             AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
             WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')) AS INTEGER) AS count,
       CAST((SELECT COUNT(*) FROM face_appearances a
             JOIN media_nodes ln ON ln.id = a.node_id
             AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
             WHERE a.cluster_id = c.id AND a.state = 'NEEDS_REVIEW') AS INTEGER) AS review,
       CAST(coalesce((SELECT a.id FROM face_appearances a
                      JOIN media_nodes ln ON ln.id = a.node_id
                      AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
                      WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')
                      ORDER BY a.best_score DESC, a.id LIMIT 1), 0) AS INTEGER) AS cover_id
FROM face_clusters c
WHERE (CAST(sqlc.arg('include_hidden') AS INTEGER) = 1 OR c.hidden = sqlc.arg('hidden'))
  AND (CAST(sqlc.arg('named') AS INTEGER) = -1
       OR (CAST(sqlc.arg('named') AS INTEGER) = 1) = (c.person_name IS NOT NULL))
  -- min_count hides one-off unnamed strangers; a named person is always
  -- listed, even with no live face left, so they can be seen and forgotten.
  AND (c.person_name IS NOT NULL
       OR (SELECT COUNT(*) FROM face_appearances a
           JOIN media_nodes ln ON ln.id = a.node_id
            AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
           WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')) >= CAST(sqlc.arg('min_count') AS INTEGER))
  -- hide_small leaves out an unnamed person whose only live face is lower
  -- than small_height (a fraction of the frame height).
  AND NOT (CAST(sqlc.arg('hide_small') AS INTEGER) = 1 AND c.person_name IS NULL
           AND (SELECT COUNT(*) = 1 AND MAX(a.y2 - a.y1) < CAST(sqlc.arg('small_height') AS REAL)
                FROM face_appearances a
                JOIN media_nodes ln ON ln.id = a.node_id
                 AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
                WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')))
ORDER BY c.hidden, (c.person_name IS NULL), c.person_name COLLATE NOCASE, count DESC, c.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountFaceClusters :one
-- How many people ListFaceClusterSummaries lists over all its pages. The
-- conditions must stay the same as there.
SELECT COUNT(*) FROM face_clusters c
WHERE (CAST(sqlc.arg('include_hidden') AS INTEGER) = 1 OR c.hidden = sqlc.arg('hidden'))
  AND (CAST(sqlc.arg('named') AS INTEGER) = -1
       OR (CAST(sqlc.arg('named') AS INTEGER) = 1) = (c.person_name IS NOT NULL))
  AND (c.person_name IS NOT NULL
       OR (SELECT COUNT(*) FROM face_appearances a
           JOIN media_nodes ln ON ln.id = a.node_id
            AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
           WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')) >= CAST(sqlc.arg('min_count') AS INTEGER))
  -- hide_small leaves out an unnamed person whose only live face is lower
  -- than small_height (a fraction of the frame height).
  AND NOT (CAST(sqlc.arg('hide_small') AS INTEGER) = 1 AND c.person_name IS NULL
           AND (SELECT COUNT(*) = 1 AND MAX(a.y2 - a.y1) < CAST(sqlc.arg('small_height') AS REAL)
                FROM face_appearances a
                JOIN media_nodes ln ON ln.id = a.node_id
                 AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
                WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')));

-- name: CountSmallSeenOnceFaceClusters :one
-- Unnamed clusters whose only live face is lower than small_height: the
-- ones hide_small leaves out of ListFaceClusterSummaries.
SELECT COUNT(*) FROM face_clusters c
WHERE (CAST(sqlc.arg('include_hidden') AS INTEGER) = 1 OR c.hidden = sqlc.arg('hidden'))
  AND c.person_name IS NULL
  AND (SELECT COUNT(*) = 1 AND MAX(a.y2 - a.y1) < CAST(sqlc.arg('small_height') AS REAL)
       FROM face_appearances a
       JOIN media_nodes ln ON ln.id = a.node_id
        AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
       WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED'));

-- name: CountUnnamedFaceClustersBelowMin :one
-- Unnamed clusters ListFaceClusterSummaries leaves out for having fewer
-- than min_count live members (but at least one), so the people page can
-- say how many people it is not showing. Counted like that page's count.
SELECT COUNT(*) FROM face_clusters c
WHERE (CAST(sqlc.arg('include_hidden') AS INTEGER) = 1 OR c.hidden = sqlc.arg('hidden'))
  AND c.person_name IS NULL
  AND (SELECT COUNT(*) FROM face_appearances a
       JOIN media_nodes ln ON ln.id = a.node_id
        AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
       WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED'))
      BETWEEN 1 AND CAST(sqlc.arg('min_count') AS INTEGER) - 1;

-- name: ListFaceClusterAppearances :many
SELECT a.id, a.node_id, n.node_uuid, n.file_name, a.best_frame_ms, a.first_ms, a.last_ms,
       a.frames, a.state, a.assigned_by, a.similarity
FROM face_appearances a JOIN media_nodes n ON n.id = a.node_id
WHERE a.cluster_id = ?1
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
ORDER BY a.state <> 'NEEDS_REVIEW',
         CASE WHEN a.state = 'NEEDS_REVIEW' THEN a.similarity ELSE a.best_score END DESC,
         a.id
LIMIT ?2 OFFSET ?3;

-- name: ListNodeFaceAppearances :many
SELECT a.id, a.cluster_id, c.person_name, CAST(coalesce(c.hidden, 0) AS INTEGER) AS hidden,
       a.best_frame_ms, a.first_ms, a.last_ms, a.frames, a.state, a.assigned_by, a.similarity,
       a.x1, a.y1, a.x2, a.y2
FROM face_appearances a LEFT JOIN face_clusters c ON c.id = a.cluster_id
WHERE a.node_id = ?1
ORDER BY a.first_ms, a.id;

-- name: ListFaceReviewQueue :many
-- Open proposals, highest similarity first, for live nodes only.
SELECT a.id, a.node_id, n.node_uuid, n.file_name, a.cluster_id, c.person_name,
       a.similarity, a.best_frame_ms, c.hidden
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
JOIN media_nodes n ON n.id = a.node_id
WHERE a.state = 'NEEDS_REVIEW'
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
ORDER BY a.similarity DESC, a.id
LIMIT ?1 OFFSET ?2;

-- name: CountFaceReviewQueue :one
SELECT COUNT(*) FROM face_appearances a JOIN media_nodes n ON n.id = a.node_id
WHERE a.state = 'NEEDS_REVIEW'
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL;

-- name: CountFaceAppearancesOtherModel :one
-- Face data made with a different model: embeddings of two models cannot
-- be compared, so the worker refuses to scan until it is wiped.
SELECT COUNT(*) FROM face_appearances WHERE model <> sqlc.arg('model');

-- name: GetFaceClusterSummary :one
SELECT c.id, c.person_name, c.hidden,
       CAST((SELECT COUNT(*) FROM face_appearances a
             JOIN media_nodes ln ON ln.id = a.node_id
             AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
             WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')) AS INTEGER) AS count,
       CAST((SELECT COUNT(*) FROM face_appearances a
             JOIN media_nodes ln ON ln.id = a.node_id
             AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
             WHERE a.cluster_id = c.id AND a.state = 'NEEDS_REVIEW') AS INTEGER) AS review,
       CAST(coalesce((SELECT a.id FROM face_appearances a
                      JOIN media_nodes ln ON ln.id = a.node_id
                      AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
                      WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')
                      ORDER BY a.best_score DESC, a.id LIMIT 1), 0) AS INTEGER) AS cover_id
FROM face_clusters c WHERE c.id = ?1;

-- name: ListFaceProposalsForCluster :many
SELECT id FROM face_appearances WHERE cluster_id = ?1 AND state = 'NEEDS_REVIEW' ORDER BY id;

-- name: DeleteStaleFacePeopleForNode :execrows
-- DeleteStaleFacePeople scoped to one node (the worker, per committed scan).
DELETE FROM node_people
WHERE node_people.node_id = sqlc.arg('node_id') AND node_people.source = 'faces' AND NOT EXISTS (
    SELECT 1 FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
    WHERE a.node_id = node_people.node_id AND a.state = 'ASSIGNED'
      AND c.hidden = 0 AND c.person_name = node_people.person_name);

-- name: InsertMissingFacePeopleForNode :execrows
INSERT INTO node_people (node_id, person_name, source)
SELECT DISTINCT a.node_id, c.person_name, 'faces'
FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
WHERE a.node_id = sqlc.arg('node_id') AND a.state = 'ASSIGNED' AND c.hidden = 0
  AND c.person_name IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                  WHERE h.node_id = a.node_id AND h.person_name = c.person_name)
ON CONFLICT (node_id, person_name) DO NOTHING;

-- name: DeleteStaleFacesProxyPeopleForMaster :execrows
DELETE FROM node_people
WHERE node_people.source = 'faces_proxy' AND node_people.source_node_id = sqlc.arg('master_id') AND NOT EXISTS (
    SELECT 1 FROM v_face_inheritance i
    JOIN node_people m ON m.node_id = i.master_id AND m.source = 'faces'
                      AND m.person_name = node_people.person_name
    WHERE i.master_id = node_people.source_node_id
      AND i.node_id = node_people.node_id);

-- name: InsertMissingFacesProxyPeopleForMaster :execrows
INSERT INTO node_people (node_id, person_name, source, source_node_id)
SELECT i.node_id, m.person_name, 'faces_proxy', min(i.master_id)
FROM v_face_inheritance i
JOIN node_people m ON m.node_id = i.master_id AND m.source = 'faces'
WHERE i.master_id = sqlc.arg('master_id')
  AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                  WHERE h.node_id = i.node_id AND h.person_name = m.person_name)
GROUP BY i.node_id, m.person_name
ON CONFLICT (node_id, person_name) DO NOTHING;

-- name: ListFaceRejectionsForNode :many
-- The "not this person" decisions on a node's current faces, carried over
-- to the matching new faces when the node is rescanned.
SELECT r.appearance_id, r.cluster_id
FROM face_rejections r JOIN face_appearances a ON a.id = r.appearance_id
WHERE a.node_id = ?1
ORDER BY r.appearance_id, r.cluster_id;

-- name: GetFaceNameSuggestionTarget :one
SELECT cluster_id FROM v_face_name_suggestion_targets WHERE appearance_id = ?1 AND node_id = ?2;

-- name: InsertFaceNameSuggestion :exec
INSERT INTO face_name_suggestions (appearance_id, cluster_id, name, rationale, source_user_id, source_pat_id)
VALUES (?1, ?2, ?3, ?4, ?5, ?6)
ON CONFLICT (appearance_id, cluster_id, name) DO NOTHING;

-- name: ListPendingFaceNameSuggestions :many
SELECT s.id, s.appearance_id, t.node_id, t.file_name, s.name, s.rationale
FROM face_name_suggestions s
JOIN v_face_name_suggestion_targets t ON t.appearance_id = s.appearance_id AND t.cluster_id = s.cluster_id
WHERE s.state = 'NEEDS_REVIEW'
ORDER BY s.id DESC
LIMIT ?1 OFFSET ?2;

-- name: GetPendingFaceNameSuggestion :one
SELECT s.*
FROM face_name_suggestions s
JOIN v_face_name_suggestion_targets t ON t.appearance_id = s.appearance_id AND t.cluster_id = s.cluster_id
WHERE s.id = ?1 AND s.state = 'NEEDS_REVIEW';

-- name: ReviewFaceNameSuggestion :exec
UPDATE face_name_suggestions SET state = ?2 WHERE id = ?1;

-- name: DeleteFaceNameSuggestionsForAppearance :exec
DELETE FROM face_name_suggestions WHERE appearance_id = ?1;

-- name: DeleteFaceNameSuggestionsForClusterMembers :exec
DELETE FROM face_name_suggestions
WHERE appearance_id IN (SELECT a.id FROM face_appearances a WHERE a.cluster_id = sqlc.arg('cluster_id'));

-- name: DeleteAllFaceNameSuggestions :exec
DELETE FROM face_name_suggestions;

-- name: ListNodeFaceAppearanceIDs :many
-- Match ListNodeFaceAppearances order for the public zero-based index.
SELECT id FROM face_appearances WHERE node_id = ?1 ORDER BY first_ms, id;

-- name: ListFaceFrameSetLeftovers :many
-- Set members (same test as ListFaceScanCandidates leaves out) that still
-- have something an earlier scan made: its scan state, or a face no person
-- decided on. A node left with only kept faces is not listed again.
SELECT n.id FROM media_nodes n
WHERE n.id > sqlc.arg('after_id')
  AND (EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
       OR EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF'))
  AND (EXISTS (SELECT 1 FROM face_scan_state s WHERE s.node_id = n.id)
       OR EXISTS (SELECT 1 FROM face_appearances a
                  WHERE a.node_id = n.id AND a.assigned_by IS NOT 'user'
                    AND NOT EXISTS (SELECT 1 FROM face_rejections r WHERE r.appearance_id = a.id)))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: ListFaceAppearanceOwnershipForNode :many
SELECT id, cluster_id, embedding, state, assigned_by, moved_by_hand FROM face_appearances
WHERE node_id = ?1 ORDER BY id;

-- name: HasFrameSetHistory :one
-- Whether the node was ever in a frame set: any FRAME_OF edge in any state,
-- retired and rejected ones included (edges are never deleted), or was ever
-- the RAW of a camera pair. A rescan of such a node keeps the faces a person
-- decided on.
SELECT CAST(EXISTS (
    SELECT 1 FROM media_edges f
    WHERE f.relationship_type = 'FRAME_OF'
      AND (f.source_node_id = sqlc.arg('node_id') OR f.target_node_id = sqlc.arg('node_id'))
) OR EXISTS (
    SELECT 1 FROM media_edges f
    WHERE f.relationship_type = 'CAMERA_PAIR' AND f.source_node_id = sqlc.arg('node_id')
) AS INTEGER) AS has_history;

-- name: ListPersonAppearancesForNodes :many
-- The visible (named, not hidden, assigned) appearances of one person on the
-- given nodes; node_ids is a JSON array. Backs the personMatch field of the
-- asset list. Best-scoring appearance first within a node.
SELECT a.id, a.node_id, a.best_frame_ms, a.first_ms, a.last_ms, a.frames
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
WHERE c.person_name = sqlc.arg('person_name') AND c.hidden = 0
  AND a.state = 'ASSIGNED'
  AND a.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY a.node_id, a.best_score DESC, a.id;

-- name: ListFaceClipPersonAppearances :many
-- The assigned and proposed faces of named, visible people on the listed
-- nodes, for the clip rule; node_ids is a JSON array. The + keeps SQLite on
-- the node_id index (see ListFaceAppearanceTimesForNodes).
SELECT a.id, a.node_id, a.cluster_id, a.state, a.embedding
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
WHERE a.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
  AND +a.state IN ('ASSIGNED', 'NEEDS_REVIEW')
  AND c.person_name IS NOT NULL AND c.hidden = 0
ORDER BY a.id;

-- name: ListFaceAppearanceFrameTimesForNodes :many
-- The stored sampled times of every face on the listed nodes; node_ids is a
-- JSON array. A face without frame rows is not listed.
SELECT f.appearance_id, f.frame_ms
FROM face_appearances a
JOIN face_appearance_frames f ON f.appearance_id = a.id
WHERE a.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY f.appearance_id, f.frame_ms;

-- name: ListFaceRejectionsForNodes :many
-- The "not this person" decisions on the faces of the listed nodes; node_ids
-- is a JSON array.
SELECT r.appearance_id, r.cluster_id
FROM face_rejections r JOIN face_appearances a ON a.id = r.appearance_id
WHERE a.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)));

-- name: ListFaceClusterNodeSpans :many
-- The lowest and highest node id with a face of each listed cluster, to tell
-- whether all its faces are on one asset; cluster_ids is a JSON array.
SELECT cluster_id,
       CAST(MIN(node_id) AS INTEGER) AS first_node,
       CAST(MAX(node_id) AS INTEGER) AS last_node
FROM face_appearances
WHERE cluster_id IN (SELECT value FROM json_each(CAST(sqlc.arg('cluster_ids') AS TEXT)))
GROUP BY cluster_id;

-- name: ListExistingFaceAppearanceIDs :many
-- Returns the subset of appearance ids (JSON array) that still exist in
-- face_appearances, for bulk orphan crop cleanup in sweepCrops.
SELECT id FROM face_appearances
WHERE id IN (SELECT value FROM json_each(CAST(sqlc.arg('ids') AS TEXT)));
