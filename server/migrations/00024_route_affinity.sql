-- +goose Up
ALTER TABLE route_groups ADD COLUMN affinity TEXT NOT NULL DEFAULT 'auto' CHECK (affinity IN ('auto', 'session', 'off'));

CREATE TABLE route_affinities (
    identity TEXT PRIMARY KEY,
    site_model_id UUID NOT NULL REFERENCES site_models(id) ON DELETE CASCADE,
    site_credential_id UUID REFERENCES site_credentials(id) ON DELETE CASCADE,
    cached_tokens INTEGER NOT NULL DEFAULT 0,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX route_affinities_expires_at_idx ON route_affinities (expires_at);
CREATE INDEX route_affinities_site_model_id_idx ON route_affinities (site_model_id);
CREATE INDEX route_affinities_site_credential_id_idx ON route_affinities (site_credential_id);

CREATE TRIGGER route_affinities_set_updated_at
BEFORE UPDATE ON route_affinities
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose Down
DROP TABLE IF EXISTS route_affinities;
ALTER TABLE route_groups DROP COLUMN IF EXISTS affinity;
