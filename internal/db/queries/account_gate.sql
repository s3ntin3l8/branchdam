-- Account gate (internal/httpapi/account_gate.go): is the person behind a
-- request disabled, and are they still the admin their row says they are.

-- name: ListForwardIdentityRows :many
-- Every users row that belongs to one forward-auth identity:
-- ?1 = external uid (the username when the proxy sends no uid),
-- ?2 = username, ?3 = email ('' when none).
--   * the attribution row ('authentik', uid);
--   * the same row under its pre-uid key ('authentik', username);
--   * when no uid is asserted (?1 = ?2), a row that was keyed on a uid
--     earlier, found by username, including one stored as
--     "<name>@authentik:<uid>" beside another account (the suffix is
--     rebuilt from the row's own uid, so no other name can match it);
--   * the forward-jit row, by the two keys JIT provisioning uses.
-- Matching is deliberately wide, for refusing and demoting only: a changed
-- email must not shed a disabled flag. Without a uid, a person given a
-- reused username cannot be told apart from the earlier holder. Giving
-- admin status back needs the exact JIT key; the caller checks it. Local
-- accounts are separate identities, never matched.
SELECT id, source, external_uid, username, email, is_admin, disabled_at, idp_admin_lost_at,
       idp_admin_confirmed_at
FROM users
WHERE (source = 'forward-jit' AND username = ?2)
   OR (auth_provider = 'authentik' AND source <> 'local' AND external_uid IN (?1, ?2))
   OR (auth_provider = 'authentik' AND source <> 'local' AND ?1 = ?2
       AND (username = ?2 OR username = ?2 || '@authentik:' || external_uid))
   OR (source = 'forward-jit' AND email = ?3 AND ?3 <> '');

-- name: SetIdPAdminLost :exec
-- Records (non-NULL) or clears (NULL) the loss of the IdP admin group on
-- a forward-jit row. See 00118.
UPDATE users SET idp_admin_lost_at = ?2 WHERE id = ?1 AND source = 'forward-jit';

-- name: SetIdPAdminConfirmed :exec
-- Stamps a browser request that asserted an admin group on a forward-auth
-- row. See 00127. At most one write per row and hour: ?3 is now - 3600.
UPDATE users SET idp_admin_confirmed_at = ?2
WHERE id = ?1 AND source IN ('forward-link', 'forward-jit')
  AND (idp_admin_confirmed_at IS NULL OR idp_admin_confirmed_at <= ?3);
