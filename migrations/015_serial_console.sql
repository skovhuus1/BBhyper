INSERT INTO permissions (id) VALUES ('vms.console');

INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.console'),
    ('infrastructure-operator', 'vms.console'),
    ('support-technician', 'vms.console'),
    ('support-technician', 'inventory.read');
