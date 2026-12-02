-- +goose Up
CREATE TABLE face_name_suggestions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    appearance_id INTEGER NOT NULL REFERENCES face_appearances(id) ON DELETE RESTRICT,
    -- Snapshot of the group being proposed. An appearance can move to another
    -- cluster or its original cluster can be deleted while the suggestion waits.
    cluster_id INTEGER NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE CHECK (length(name) BETWEEN 1 AND 128),
    rationale TEXT NOT NULL CHECK (length(rationale) <= 500),
    source_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    source_pat_id INTEGER REFERENCES user_pats(id) ON DELETE RESTRICT,
    state TEXT NOT NULL DEFAULT 'NEEDS_REVIEW' CHECK (state IN ('NEEDS_REVIEW', 'ACCEPTED', 'DISMISSED')),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (appearance_id, cluster_id, name)
);

-- A suggestion can name only the visible, still-unnamed cluster it targeted.
CREATE VIEW v_face_name_suggestion_targets AS
SELECT a.id AS appearance_id, c.id AS cluster_id, n.id AS node_id, n.file_name
FROM face_appearances a
JOIN face_clusters c ON c.id = a.cluster_id
JOIN media_nodes n ON n.id = a.node_id
WHERE a.state = 'UNNAMED' AND c.person_name IS NULL AND c.hidden = 0
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL;

-- +goose Down
DROP VIEW v_face_name_suggestion_targets;
DROP TABLE face_name_suggestions;
