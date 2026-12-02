INSERT INTO permissions (id) VALUES ('backups.read');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.read'),
    ('backup-admin', 'backups.read');
