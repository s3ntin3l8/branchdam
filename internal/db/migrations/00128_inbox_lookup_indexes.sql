-- +goose Up
--
-- Device uploads look inbox items up by content hash and by device, and FILED
-- history is never pruned.
CREATE INDEX idx_inbox_items_full_hash ON inbox_items (full_hash);
CREATE INDEX idx_inbox_items_agent ON inbox_items (agent_id, state, id);

-- +goose Down
DROP INDEX idx_inbox_items_agent;
DROP INDEX idx_inbox_items_full_hash;
