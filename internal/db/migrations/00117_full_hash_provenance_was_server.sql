-- +goose Up
-- was_server is 1 while a row is AGENT only because its node was re-pointed
-- at a file the server has not read (a device rebase or move, or a move
-- detected without a full hash) after the server itself had computed this
-- exact value. The value authorises nothing until internal/rehash matches it
-- again, but it still describes bytes the server once read, so a scan that
-- contradicts it has found changed content, not a wrong device assertion.
ALTER TABLE full_hash_provenance ADD COLUMN was_server INTEGER NOT NULL DEFAULT 0 CHECK (was_server IN (0, 1));

-- +goose Down
ALTER TABLE full_hash_provenance DROP COLUMN was_server;
