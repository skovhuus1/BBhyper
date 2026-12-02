INSERT INTO permissions (id) VALUES ('vms.disk.resize');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.disk.resize'),
    ('storage-admin', 'vms.disk.resize'),
    ('storage-admin', 'inventory.read'),
    ('storage-admin', 'tasks.read');

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize') AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required');
