-- +goose Up

-- When a re-queued agent event first failed permanently (#1526). NULL means
-- the row was never re-queued. The drainer re-checks such a row for newer
-- changes before applying it.
ALTER TABLE event_queue ADD COLUMN first_failed_at INTEGER;

-- +goose Down

ALTER TABLE event_queue DROP COLUMN first_failed_at;
