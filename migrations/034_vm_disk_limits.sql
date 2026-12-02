INSERT INTO permissions (id) VALUES ('vms.disk.limits');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.disk.limits'),
    ('storage-admin', 'vms.disk.limits');

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits') AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required');
