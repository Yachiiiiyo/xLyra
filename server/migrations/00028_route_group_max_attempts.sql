-- +goose Up
ALTER TABLE route_groups ADD COLUMN max_attempts INTEGER NOT NULL DEFAULT 6 CHECK (max_attempts BETWEEN 1 AND 20);

-- +goose Down
ALTER TABLE route_groups DROP COLUMN IF EXISTS max_attempts;
