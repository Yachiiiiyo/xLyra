-- +goose Up
ALTER TABLE route_group_rules ADD COLUMN scope TEXT NOT NULL DEFAULT 'member' CHECK (scope IN ('member', 'model'));

-- +goose Down
ALTER TABLE route_group_rules DROP COLUMN IF EXISTS scope;
