-- +goose Up
-- How many seconds after each clip the asset was shot, for the suggestions
-- rejected before a reject recorded it (RejectLocationSuggestion). A capture
-- time corrected from here on then ends the rejection.
UPDATE node_location_suggestions
SET evidence_json = json_patch(
    CASE WHEN json_valid(evidence_json) THEN evidence_json ELSE '{}' END,
    json_object(
        'rejectedGapSeconds',
        (SELECT n.captured_at_corrected_unix - b.captured_at_corrected_unix
         FROM media_nodes n JOIN media_nodes b ON b.id = node_location_suggestions.basis_node_id
         WHERE n.id = node_location_suggestions.node_id),
        'rejectedAfterGapSeconds',
        (SELECT n.captured_at_corrected_unix - a.captured_at_corrected_unix
         FROM media_nodes n JOIN media_nodes a ON a.id = node_location_suggestions.basis_after_node_id
         WHERE n.id = node_location_suggestions.node_id)))
WHERE state = 'REJECTED';

-- Files replaced before versions carried their rejections along.
UPDATE node_location_suggestions
SET node_id = (
    WITH RECURSIVE versions(id, depth) AS (
        SELECT node_location_suggestions.node_id, 0
        UNION ALL
        SELECT n.superseded_by, v.depth + 1
        FROM versions v JOIN media_nodes n ON n.id = v.id
        WHERE n.superseded_by IS NOT NULL AND v.depth < 1000
    )
    SELECT id FROM versions ORDER BY depth DESC LIMIT 1)
WHERE state = 'REJECTED'
  AND node_id IN (SELECT id FROM media_nodes WHERE superseded_by IS NOT NULL);
UPDATE node_location_suggestions
SET basis_node_id = (
    WITH RECURSIVE versions(id, depth) AS (
        SELECT node_location_suggestions.basis_node_id, 0
        UNION ALL
        SELECT n.superseded_by, v.depth + 1
        FROM versions v JOIN media_nodes n ON n.id = v.id
        WHERE n.superseded_by IS NOT NULL AND v.depth < 1000
    )
    SELECT id FROM versions ORDER BY depth DESC LIMIT 1)
WHERE state = 'REJECTED'
  AND basis_node_id IN (SELECT id FROM media_nodes WHERE superseded_by IS NOT NULL);
UPDATE node_location_suggestions
SET basis_after_node_id = (
    WITH RECURSIVE versions(id, depth) AS (
        SELECT node_location_suggestions.basis_after_node_id, 0
        UNION ALL
        SELECT n.superseded_by, v.depth + 1
        FROM versions v JOIN media_nodes n ON n.id = v.id
        WHERE n.superseded_by IS NOT NULL AND v.depth < 1000
    )
    SELECT id FROM versions ORDER BY depth DESC LIMIT 1)
WHERE state = 'REJECTED'
  AND basis_after_node_id IN (SELECT id FROM media_nodes WHERE superseded_by IS NOT NULL);

-- A new version of a clip looks up the rejections based on the old one.
CREATE INDEX ix_rejected_location_suggestions_basis ON node_location_suggestions(basis_node_id)
    WHERE state = 'REJECTED';
CREATE INDEX ix_rejected_location_suggestions_basis_after ON node_location_suggestions(basis_after_node_id)
    WHERE state = 'REJECTED';

-- +goose Down
DROP INDEX ix_rejected_location_suggestions_basis_after;
DROP INDEX ix_rejected_location_suggestions_basis;
-- The rows stay on the last version of their files: which one they were on
-- before is not recorded, and the older code reads them there as well.
UPDATE node_location_suggestions
SET evidence_json = json_remove(evidence_json, '$.rejectedGapSeconds', '$.rejectedAfterGapSeconds')
WHERE state = 'REJECTED' AND json_valid(evidence_json);
