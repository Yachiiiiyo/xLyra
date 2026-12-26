-- +goose Up
CREATE TABLE route_group_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id UUID NOT NULL REFERENCES route_groups(id) ON DELETE CASCADE,
    member_id UUID NOT NULL REFERENCES route_group_members(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    conditions JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX route_group_rules_group_id_idx ON route_group_rules (group_id);
CREATE INDEX route_group_rules_member_id_idx ON route_group_rules (member_id);

CREATE TRIGGER route_group_rules_set_updated_at
BEFORE UPDATE ON route_group_rules
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS route_group_rules;
