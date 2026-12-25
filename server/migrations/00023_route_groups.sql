-- +goose Up
CREATE TABLE route_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    model_name TEXT NOT NULL,
    strategy TEXT NOT NULL DEFAULT 'weighted' CHECK (strategy IN ('ordered', 'weighted', 'cheapest')),
    access TEXT NOT NULL DEFAULT 'all' CHECK (access IN ('all', 'selected')),
    first_output_timeout_ms INTEGER,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX route_groups_model_name_key ON route_groups (model_name);

CREATE TRIGGER route_groups_set_updated_at
BEFORE UPDATE ON route_groups
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE route_group_members (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id UUID NOT NULL REFERENCES route_groups(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    tier INTEGER NOT NULL DEFAULT 1,
    weight INTEGER NOT NULL DEFAULT 1,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    canonical_model_id UUID REFERENCES canonical_models(id) ON DELETE CASCADE,
    site_model_id UUID REFERENCES site_models(id) ON DELETE CASCADE,
    site_credential_id UUID REFERENCES site_credentials(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((canonical_model_id IS NULL) <> (site_model_id IS NULL)),
    CHECK (site_credential_id IS NULL OR site_model_id IS NOT NULL)
);

CREATE INDEX route_group_members_group_id_idx ON route_group_members (group_id);
CREATE INDEX route_group_members_canonical_model_id_idx ON route_group_members (canonical_model_id);
CREATE INDEX route_group_members_site_model_id_idx ON route_group_members (site_model_id);
CREATE INDEX route_group_members_site_credential_id_idx ON route_group_members (site_credential_id);

CREATE TRIGGER route_group_members_set_updated_at
BEFORE UPDATE ON route_group_members
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE api_key_route_group_permissions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    api_key_id UUID NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    route_group_id UUID NOT NULL REFERENCES route_groups(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (api_key_id, route_group_id)
);

CREATE INDEX api_key_route_group_permissions_route_group_id_idx ON api_key_route_group_permissions (route_group_id);

CREATE TRIGGER api_key_route_group_permissions_set_updated_at
BEFORE UPDATE ON api_key_route_group_permissions
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE request_logs ADD COLUMN route_group_id UUID;
ALTER TABLE request_logs ADD COLUMN route_group_member_id UUID;
CREATE INDEX request_logs_route_group_usage_idx
  ON request_logs (route_group_id, route_group_member_id, created_at)
  WHERE route_group_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS request_logs_route_group_usage_idx;
ALTER TABLE request_logs DROP COLUMN IF EXISTS route_group_member_id;
ALTER TABLE request_logs DROP COLUMN IF EXISTS route_group_id;
DROP TABLE IF EXISTS api_key_route_group_permissions;
DROP TABLE IF EXISTS route_group_members;
DROP TABLE IF EXISTS route_groups;
