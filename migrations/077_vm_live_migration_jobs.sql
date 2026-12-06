ALTER TABLE jobs ADD COLUMN live_migration_checkpoint jsonb;
ALTER TABLE jobs ADD CONSTRAINT jobs_live_migration_checkpoint_check CHECK (
    live_migration_checkpoint IS NULL OR
    (kind='vm.host.live_migrate' AND jsonb_typeof(live_migration_checkpoint)='object')
);

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host','zfs_scrub_on_host','vm_storage_move_on_host',
     'vm_storage_move_paused','host_restart_waiting','quorum_membership_recovery','filesystem_snapshot_on_host',
     'filesystem_restore_on_host','backup_retention_on_host','vm_live_migration_on_host'));

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,
    (CASE WHEN kind='vm.filesystem.restore' THEN request->>'sourceVmId' ELSE request->>'vmId' END))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot','vm.filesystem.restore','vm.host.live_migrate')
        AND status IN ('queued','running','retrying'))
    OR (kind IN ('vm.delete','vm.filesystem.restore','vm.host.live_migrate') AND status='recovery_required')
    OR (kind='vm.storage.move' AND request->>'live'='true' AND status='recovery_required');
