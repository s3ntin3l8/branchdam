-- The group keys of GET /api/v1/assets?groupBy= and of
-- GET /api/v1/assets/groups (docs/asset-list.md). The list and the groups
-- query both read them here, so a group is always a contiguous run of the
-- list. The place and camera order column is a
-- case-insensitive sort key with the exact spelling as a tiebreak, joined
-- by char(1) so a shorter name sorts before a longer one.
--
-- A node without a row here has no value and sorts last.
--
-- A migration that rebuilds media_nodes or node_locations must drop these
-- views first and recreate them afterwards: SQLite refuses to rename a table
-- while a view points at a dropped one.

-- +goose Up
-- The capture times a date group can bucket: years 1 to 9999. An agent or an
-- upload may record any integer (milliseconds, say), which SQLite's date()
-- rejects or formats unsortably; such a node groups as undated. The upper
-- bound leaves a day for the time zone offset.
CREATE VIEW v_node_date_groups AS
SELECT id AS node_id, captured_at_corrected_unix AS group_unix
FROM media_nodes
WHERE captured_at_corrected_unix BETWEEN -62135596800 AND 253402214399;

CREATE VIEW v_node_place_groups AS
SELECT node_id,
       lower(country) || char(1) || country || char(1) || country_code || char(1)
           || lower(city) || char(1) || city AS place_order,
       country_code, country, city
FROM node_locations
WHERE country_code <> '' OR city <> '';

-- camera is make + model as formatCamera (web/src/pages/AssetListPage.tsx)
-- renders it: the model alone when it already starts with the make.
CREATE VIEW v_node_camera_groups AS
SELECT node_id, lower(camera) || char(1) || camera AS camera_order, camera
FROM (
    SELECT id AS node_id,
           CASE
               WHEN camera_make <> '' AND camera_model <> '' THEN
                   CASE WHEN substr(lower(camera_model), 1, length(camera_make)) = lower(camera_make)
                        THEN camera_model
                        ELSE camera_make || ' ' || camera_model END
               ELSE coalesce(nullif(camera_model, ''), nullif(camera_make, ''))
           END AS camera
    FROM media_nodes
)
WHERE camera IS NOT NULL;

-- +goose Down
DROP VIEW v_node_camera_groups;
DROP VIEW v_node_place_groups;
DROP VIEW v_node_date_groups;
