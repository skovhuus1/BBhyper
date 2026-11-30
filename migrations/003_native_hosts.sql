-- Preserve the data from the earlier connection model for existing installations.
ALTER TABLE provider_connections RENAME TO legacy_provider_connections;
ALTER TABLE encrypted_credentials RENAME TO legacy_provider_credentials;
ALTER TABLE clusters RENAME TO legacy_provider_clusters;
ALTER TABLE inventory_resources RENAME TO legacy_provider_resources;

CREATE TABLE host_clusters (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    datacenter_id uuid NOT NULL,
    name text NOT NULL CHECK (name <> ''),
    FOREIGN KEY (datacenter_id, organization_id) REFERENCES datacenters (id, organization_id),
    UNIQUE (datacenter_id, name),
    UNIQUE (id, datacenter_id)
);

CREATE TABLE host_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    datacenter_id uuid NOT NULL,
    cluster_id uuid,
    agent_id uuid NOT NULL,
    name text NOT NULL CHECK (name <> ''),
    endpoint text NOT NULL,
    hostname text NOT NULL,
    version text NOT NULL,
    kernel text NOT NULL,
    capabilities jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('reachable', 'unreachable')),
    last_attempt timestamptz NOT NULL,
    last_contact timestamptz NOT NULL,
    FOREIGN KEY (datacenter_id, organization_id) REFERENCES datacenters (id, organization_id),
    FOREIGN KEY (cluster_id, datacenter_id) REFERENCES host_clusters (id, datacenter_id),
    UNIQUE (organization_id, endpoint),
    UNIQUE (organization_id, agent_id)
);
CREATE INDEX host_connections_poll_idx ON host_connections (last_attempt, id);

CREATE TABLE host_credentials (
    host_id uuid PRIMARY KEY REFERENCES host_connections (id) ON DELETE CASCADE,
    ciphertext bytea NOT NULL
);

CREATE TABLE host_resources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host_id uuid NOT NULL REFERENCES host_connections (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('host', 'vm', 'container', 'storage')),
    external_id text NOT NULL CHECK (external_id <> ''),
    observed_state jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    present boolean NOT NULL DEFAULT true,
    observation_valid boolean NOT NULL DEFAULT true,
    UNIQUE (host_id, kind, external_id)
);
CREATE INDEX host_resources_present_idx ON host_resources (host_id) WHERE present;
