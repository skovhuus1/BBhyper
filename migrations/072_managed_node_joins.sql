CREATE TABLE managed_node_joins (
    launch_id uuid PRIMARY KEY REFERENCES bmc_installer_launches (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    datacenter_id uuid NOT NULL,
    datacenter_organization_id uuid NOT NULL,
    cluster_id uuid,
    name text NOT NULL CHECK (name <> ''),
    node_address text NOT NULL,
    grant_digest bytea CHECK (grant_digest IS NULL OR octet_length(grant_digest)=32),
    issued_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    host_id uuid UNIQUE REFERENCES host_connections (id) ON DELETE SET NULL,
    enrolled_at timestamptz,
    agent_id uuid,
    agent_token_digest bytea CHECK (agent_token_digest IS NULL OR octet_length(agent_token_digest)=32),
    agent_certificate_digest bytea CHECK (agent_certificate_digest IS NULL OR octet_length(agent_certificate_digest)=32),
    FOREIGN KEY (datacenter_id, datacenter_organization_id) REFERENCES datacenters (id, organization_id),
    FOREIGN KEY (cluster_id, datacenter_id) REFERENCES host_clusters (id, datacenter_id),
    CHECK (enrolled_at IS NULL OR grant_digest IS NULL),
    CHECK ((enrolled_at IS NOT NULL) = (agent_id IS NOT NULL AND agent_token_digest IS NOT NULL AND agent_certificate_digest IS NOT NULL))
);
CREATE INDEX managed_node_joins_pending ON managed_node_joins (expires_at) WHERE grant_digest IS NOT NULL;
