-- Spoken-word transcription (internal/transcribe, docs/transcription.md):
-- the worker's candidates and bookkeeping, the transcript rows, and the
-- full-text index over the spoken words. ASCII only.

-- name: ListTranscribeScanCandidates :many
-- Nodes the transcription worker still has to transcribe, in node-id order
-- after after_id (keyset): live video and standalone audio on any tier
-- (masters and exports alike) that are not the target of an active,
-- accepted PROXY_OF edge (a proxy is transcribed through its master). The
-- extension set is a JSON array from mediatype.TranscribableExtensions, so
-- the registry stays the single source of truth.
-- Rescanned when the file changed (stamp is mtime_unix:size_bytes), the
-- model changed, or a clip skipped for the duration cap became eligible
-- after that cap was raised; a DONE transcript that never asked for word
-- timestamps is rescanned once when words is 1 (the rescan records
-- words_requested = 1, so it cannot repeat). A DONE transcript below the
-- current filter version is also rescanned once. When allowed_langs is
-- non-empty (and the hint is auto), a DONE transcript whose stored language
-- is non-empty and outside that list is rescanned once. A FAILED scan is
-- retried until it has failed max_attempts times for the same stamp and model.
SELECT n.id, n.file_path, n.file_ext,
       CAST(CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT) AS TEXT) AS stamp,
       CAST(CASE WHEN t.state = 'FAILED' AND t.model = sqlc.arg('model')
                      AND t.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
                 THEN t.attempts ELSE 0 END AS INTEGER) AS attempts
FROM media_nodes n
LEFT JOIN transcripts t ON t.node_id = n.id
WHERE n.id > sqlc.arg('after_id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND (t.node_id IS NULL
       OR t.model <> sqlc.arg('model')
       OR t.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (t.state = 'FAILED' AND t.attempts < sqlc.arg('max_attempts'))
       OR (t.state = 'SKIPPED' AND t.max_duration_min > 0
           AND t.max_duration_min < sqlc.arg('max_duration'))
       OR (CAST(sqlc.arg('words') AS INTEGER) = 1 AND t.state = 'DONE'
           AND t.words_requested = 0)
       OR (t.state = 'DONE' AND t.filter_version < sqlc.arg('filter_version'))
       OR (t.state = 'DONE'
           AND trim(t.language) <> ''
           AND CAST(sqlc.arg('allowed_langs') AS TEXT) <> ''
           AND CAST(sqlc.arg('allowed_langs') AS TEXT) <> '[]'
           AND lower(trim(t.language)) NOT IN (
               SELECT value FROM json_each(CAST(sqlc.arg('allowed_langs') AS TEXT)))))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: CountTranscribeScanBacklog :one
-- How many nodes ListTranscribeScanCandidates would still return (status).
SELECT COUNT(*)
FROM media_nodes n
LEFT JOIN transcripts t ON t.node_id = n.id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND (t.node_id IS NULL
       OR t.model <> sqlc.arg('model')
       OR t.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (t.state = 'FAILED' AND t.attempts < sqlc.arg('max_attempts'))
       OR (t.state = 'SKIPPED' AND t.max_duration_min > 0
           AND t.max_duration_min < sqlc.arg('max_duration'))
       OR (CAST(sqlc.arg('words') AS INTEGER) = 1 AND t.state = 'DONE'
           AND t.words_requested = 0)
       OR (t.state = 'DONE' AND t.filter_version < sqlc.arg('filter_version'))
       OR (t.state = 'DONE'
           AND trim(t.language) <> ''
           AND CAST(sqlc.arg('allowed_langs') AS TEXT) <> ''
           AND CAST(sqlc.arg('allowed_langs') AS TEXT) <> '[]'
           AND lower(trim(t.language)) NOT IN (
               SELECT value FROM json_each(CAST(sqlc.arg('allowed_langs') AS TEXT)))));

