-- +goose Up
--
-- server_identity: one row holding the random UUID that names this database.
-- The agent handshake returns it as serverId, so a device can tell its
-- library apart from another or a rebuilt one. db.Open fills it once; it is
-- never updated, and it travels with a database backup. It identifies only:
-- nothing authorises on it.
CREATE TABLE server_identity (
    id        INTEGER PRIMARY KEY CHECK (id = 1),
    server_id TEXT NOT NULL CHECK (server_id <> '')
);

-- +goose Down
DROP TABLE server_identity;
