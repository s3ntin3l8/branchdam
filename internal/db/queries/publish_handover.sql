-- published_copies: handing albums over to an edit (docs/curation.md 4.5).

-- name: SetPublishedCopyHandover :exec
UPDATE published_copies
SET handover_note = sqlc.arg(handover_note), handover_done = sqlc.arg(handover_done),
    error = sqlc.arg(error), retry_count = sqlc.arg(retry_count),
    next_retry_unix = sqlc.arg(next_retry_unix), updated_at = unixepoch()
WHERE id = sqlc.arg(id);
