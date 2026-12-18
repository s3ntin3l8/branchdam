-- +goose Up
-- A frame of a timelapse or panorama set now takes its location from the set's
-- first frame (FRAME_OF is a lineage edge for the suggestion pass and for
-- location inheritance), so only the first frame is reviewed. Expire the
-- pending suggestions already proposed for individual frames. They are
-- expired, not rejected, so nothing reads as a person's decision.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW'
  AND expired_at IS NULL
  AND EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = node_location_suggestions.node_id
        AND e.relationship_type = 'FRAME_OF'
        AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.tier IN (1, 2));

-- +goose Down
-- Expired rows are indistinguishable from other expiries; nothing to undo.
SELECT 1;
