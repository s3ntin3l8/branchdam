-- Opt-in LLM summaries and chapters of transcripts (internal/summarize,
-- docs/llm.md). ASCII only.
--
-- A summary's stamp is the transcript version it was made from:
-- transcripts.stamp || '|' || transcripts.model || '|' || updated_at. The
-- write time makes a retranscription under the same file stamp and model
-- (after a failed run with another model) a new version too.

-- name: ListSummaryCandidates :many
-- Live nodes with a DONE transcript and no current, checked summary, in
-- node-id order after after_id (keyset). DELETED and SKIPPED are terminal
-- for a transcript stamp regardless of model. A FAILED run is retried up
-- to max_attempts for the same stamp and model.
SELECT n.id, n.file_name, t.language,
       CAST(t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT) AS TEXT) AS stamp,
       CAST(CASE WHEN s.state = 'FAILED' AND s.model = sqlc.arg('model')
                      AND s.stamp = t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
                 THEN s.attempts ELSE 0 END AS INTEGER) AS attempts,
       CAST(CASE WHEN s.state = 'DONE' AND s.speech_checked = 0
                      AND s.model = sqlc.arg('model')
                      AND s.stamp = t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
                 THEN 1 ELSE 0 END AS INTEGER) AS check_only
FROM transcripts t
JOIN media_nodes n ON n.id = t.node_id
LEFT JOIN transcript_summaries s ON s.node_id = t.node_id
WHERE t.node_id > sqlc.arg('after_id')
  AND t.state = 'DONE'
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND (s.node_id IS NULL
       OR s.stamp <> t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
       OR (s.state = 'DONE' AND (s.model <> sqlc.arg('model') OR s.speech_checked = 0))
       OR (s.state = 'FAILED' AND (s.model <> sqlc.arg('model')
                                   OR s.attempts < sqlc.arg('max_attempts'))))
ORDER BY t.node_id
LIMIT sqlc.arg('lim');

-- name: CountSummaryBacklog :one
-- How many nodes ListSummaryCandidates would still return (status).
SELECT COUNT(*)
FROM transcripts t
JOIN media_nodes n ON n.id = t.node_id
LEFT JOIN transcript_summaries s ON s.node_id = t.node_id
WHERE t.state = 'DONE'
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND (s.node_id IS NULL
       OR s.stamp <> t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
       OR (s.state = 'DONE' AND (s.model <> sqlc.arg('model') OR s.speech_checked = 0))
       OR (s.state = 'FAILED' AND (s.model <> sqlc.arg('model')
                                   OR s.attempts < sqlc.arg('max_attempts'))));

-- name: GetTranscriptStamp :one
-- The current summary stamp of a node's transcript, with its state: the
-- worker re-reads it on the writer before saving, so a retranscription that
-- landed during the LLM call is not overwritten with a stale summary.
SELECT CAST(stamp || '|' || model || '|' || CAST(updated_at AS TEXT) AS TEXT) AS stamp, state
FROM transcripts WHERE node_id = ?1;

-- name: UpsertTranscriptSummary :execrows
-- Saves a worker outcome. A DELETED tombstone for the same stamp is never
-- overwritten: a removal that landed during the LLM call wins.
INSERT INTO transcript_summaries (node_id, summary, chapters, model, stamp, state, error, attempts, speech_checked, created_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    summary = excluded.summary, chapters = excluded.chapters, model = excluded.model,
    stamp = excluded.stamp, state = excluded.state, error = excluded.error,
    attempts = excluded.attempts, speech_checked = excluded.speech_checked, created_at = unixepoch()
WHERE transcript_summaries.state <> 'DELETED'
   OR transcript_summaries.stamp <> excluded.stamp;

-- name: MarkTranscriptSummarySpeechChecked :exec
-- Keep the existing output and creation time when a legacy summary passes.
UPDATE transcript_summaries SET speech_checked = 1
WHERE node_id = ?1 AND stamp = ?2 AND model = ?3 AND state = 'DONE' AND speech_checked = 0;

-- name: MarkTranscriptSummaryDeleted :exec
-- A user removal: clears the text and leaves a tombstone for the given
-- transcript stamp, so the worker does not regenerate it until the
-- transcript changes.
INSERT INTO transcript_summaries (node_id, summary, chapters, model, stamp, state, error, attempts, created_at)
VALUES (?1, '', '[]', '', ?2, 'DELETED', '', 0, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    summary = '', chapters = '[]', model = '', stamp = excluded.stamp,
    state = 'DELETED', error = '', attempts = 0, speech_checked = 0, created_at = unixepoch();

-- name: DeleteTranscriptSummary :exec
-- Re-queues a node's summary (POST /transcript/summary): with no row, the
-- worker's candidate query picks it up again.
DELETE FROM transcript_summaries WHERE node_id = ?1;

-- name: GetTranscriptSummary :one
SELECT node_id, summary, chapters, model, stamp, state, error, attempts, created_at, speech_checked
FROM transcript_summaries WHERE node_id = ?1;

-- name: ListTranscriptSummaryStates :many
-- Summary outcomes for one LLM model (status: summarized and failed counts).
SELECT state, COUNT(*) AS count FROM transcript_summaries
WHERE model = sqlc.arg('model') AND state IN ('DONE', 'FAILED')
GROUP BY state ORDER BY state;
