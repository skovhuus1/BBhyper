INSERT INTO permissions (id) VALUES ('network.mirrors.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'network.mirrors.manage'),
    ('network-admin', 'network.mirrors.manage');
