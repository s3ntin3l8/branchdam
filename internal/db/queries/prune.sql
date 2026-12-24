-- name: MarkPruneCandidateMissing :execrows
-- prune.Execute's final write. Conditional on the row it re-verified, so a
-- rename, trash or new version landing since is not overwritten. MISSING is
-- accepted because the watcher may record the unlink first.
UPDATE media_nodes SET lifecycle_state = 'MISSING', updated_at = unixepoch()
WHERE id = ? AND file_path = ? AND size_bytes = ? AND mtime_unix = ?
  AND lifecycle_state IN ('ACTIVE', 'MISSING');
