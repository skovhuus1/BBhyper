INSERT INTO permissions (id) VALUES ('backups.tape.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.tape.manage'),
    ('backup-admin', 'backups.tape.manage');
