-- +goose Up
-- Opt-in LLM summaries and chapters of transcripts (internal/summarize,
-- docs/llm.md). Nothing is written unless llm.enabled and
-- llm.summaries.enabled are both on. An auxiliary table like transcripts:
-- one row per transcript node, replaced when the transcript changes. The
-- output is never written into files or sidecars. The FK is RESTRICT.
--
-- stamp is the transcript version the row was made from: the transcript's
-- own stamp (mtime_unix:size_bytes), its model and its updated_at, so any
-- retranscription, including one under the same file stamp (a
-- transcribe.model change), makes the summary stale. model is the LLM model that wrote it. chapters is a JSON
-- array of {"startMs":N,"title":"..."} whose startMs values all equal a
-- segment start of that transcript.
--
-- state DELETED is the tombstone a user removal leaves: the summary text is
-- cleared and the worker does not regenerate it for the same stamp. A POST
-- to the summary route deletes the row and so re-queues it. attempts bounds
-- retries of FAILED runs for the same stamp and model.
CREATE TABLE transcript_summaries (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    summary TEXT NOT NULL DEFAULT '',
    chapters TEXT NOT NULL DEFAULT '[]',
    model TEXT NOT NULL DEFAULT '',
    stamp TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'DELETED')),
    error TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX idx_transcript_summaries_model_state ON transcript_summaries (model, state);

-- +goose Down
DROP INDEX idx_transcript_summaries_model_state;
DROP TABLE transcript_summaries;
