INSERT INTO permissions (id) VALUES ('vms.storage.live_move');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.storage.live_move'),
    ('cluster-admin', 'vms.storage.live_move'),
    ('cluster-admin', 'inventory.read'),
    ('cluster-admin', 'tasks.read')
ON CONFLICT DO NOTHING;

ALTER TABLE jobs ADD COLUMN storage_move_cancel_requested boolean NOT NULL DEFAULT false;

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create','vm.storage.move')
        AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required')
    OR (kind='vm.storage.move' AND request->>'live'='true' AND status='recovery_required');
