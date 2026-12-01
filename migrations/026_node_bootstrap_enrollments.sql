INSERT INTO permissions(id) VALUES ('nodes.enroll');
INSERT INTO role_permissions(role_id,permission_id) VALUES
    ('super-admin','nodes.enroll'), ('datacenter-admin','nodes.enroll');

CREATE TABLE node_bootstrap_enrollments (
    preflight_id uuid PRIMARY KEY,
    manifest_id text NOT NULL,
    host_id uuid NOT NULL UNIQUE REFERENCES host_connections(id),
    enrolled_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (preflight_id,manifest_id) REFERENCES node_bootstrap_stages(preflight_id,manifest_id)
);
