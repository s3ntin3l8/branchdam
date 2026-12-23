-- +goose Up
--
-- users.idp_admin_lost_at: when a source='forward-jit' account was last
-- seen signing in through forward-auth WITHOUT a group that makes it an
-- admin (authz.groups, or auth.forward.adminGroups in auth.mode both).
-- NULL while such a group is (or was last seen) present. An account is a live
-- admin for its personal access tokens only while this is NULL.
--
-- Kept apart from is_admin on purpose: is_admin on these rows can also be
-- changed by a branchDAM admin, and regaining the IdP group must restore
-- only what losing it took away, never undo a manual demotion.
-- source='forward-link' rows do not use it: their is_admin is itself
-- synced from the groups.
ALTER TABLE users ADD COLUMN idp_admin_lost_at INTEGER;

-- +goose Down
ALTER TABLE users DROP COLUMN idp_admin_lost_at;
