-- +goose Up
-- Spoken-word search (internal/transcribe, docs/transcription.md). Opt-in:
-- nothing is written unless transcribe.enabled is on. These are auxiliary
-- tables like node_clip_frames and clip_scan_state; rows are deleted and
-- replaced when a node is retranscribed. Every FK is RESTRICT.

-- One row per transcribed node. language is what the engine detected (or
-- the configured hint); model and stamp (mtime_unix:size_bytes) decide
-- whether a pass has to run again; attempts bounds retries of FAILED scans
-- for the same stamp and model, like clip_scan_state.
--
-- max_duration_min is the transcribe.maxDurationMin cap that skipped the
-- clip for length, or 0 when the outcome was not a length skip. The
-- candidate query re-selects a length skip once the configured cap grows
-- past that value, so raising the live setting re-queues exactly the clips
-- it made eligible.
CREATE TABLE transcripts (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    language TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL,
    stamp TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'SKIPPED')),
    error TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    max_duration_min INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX idx_transcripts_model_state ON transcripts (model, state);

-- Time-coded pieces of a transcript, in milliseconds from the start of the
-- audio. A proxy has no rows of its own: GET /transcript and list hits
-- resolve it to its master, like CLIP vectors.
CREATE TABLE transcript_segments (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    start_ms INTEGER NOT NULL CHECK (start_ms >= 0),
    end_ms INTEGER NOT NULL CHECK (end_ms >= start_ms),
    text TEXT NOT NULL
);
CREATE INDEX idx_transcript_segments_node ON transcript_segments (node_id, start_ms);

-- Full-text index over the spoken words, one row per transcript segment
-- (rowid = transcript_segments.id; the query joins the segment to its node).
-- It is a table of its own rather than a column of media_nodes_fts: the
-- metadata triggers rewrite that table on every tag, annotation and EXIF
-- change, and each of them would have to carry the transcript to avoid
-- dropping it. The triggers below keep one FTS row per segment, so storing
-- an n-segment transcript costs n small inserts instead of re-aggregating
-- and re-tokenising the whole node text after every row.
CREATE VIRTUAL TABLE transcript_fts USING fts5(
    text,
    tokenize = 'unicode61'
);

-- +goose StatementBegin
CREATE TRIGGER transcript_segments_fts_insert AFTER INSERT ON transcript_segments BEGIN
    INSERT INTO transcript_fts(rowid, text) VALUES (new.id, new.text);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER transcript_segments_fts_delete AFTER DELETE ON transcript_segments BEGIN
    DELETE FROM transcript_fts WHERE rowid = old.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER transcript_segments_fts_update AFTER UPDATE ON transcript_segments BEGIN
    DELETE FROM transcript_fts WHERE rowid = old.id;
    INSERT INTO transcript_fts(rowid, text) VALUES (new.id, new.text);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER transcript_segments_fts_update;
DROP TRIGGER transcript_segments_fts_delete;
DROP TRIGGER transcript_segments_fts_insert;
DROP TABLE transcript_fts;
DROP INDEX idx_transcript_segments_node;
DROP TABLE transcript_segments;
DROP INDEX idx_transcripts_model_state;
DROP TABLE transcripts;
