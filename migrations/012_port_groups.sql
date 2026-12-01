INSERT INTO permissions (id) VALUES ('network.portgroups.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'network.portgroups.manage'),
    ('network-admin', 'network.portgroups.manage'),
    ('network-admin', 'inventory.read'),
    ('network-admin', 'tasks.read');
