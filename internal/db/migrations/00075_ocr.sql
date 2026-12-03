-- +goose Up
-- On-screen text search (internal/ocr, docs/ocr.md). Opt-in: nothing is
-- written unless ocr.enabled is on. These are auxiliary tables like
-- transcripts and clip_scan_state; rows are deleted and replaced when a
-- node is re-scanned. Every FK is RESTRICT.

-- One row per OCR-scanned node. stamp (mtime_unix:size_bytes) decides
-- whether a pass has to run again; attempts bounds retries of FAILED scans
-- for the same stamp, like clip_scan_state. max_frames and min_confidence
-- record the settings that produced the outcome: a SKIPPED scan is
-- re-selected once the live frame cap grows past max_frames or the live
-- confidence threshold drops below min_confidence, so changing either
-- setting re-queues the assets it made eligible.
CREATE TABLE ocr_scans (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    stamp TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'SKIPPED')),
    error TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    max_frames INTEGER NOT NULL DEFAULT 0,
    min_confidence REAL NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX idx_ocr_scans_state ON ocr_scans (state);

-- Recognised lines of text, in milliseconds from the start of the clip (0
-- for a still photo). A proxy has no rows of its own: GET /ocr and list
-- hits resolve it to its master, like transcript segments and CLIP vectors.
CREATE TABLE ocr_lines (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    frame_ms INTEGER NOT NULL CHECK (frame_ms >= 0),
    text TEXT NOT NULL,
    confidence REAL NOT NULL CHECK (confidence >= 0 AND confidence <= 1)
);
CREATE INDEX idx_ocr_lines_node ON ocr_lines (node_id, frame_ms);

-- Full-text index over the recognised text, one row per scanned node
-- (rowid = media_nodes.id; text is the node's lines joined with spaces).
-- One row per node for the same reason as transcript_fts: q= ANDs its
-- terms and FTS5 MATCH cannot aggregate terms across a node's rows. A
-- table of its own keeps media_nodes_fts' metadata triggers from having to
-- carry OCR text.
--
-- The ocr_scans triggers rebuild exactly one row from the node's current
-- lines, once per scan write, inside the worker's writer transaction: the
-- worker replaces the lines first and then calls UpsertOcrScan. The line
-- delete trigger keeps DeleteOcrLines from leaving a stale row behind, and
-- the update trigger rebuilds so an in-place correction never keeps the
-- old words indexed.
CREATE VIRTUAL TABLE ocr_fts USING fts5(
    text,
    tokenize = 'unicode61'
);

-- +goose StatementBegin
CREATE TRIGGER ocr_scans_fts_insert AFTER INSERT ON ocr_scans BEGIN
    DELETE FROM ocr_fts WHERE rowid = new.node_id;
    INSERT INTO ocr_fts(rowid, text)
    SELECT new.node_id, coalesce(group_concat(text, ' '), '')
    FROM ocr_lines WHERE node_id = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER ocr_scans_fts_update AFTER UPDATE ON ocr_scans BEGIN
    DELETE FROM ocr_fts WHERE rowid = new.node_id;
    INSERT INTO ocr_fts(rowid, text)
    SELECT new.node_id, coalesce(group_concat(text, ' '), '')
    FROM ocr_lines WHERE node_id = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER ocr_lines_fts_delete AFTER DELETE ON ocr_lines BEGIN
    DELETE FROM ocr_fts WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER ocr_lines_fts_update AFTER UPDATE ON ocr_lines BEGIN
    DELETE FROM ocr_fts WHERE rowid = new.node_id;
    INSERT INTO ocr_fts(rowid, text)
    SELECT new.node_id, coalesce(group_concat(text, ' '), '')
    FROM ocr_lines WHERE node_id = new.node_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER ocr_lines_fts_update;
DROP TRIGGER ocr_lines_fts_delete;
DROP TRIGGER ocr_scans_fts_update;
DROP TRIGGER ocr_scans_fts_insert;
DROP TABLE ocr_fts;
DROP INDEX idx_ocr_lines_node;
DROP TABLE ocr_lines;
DROP INDEX idx_ocr_scans_state;
DROP TABLE ocr_scans;
