-- +goose Up
--
-- Auto tags from text prompts (docs/smart-search.md "Tag rules"). A rule
-- turns a CLIP text prompt into a dynamic tag: every indexed node whose
-- best frame scores at or above threshold against the prompt gets an
-- asset_tags row with source 'auto' (confidence = score, model = the CLIP
-- model). The smart-search worker keeps those rows in step with the
-- enabled rules. tag follows the asset_tags rules (internal/tags.Normalize
-- also refuses '/' and control characters). Several rules may share a tag:
-- a node then holds it when any of them matches.
CREATE TABLE tag_rules (
    id INTEGER PRIMARY KEY,
    tag TEXT NOT NULL CHECK (length(tag) BETWEEN 1 AND 64 AND tag = lower(trim(tag))),
    prompt TEXT NOT NULL CHECK (length(prompt) BETWEEN 1 AND 256),
    threshold REAL NOT NULL CHECK (threshold >= 0 AND threshold <= 1),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
-- Without rules nothing maintains the auto rows: drop them with the table.
-- Lineage rows copied from them are re-derived by the next lineage pass.
DELETE FROM asset_tags WHERE source = 'auto';
DROP TABLE tag_rules;
