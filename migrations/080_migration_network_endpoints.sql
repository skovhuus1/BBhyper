ALTER TABLE host_connections ADD COLUMN migration_network_endpoint jsonb
    CHECK (jsonb_typeof(migration_network_endpoint) IN ('object', 'null'));

INSERT INTO permissions (id) VALUES ('network.migration.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'network.migration.manage'),
    ('cluster-admin', 'network.migration.manage'),
    ('network-admin', 'network.migration.manage');
