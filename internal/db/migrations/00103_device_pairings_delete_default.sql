-- +goose Up
-- Per-device default for a device delete that carries no scope (#1260). It
-- replaces the global agent.trashOnDeviceDeletion switch: 'ignore' keeps the
-- server copy, 'trash' trashes it, 'ask' keeps it and lets the device ask the
-- user later. NULL means "not set yet": the server fills each NULL row once at
-- startup from the effective legacy switch and never touches a set value.
ALTER TABLE device_pairings
    ADD COLUMN delete_default TEXT
    CHECK (delete_default IN ('ignore', 'trash', 'ask'));

-- +goose Down
ALTER TABLE device_pairings DROP COLUMN delete_default;
