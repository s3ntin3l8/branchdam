-- The "probably the same person" list (internal/faces/sameperson.go) and its
-- dismissals.

-- name: ListFaceSamePersonCandidates :many
-- Unnamed clusters with at least two counted faces on live assets, counted
-- like ListFaceClusterSummaries.
SELECT c.id, c.hidden, c.embedding_sum FROM face_clusters c
WHERE c.person_name IS NULL
  AND (SELECT COUNT(*) FROM face_appearances a
       JOIN media_nodes ln ON ln.id = a.node_id
        AND ln.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND ln.superseded_by IS NULL
       WHERE a.cluster_id = c.id AND a.state IN ('ASSIGNED', 'UNNAMED')) >= 2
ORDER BY c.id;

-- name: ListFaceClustersSharingFrame :many
-- Of the given pairs (a JSON array of [a, b] cluster ids), the positions of
-- those whose clusters have a face in the same frame of one asset. A best
-- frame counts too: a still scanned before frames were recorded has no
-- face_appearance_frames rows.
SELECT CAST(p.key AS INTEGER) AS pair_index
FROM json_each(CAST(sqlc.arg('pairs') AS TEXT)) p
WHERE EXISTS (
    SELECT 1 FROM face_appearances a
    JOIN face_appearances b ON b.node_id = a.node_id
     AND b.cluster_id = CAST(json_extract(p.value, '$[1]') AS INTEGER)
    WHERE a.cluster_id = CAST(json_extract(p.value, '$[0]') AS INTEGER)
      AND (a.best_frame_ms = b.best_frame_ms
           OR EXISTS (SELECT 1 FROM face_appearance_frames af
                      WHERE af.appearance_id = a.id AND af.frame_ms = b.best_frame_ms)
           OR EXISTS (SELECT 1 FROM face_appearance_frames bf
                      WHERE bf.appearance_id = b.id AND bf.frame_ms = a.best_frame_ms)
           OR EXISTS (SELECT 1 FROM face_appearance_frames af
                      JOIN face_appearance_frames bf ON bf.appearance_id = b.id AND bf.frame_ms = af.frame_ms
                      WHERE af.appearance_id = a.id)));

-- name: ListFaceSamePersonDismissals :many
SELECT cluster_a, cluster_b FROM face_same_person_dismissals;

-- name: ListFaceSamePersonDismissalsForCluster :many
SELECT cluster_a, cluster_b FROM face_same_person_dismissals
WHERE cluster_a = CAST(sqlc.arg('cluster') AS INTEGER) OR cluster_b = CAST(sqlc.arg('cluster') AS INTEGER);

-- name: InsertFaceSamePersonDismissal :exec
INSERT INTO face_same_person_dismissals (cluster_a, cluster_b) VALUES (?1, ?2)
ON CONFLICT (cluster_a, cluster_b) DO NOTHING;

-- name: DeleteFaceSamePersonDismissalsForCluster :exec
DELETE FROM face_same_person_dismissals
WHERE cluster_a = CAST(sqlc.arg('cluster') AS INTEGER) OR cluster_b = CAST(sqlc.arg('cluster') AS INTEGER);

-- name: DeleteOrphanFaceSamePersonDismissals :exec
-- After DeleteEmptyFaceClusters, which does not say which clusters it removed.
DELETE FROM face_same_person_dismissals
WHERE NOT EXISTS (SELECT 1 FROM face_clusters c WHERE c.id = face_same_person_dismissals.cluster_a)
   OR NOT EXISTS (SELECT 1 FROM face_clusters c WHERE c.id = face_same_person_dismissals.cluster_b);

-- name: DeleteAllFaceSamePersonDismissals :exec
DELETE FROM face_same_person_dismissals;
