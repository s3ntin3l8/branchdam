-- +goose Up
-- Face recognition (internal/faces, docs/people.md). Opt-in: nothing is
-- written unless faces.enabled is on. Embeddings are biometric data: they
-- never leave the server and are absent from every API response. These are
-- auxiliary tables; rows are deleted to forget a person or rescan a node.
-- Every FK is RESTRICT.

-- A person, named or not. embedding_sum is the float32 sum of the member
-- appearances' normalised embeddings (512 x 4 bytes, little-endian); its
-- direction is the centroid. Keeping the sum (not the mean) lets a member be
-- removed or moved exactly. A hidden cluster still absorbs matching faces so
-- the person is not re-surfaced, but tags no asset.
-- AUTOINCREMENT on both id columns: a deleted id must never come back,
-- because crops are files named by appearance id and the web caches them.
CREATE TABLE face_clusters (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    person_name TEXT CHECK (person_name IS NULL OR (length(person_name) BETWEEN 1 AND 128 AND person_name = trim(person_name))),
    hidden INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    embedding_sum BLOB NOT NULL,
    n INTEGER NOT NULL DEFAULT 0 CHECK (n >= 0),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE UNIQUE INDEX ux_face_clusters_name ON face_clusters (person_name COLLATE NOCASE) WHERE person_name IS NOT NULL;

-- One person in one clip: a track of the same face across the sampled
-- frames, reduced to a normalised mean embedding and the best face (bbox in
-- 0..1 of the frame, and its timestamp). The crop lives in the thumbnail
-- cache as faces/<id>.jpg.
--   ASSIGNED     -- in a named cluster (assigned_by auto or user)
--   NEEDS_REVIEW -- proposed for the named cluster cluster_id; a person decides
--   UNNAMED      -- in an unnamed (or hidden) cluster
--   REJECTED     -- unused for now; a rejected proposal goes back to UNNAMED
CREATE TABLE face_appearances (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    cluster_id INTEGER REFERENCES face_clusters(id) ON DELETE RESTRICT,
    embedding BLOB NOT NULL,
    best_score REAL NOT NULL,
    best_frame_ms INTEGER NOT NULL,
    x1 REAL NOT NULL, y1 REAL NOT NULL, x2 REAL NOT NULL, y2 REAL NOT NULL,
    first_ms INTEGER NOT NULL,
    last_ms INTEGER NOT NULL,
    frames INTEGER NOT NULL CHECK (frames >= 1),
    state TEXT NOT NULL CHECK (state IN ('ASSIGNED', 'NEEDS_REVIEW', 'UNNAMED', 'REJECTED')),
    assigned_by TEXT CHECK (assigned_by IN ('auto', 'user')),
    similarity REAL NOT NULL DEFAULT 0,
    model TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((state = 'ASSIGNED') = (assigned_by IS NOT NULL))
);
CREATE INDEX idx_face_appearances_node ON face_appearances (node_id);
CREATE INDEX idx_face_appearances_cluster ON face_appearances (cluster_id, state);
CREATE INDEX idx_face_appearances_state ON face_appearances (state, id);

-- "Not this person": the appearance is never proposed for that cluster again.
CREATE TABLE face_rejections (
    appearance_id INTEGER NOT NULL REFERENCES face_appearances(id) ON DELETE RESTRICT,
    cluster_id INTEGER NOT NULL REFERENCES face_clusters(id) ON DELETE RESTRICT,
    PRIMARY KEY (appearance_id, cluster_id)
) WITHOUT ROWID;
CREATE INDEX idx_face_rejections_cluster ON face_rejections (cluster_id);

-- Per-node scan bookkeeping. stamp is mtime_unix:size_bytes at the scan and
-- model the recognition model, so a changed file or a model switch rescans.
CREATE TABLE face_scan_state (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'SKIPPED')),
    reason TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL,
    stamp TEXT NOT NULL,
    frames INTEGER NOT NULL DEFAULT 0,
    scanned_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE face_scan_state;
DROP TABLE face_rejections;
DROP TABLE face_appearances;
DROP TABLE face_clusters;
