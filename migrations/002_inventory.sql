CREATE TABLE datacenters (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    name text NOT NULL CHECK (name <> ''),
    UNIQUE (organization_id, name),
    UNIQUE (id, organization_id)
);

CREATE TABLE provider_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    datacenter_id uuid NOT NULL,
    provider_kind text NOT NULL CHECK (provider_kind IN ('pve', 'pdm', 'pbs')),
    name text NOT NULL CHECK (name <> ''),
    endpoint text NOT NULL,
    version text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('reachable', 'unreachable', 'unknown')),
    last_attempt timestamptz NOT NULL,
    last_contact timestamptz,
    FOREIGN KEY (datacenter_id, organization_id) REFERENCES datacenters (id, organization_id),
    UNIQUE (organization_id, provider_kind, endpoint)
);

CREATE TABLE encrypted_credentials (
    provider_id uuid PRIMARY KEY REFERENCES provider_connections (id) ON DELETE CASCADE,
    ciphertext bytea NOT NULL
);

CREATE TABLE clusters (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_id uuid NOT NULL UNIQUE REFERENCES provider_connections (id) ON DELETE CASCADE,
    name text NOT NULL
);

CREATE TABLE inventory_resources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_id uuid NOT NULL REFERENCES provider_connections (id) ON DELETE CASCADE,
    resource_kind text NOT NULL CHECK (resource_kind IN ('host', 'vm', 'container', 'storage', 'remote', 'backup-datastore')),
    external_id text NOT NULL CHECK (external_id <> ''),
    observed_state jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    present boolean NOT NULL DEFAULT true,
    UNIQUE (provider_id, resource_kind, external_id)
);
CREATE INDEX inventory_resources_provider_present_idx ON inventory_resources (provider_id) WHERE present;
