-- +goose Up
ALTER TABLE node_tracks ADD COLUMN roll REAL;
ALTER TABLE node_tracks ADD COLUMN pitch REAL;
ALTER TABLE node_tracks ADD COLUMN yaw REAL;
ALTER TABLE node_tracks ADD COLUMN gimbal_pitch REAL;
ALTER TABLE node_tracks ADD COLUMN gimbal_yaw REAL;
ALTER TABLE node_tracks ADD COLUMN gimbal_roll REAL;

-- +goose Down
ALTER TABLE node_tracks DROP COLUMN gimbal_roll;
ALTER TABLE node_tracks DROP COLUMN gimbal_yaw;
ALTER TABLE node_tracks DROP COLUMN gimbal_pitch;
ALTER TABLE node_tracks DROP COLUMN yaw;
ALTER TABLE node_tracks DROP COLUMN pitch;
ALTER TABLE node_tracks DROP COLUMN roll;
