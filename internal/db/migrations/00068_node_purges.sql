-- +goose Up
--
-- node_purges: trashed nodes whose bytes are gone for good.
--
-- A TRASHED node used to stay TRASHED forever (rows are never deleted,
-- AGENTS.md invariant 1), with a Restore button, after the trash purge
-- worker had unlinked its .trash/ copy -- and the user had no way to
-- delete a trashed asset before its retention ran out. A row here marks
-- the node purged: its bytes were unlinked (by POST /api/v1/trash/purge or
-- the retention purge) or were already gone. Purged nodes keep
-- lifecycle_state = 'TRASHED' and drop out of every asset list, the
-- TRASHED filter included; restore refuses them.
--
-- A side table (like node_trash_times) rather than a new lifecycle state
-- avoids another media_nodes rebuild (00032) and widening every
-- NOT IN ('ARCHIVED','TRASHED') predicate. purged_by_user_id is NULL for
-- the system (retention purge). Rows are never deleted.
CREATE TABLE node_purges (
    node_id           INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    purged_at         INTEGER NOT NULL,
    purged_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT
);

-- +goose Down
DROP TABLE node_purges;
