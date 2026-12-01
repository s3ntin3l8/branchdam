-- +goose Up
ALTER TABLE media_nodes ADD COLUMN thumb_next_attempt_unix INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_nodes ADD COLUMN thumb_capability TEXT NOT NULL DEFAULT '';

-- Restrict startup reconciliation and manual resets to the terminal queue.
CREATE INDEX idx_media_nodes_thumb_terminal ON media_nodes (id)
WHERE thumb_state IN ('FAILED', 'UNSUPPORTED');

-- +goose Down
DROP INDEX idx_media_nodes_thumb_terminal;
ALTER TABLE media_nodes DROP COLUMN thumb_capability;
ALTER TABLE media_nodes DROP COLUMN thumb_next_attempt_unix;
