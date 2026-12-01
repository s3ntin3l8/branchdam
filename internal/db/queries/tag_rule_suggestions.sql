-- Tag-rule suggestions: the last suggestion job's proposals. See
-- internal/smartsearch/suggest.go and docs/smart-search.md.

-- name: ListTagRuleSuggestions :many
-- Proposals whose prompt no rule (enabled or not) uses yet, most matches
-- first. Compared case-insensitively: CLIP prompts are case-insensitive.
SELECT s.prompt, s.tag, s.threshold, s.match_count, s.sample_node_ids, s.model, s.created_at
FROM tag_rule_suggestions s
WHERE NOT EXISTS (SELECT 1 FROM tag_rules r WHERE lower(trim(r.prompt)) = lower(s.prompt))
ORDER BY s.match_count DESC, s.prompt;

-- name: GetTagRuleSuggestion :one
SELECT prompt, tag, threshold, match_count, sample_node_ids, model, created_at
FROM tag_rule_suggestions
WHERE prompt = ?1;

-- name: InsertTagRuleSuggestion :exec
INSERT INTO tag_rule_suggestions (prompt, tag, threshold, match_count, sample_node_ids, model)
VALUES (?1, ?2, ?3, ?4, ?5, ?6);

-- name: DeleteAllTagRuleSuggestions :exec
DELETE FROM tag_rule_suggestions;

-- name: DeleteTagRuleSuggestion :exec
DELETE FROM tag_rule_suggestions WHERE prompt = ?1;

-- name: CountTagRulesWithPrompt :one
SELECT COUNT(*) FROM tag_rules WHERE lower(trim(prompt)) = lower(?1);
