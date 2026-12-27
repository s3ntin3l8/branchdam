-- +goose Up
-- Carrying albums and the favourite from a replaced file to its edit
-- (docs/curation.md 4.5). The row of the replaced file stays PUBLISHED while
-- it waits, with the retry time in next_retry_unix. handover_note says where
-- the hand-over stands, and after the removal how it ended. handover_done
-- lists the node ids Immich already copied to.
ALTER TABLE published_copies ADD COLUMN handover_note TEXT NOT NULL DEFAULT '';
ALTER TABLE published_copies ADD COLUMN handover_done TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE published_copies DROP COLUMN handover_done;
ALTER TABLE published_copies DROP COLUMN handover_note;
