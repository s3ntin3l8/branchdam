-- +goose Up
--
-- users.idp_admin_confirmed_at: when a forward-auth account (source
-- 'forward-link' or 'forward-jit') was last seen in a browser request
-- asserting an admin group. Personal access tokens carry no groups, so
-- once this is older than authz.adminConfirmMaxAge (or NULL) the owner no
-- longer counts as an admin for them.
--
-- Current admins are stamped with the migration time, so an upgrade does
-- not lock their tokens out at once.
ALTER TABLE users ADD COLUMN idp_admin_confirmed_at INTEGER;
UPDATE users SET idp_admin_confirmed_at = unixepoch()
WHERE source IN ('forward-link', 'forward-jit') AND is_admin = 1 AND idp_admin_lost_at IS NULL;

-- +goose Down
ALTER TABLE users DROP COLUMN idp_admin_confirmed_at;
