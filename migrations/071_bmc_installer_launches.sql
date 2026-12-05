INSERT INTO permissions (id) VALUES ('nodes.install-bmc');
INSERT INTO role_permissions (role_id, permission_id) VALUES ('super-admin', 'nodes.install-bmc');

CREATE TABLE bmc_installer_launches (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    origin text NOT NULL,
    system_path text NOT NULL,
    system_uuid uuid NOT NULL,
    slot_path text NOT NULL,
    certificate_hash text NOT NULL,
    manifest_id text NOT NULL,
    version text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','started','failed','needs_check','closed')),
    reason text NOT NULL DEFAULT '',
    power_state text NOT NULL DEFAULT '',
    power_requested_at timestamptz,
    credentials bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    credential_expiry timestamptz NOT NULL DEFAULT now()+interval '30 minutes',
    lease_token uuid,
    lease_until timestamptz,
    CHECK ((status = 'running') = (lease_token IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK ((status IN ('queued','running')) = (credentials IS NOT NULL))
);

CREATE UNIQUE INDEX bmc_installer_one_open_system ON bmc_installer_launches (system_uuid)
    WHERE status IN ('queued','running','needs_check');
CREATE INDEX bmc_installer_org_history ON bmc_installer_launches (organization_id, created_at DESC, id);
CREATE INDEX bmc_installer_pending ON bmc_installer_launches (created_at, id) WHERE status IN ('queued','running');
