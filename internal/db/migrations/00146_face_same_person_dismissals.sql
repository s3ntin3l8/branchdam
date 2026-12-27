-- +goose Up
-- "Not the same person": two face groups a person said are different people,
-- so GET /api/v1/faces/same-person never lists them again (docs/people.md).
-- The ids are snapshots without a foreign key, like
-- face_name_suggestions.cluster_id (ids are AUTOINCREMENT, never reused),
-- stored in ascending order. internal/faces moves the rows with a merge and
-- deletes them with the group.
CREATE TABLE face_same_person_dismissals (
    cluster_a INTEGER NOT NULL,
    cluster_b INTEGER NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (cluster_a, cluster_b),
    CHECK (cluster_a < cluster_b)
) WITHOUT ROWID;
CREATE INDEX idx_face_same_person_dismissals_b ON face_same_person_dismissals (cluster_b);

-- +goose Down
DROP TABLE face_same_person_dismissals;
