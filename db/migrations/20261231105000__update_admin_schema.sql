-- +goose Up
UPDATE admins SET group_ids = JSON_ARRAY() WHERE group_ids IS NULL;
ALTER TABLE admins MODIFY COLUMN group_ids JSON NOT NULL DEFAULT (JSON_ARRAY());
