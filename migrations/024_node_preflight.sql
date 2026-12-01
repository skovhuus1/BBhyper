INSERT INTO permissions(id) VALUES ('nodes.preflight');
INSERT INTO role_permissions(role_id,permission_id) VALUES
    ('super-admin','nodes.preflight'), ('datacenter-admin','nodes.preflight');

CREATE TABLE node_preflights (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id),
    actor_id uuid NOT NULL REFERENCES users(id),
    observed_at timestamptz NOT NULL,
    report jsonb NOT NULL
);
CREATE INDEX node_preflights_recent ON node_preflights (organization_id, observed_at DESC, id);
