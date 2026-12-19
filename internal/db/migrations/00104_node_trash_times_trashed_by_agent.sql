-- +goose Up
-- Which device event trashed a node (#1260). Set when an agent
-- EVENT_NODE_DELETED trashes the node; NULL for web, MCP and API trashes and
-- for any node trashed before this column existed. A later restore-mirroring
-- feature reads it to restore on the server only a trash a device caused.
ALTER TABLE node_trash_times ADD COLUMN trashed_by_agent_id TEXT;

-- +goose Down
ALTER TABLE node_trash_times DROP COLUMN trashed_by_agent_id;
