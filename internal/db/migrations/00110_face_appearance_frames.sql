-- +goose Up
-- Every sampled frame a face track was found in, so an agent choosing a cut
-- knows when a person is visible rather than only the span first_ms..last_ms.
-- One row per appearance and sampled frame, with the face's box (fractions of
-- the frame) and detection score. The FK is RESTRICT: whatever deletes an
-- appearance deletes its frame rows first, in the same transaction.
CREATE TABLE face_appearance_frames (
    appearance_id INTEGER NOT NULL REFERENCES face_appearances(id) ON DELETE RESTRICT,
    frame_ms INTEGER NOT NULL,
    x1 REAL NOT NULL,
    y1 REAL NOT NULL,
    x2 REAL NOT NULL,
    y2 REAL NOT NULL,
    score REAL NOT NULL,
    PRIMARY KEY (appearance_id, frame_ms)
) WITHOUT ROWID;

-- The spacing between the sampled frames of the scan that stored the faces
-- (ms; 0 for a still image or a single sample), so a reader knows how far
-- apart two samples are.
ALTER TABLE face_scan_state ADD COLUMN sample_step_ms INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE face_scan_state DROP COLUMN sample_step_ms;
DROP TABLE face_appearance_frames;
