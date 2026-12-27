-- +goose Up
-- The render jobs a Resolve snapshot reported (docs/curation.md 5.4): which
-- timeline made which output file. The first version of a job received is kept,
-- and a row stays when a later snapshot no longer lists the job.
CREATE TABLE resolve_renders (
    id               INTEGER PRIMARY KEY,
    agent_id         TEXT    NOT NULL,
    scope_id         TEXT    NOT NULL,
    job_id           TEXT    NOT NULL,
    timeline_id      TEXT    NOT NULL,
    timeline_node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    fast_hash        TEXT    NOT NULL,
    size_bytes       INTEGER NOT NULL,
    rendered_at      INTEGER NOT NULL,
    duration_seconds REAL    NOT NULL,
    -- JSON array: the clips inside the rendered range, as Resolve names them.
    media_file_paths TEXT    NOT NULL,
    created_at       INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (agent_id, scope_id, job_id)
);
CREATE INDEX ix_resolve_renders_timeline ON resolve_renders(timeline_node_id);

-- +goose Down
DROP TABLE resolve_renders;
