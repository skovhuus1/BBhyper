DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,
    (CASE WHEN kind='vm.filesystem.restore' THEN request->>'sourceVmId'
          WHEN kind='backup.restore' THEN request->>'replaceVmId' ELSE request->>'vmId' END))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot','vm.filesystem.restore')
        AND status IN ('queued','running','retrying'))
    OR (kind IN ('vm.delete','vm.filesystem.restore') AND status='recovery_required')
    OR (kind='vm.storage.move' AND request->>'live'='true' AND status='recovery_required')
    OR (kind='backup.restore' AND request ? 'replaceVmId' AND status IN ('queued','running','retrying','recovery_required'));
