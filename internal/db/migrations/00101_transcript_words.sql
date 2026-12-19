-- Word-level transcript timestamps (docs/transcription.md). Opt-in through
-- transcribe.wordTimestamps; nothing is written unless it is on. Every FK is
-- RESTRICT and there are no triggers: the words are not in the FTS index.
-- Existing transcript rows survive unchanged (both new columns default to 0).
-- +goose Up

-- Whether the last DONE run asked the engine for word timestamps, and whether
-- any words came back. The candidate query re-runs a DONE transcript that
-- never asked once the setting is on (words_requested = 0); the re-run sets
-- words_requested = 1 whether or not the engine answered with words, so an
-- engine without word support is asked once and not again. words_returned is
-- diagnostic bookkeeping only (whether the last run got any words); no
-- behaviour reads it.
ALTER TABLE transcripts ADD COLUMN words_requested INTEGER NOT NULL DEFAULT 0 CHECK (words_requested IN (0, 1));
ALTER TABLE transcripts ADD COLUMN words_returned INTEGER NOT NULL DEFAULT 0 CHECK (words_returned IN (0, 1));

-- One row per spoken word, in milliseconds from the start of the audio. The
-- worker deletes and rewrites a node's words in the same writer transaction
-- that replaces its segments. A proxy has no rows of its own (it resolves to
-- its master's transcript, like the segments).
CREATE TABLE transcript_words (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    start_ms INTEGER NOT NULL CHECK (start_ms >= 0),
    end_ms INTEGER NOT NULL CHECK (end_ms >= start_ms),
    word TEXT NOT NULL
);
CREATE INDEX idx_transcript_words_node ON transcript_words (node_id, start_ms);

-- +goose Down
DROP INDEX idx_transcript_words_node;
DROP TABLE transcript_words;
ALTER TABLE transcripts DROP COLUMN words_returned;
ALTER TABLE transcripts DROP COLUMN words_requested;
