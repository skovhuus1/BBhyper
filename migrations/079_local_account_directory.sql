INSERT INTO permissions (id) VALUES ('users.read'), ('users.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'users.read'),
    ('super-admin', 'users.manage'),
    ('auditor', 'users.read');