-- name: UpsertTranscript :exec
INSERT INTO transcripts (node_id, language, model, stamp, state, error, attempts, max_duration_min,
                         words_requested, words_returned, filter_version, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    language = excluded.language, model = excluded.model, stamp = excluded.stamp,
    state = excluded.state, error = excluded.error, attempts = excluded.attempts,
    max_duration_min = excluded.max_duration_min,
    words_requested = excluded.words_requested, words_returned = excluded.words_returned,
    filter_version = excluded.filter_version, updated_at = unixepoch();

-- name: GetTranscript :one
SELECT node_id, language, model, stamp, state, error, attempts, max_duration_min, updated_at,
       words_requested, words_returned, filter_version
FROM transcripts WHERE node_id = ?1;

-- name: ListTranscriptStates :many
-- Scan outcomes for one model (status: transcribed and failed counts).
SELECT state, COUNT(*) AS count FROM transcripts
WHERE model = sqlc.arg('model') GROUP BY state ORDER BY state;

-- name: ListTranscriptsForTest :many
-- Every transcript row (tests and diagnostics).
SELECT node_id, language, model, stamp, state, error, attempts, max_duration_min, updated_at,
       words_requested, words_returned, filter_version
FROM transcripts ORDER BY node_id;

-- name: DeleteTranscriptSegments :exec
DELETE FROM transcript_segments WHERE node_id = ?1;

-- name: InsertTranscriptSegment :exec
INSERT INTO transcript_segments (node_id, start_ms, end_ms, text)
VALUES (?1, ?2, ?3, ?4);

-- name: ListTranscriptSegments :many
SELECT node_id, start_ms, end_ms, text FROM transcript_segments
WHERE node_id = ?1 ORDER BY start_ms, id;

-- name: DeleteTranscriptWords :exec
DELETE FROM transcript_words WHERE node_id = ?1;

-- name: InsertTranscriptWord :exec
INSERT INTO transcript_words (node_id, start_ms, end_ms, word)
VALUES (?1, ?2, ?3, ?4);

-- name: ListTranscriptWords :many
SELECT node_id, start_ms, end_ms, word FROM transcript_words
WHERE node_id = ?1 ORDER BY start_ms, id;

-- name: ListTranscriptSegmentsForNodes :many
-- Segments of the given nodes, for annotating one asset-list page.
SELECT node_id, start_ms, end_ms, text FROM transcript_segments
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, start_ms, id;

-- name: DeleteTranscriptFTS :exec
-- A skipped scan replaces an earlier transcript without an index row.
DELETE FROM transcript_fts WHERE transcript_fts.rowid = CAST(sqlc.arg('node_id') AS INTEGER);

-- name: ListTranscriptFTSHits :many
-- Nodes whose spoken words match an FTS query (the asset list's q=), with
-- the FTS5 rank. One FTS row per node (rowid = media_nodes.id), so a node
-- appears at most once and terms may match in different segments of the
-- same transcript; the transcripts triggers rebuild that row once per
-- transcript write. A proxy is not listed: the handler maps a hit to its
-- proxies, like CLIP search does.
SELECT CAST(transcript_fts.rowid AS INTEGER) AS node_id,
       CAST(rank AS REAL) AS score
FROM transcript_fts
WHERE transcript_fts MATCH CAST(sqlc.arg('fts_query') AS TEXT);

-- name: GetProxyMasterNodeID :one
-- The master of a proxy: the source of its active, accepted PROXY_OF edge.
-- The transcript route and list hits read it when the proxy itself has no
-- transcript, the same way CLIP scores a proxy as its master.
SELECT e.source_node_id
FROM media_edges e
WHERE e.target_node_id = sqlc.arg('proxy_id')
  AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type = 'PROXY_OF'
ORDER BY e.source_node_id
LIMIT 1;

-- name: GetAudioCompanionNodeID :one
-- The first audio companion of a video on an active, accepted edge.
-- companion_edges (00086) supplies the video-parent rule. Not companion_nodes:
-- only accepted edges count here.
SELECT e.target_node_id
FROM media_edges e
JOIN companion_edges comp ON comp.edge_id = e.id
JOIN media_nodes n ON n.id = e.target_node_id
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type = 'DERIVED_FROM'
  AND lower(ltrim(n.file_ext, '.')) = 'aac'
  AND e.source_node_id = sqlc.arg('video_id')
ORDER BY e.target_node_id
LIMIT 1;

-- name: ListAudioCompanionVideos :many
-- (audio, video) pairs on active, accepted companion edges for transcript search.
-- Accepted edges only, and the companion_edges view, like
-- GetAudioCompanionNodeID.
SELECT e.target_node_id AS audio_id, e.source_node_id AS video_id
FROM media_edges e
JOIN companion_edges comp ON comp.edge_id = e.id
JOIN media_nodes n ON n.id = e.target_node_id
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type = 'DERIVED_FROM'
  AND lower(ltrim(n.file_ext, '.')) = 'aac'
ORDER BY e.target_node_id, e.source_node_id;
