ALTER TABLE vm_storage_move_runs DROP CONSTRAINT vm_storage_move_runs_destination_check;
ALTER TABLE vm_storage_move_runs ADD CONSTRAINT vm_storage_move_runs_destination_check
    CHECK (destination ~ '^[1-9][0-9]{0,19}$' OR
           destination ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$');

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,
    (CASE WHEN kind='vm.filesystem.restore' THEN request->>'sourceVmId'
          WHEN kind='backup.restore' THEN request->>'replaceVmId' ELSE request->>'vmId' END))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot','vm.filesystem.restore')
        AND status IN ('queued','running','retrying'))
    OR (kind IN ('vm.delete','vm.filesystem.restore') AND status='recovery_required')
    OR (kind='vm.storage.move' AND (request->>'live'='true' OR request ? 'destinationStorageId' OR request->>'fileSource'='true') AND status='recovery_required')
    OR (kind='backup.restore' AND request ? 'replaceVmId' AND status IN ('queued','running','retrying','recovery_required'));
