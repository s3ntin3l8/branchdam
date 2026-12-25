-- +goose Up
-- The review list (docs/curation.md 6): files that could leave Immich or the
-- archive, for a person to decide. evidence_json holds what the listing was
-- made on, so a kept file is listed again only on new evidence.
CREATE TABLE retire_candidates (
    id            INTEGER PRIMARY KEY,
    node_id       INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    "trigger"     TEXT NOT NULL
        CHECK ("trigger" IN ('REJECTED', 'USED_IN_FINAL', 'DEVICE_DELETE')),
    evidence_json TEXT NOT NULL DEFAULT '{}',
    state         TEXT NOT NULL DEFAULT 'OPEN'
        CHECK (state IN ('OPEN', 'KEPT', 'UNPUBLISHED', 'TRASHED', 'WITHDRAWN')),
    resolved_by   INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    resolved_at   INTEGER,
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at    INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE UNIQUE INDEX retire_candidates_open_idx ON retire_candidates (node_id, "trigger")
    WHERE state = 'OPEN';
CREATE INDEX retire_candidates_list_idx ON retire_candidates (state, id);
CREATE INDEX retire_candidates_node_idx ON retire_candidates (node_id);

-- +goose Down
DROP TABLE retire_candidates;
