INSERT INTO permissions (id) VALUES ('vms.ownership.register');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.ownership.register'),
    ('cluster-admin', 'vms.ownership.register');

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,
    (CASE WHEN kind='vm.filesystem.restore' THEN request->>'sourceVmId' ELSE request->>'vmId' END))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot','vm.filesystem.restore','vm.host.live_migrate','vm.ownership.register')
        AND status IN ('queued','running','retrying'))
    OR (kind IN ('vm.delete','vm.filesystem.restore','vm.host.live_migrate','vm.ownership.register') AND status='recovery_required')
    OR (kind='vm.storage.move' AND request->>'live'='true' AND status='recovery_required');
