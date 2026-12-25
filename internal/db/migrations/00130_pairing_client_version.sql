-- +goose Up
-- The clientVersion a paired device sent on its latest handshake, shown on the
-- Companion pairing page next to agent.minClientVersion. Kept here rather than
-- in agent_scratch_telemetry: phones never write that table.
ALTER TABLE device_pairing_seen ADD COLUMN client_version TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE device_pairing_seen DROP COLUMN client_version;
