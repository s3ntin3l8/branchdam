-- +goose Up
-- Smart (semantic) search (internal/smartsearch, docs/smart-search.md).
-- Opt-in: nothing is written unless smartSearch.enabled is on. These are
-- auxiliary tables; rows are deleted when a node is rescanned. Every FK is
-- RESTRICT.

-- One CLIP image embedding per sampled frame (a still has one frame at 0).
-- embedding is float32 little-endian, L2-normalised; model is the CLIP
-- model that produced it (vectors of two models are not comparable).
CREATE TABLE node_clip_frames (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    frame_ms INTEGER NOT NULL CHECK (frame_ms >= 0),
    embedding BLOB NOT NULL,
    model TEXT NOT NULL,
    PRIMARY KEY (node_id, frame_ms)
) WITHOUT ROWID;
CREATE INDEX idx_node_clip_frames_model ON node_clip_frames (model, node_id);

-- Per-node scan bookkeeping, like face_scan_state. stamp is
-- mtime_unix:size_bytes at the scan and model the CLIP model, so a changed
-- file or a model switch rescans.
CREATE TABLE clip_scan_state (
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
DROP TABLE clip_scan_state;
DROP TABLE node_clip_frames;
