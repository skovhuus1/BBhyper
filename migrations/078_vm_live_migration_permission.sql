INSERT INTO permissions (id) VALUES ('vms.migrate.live');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.migrate.live'),
    ('cluster-admin', 'vms.migrate.live');
