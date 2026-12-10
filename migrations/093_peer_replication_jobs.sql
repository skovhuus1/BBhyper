INSERT INTO permissions (id) VALUES ('vms.storage.replicate.peer');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.storage.replicate.peer'),
    ('datacenter-admin', 'vms.storage.replicate.peer');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host','zfs_scrub_on_host','vm_storage_move_on_host',
     'vm_storage_move_paused','host_restart_waiting','quorum_membership_recovery','filesystem_snapshot_on_host',
     'filesystem_restore_on_host','backup_retention_on_host','backup_file_prepare_on_host',
     'vm_shutdown_dispatching','vm_shutdown_accepted','vm_shutdown_requested','vm_replication_on_host',
     'vm_peer_replication_capture','vm_peer_replication_transfer'));

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,
    (CASE WHEN kind='vm.filesystem.restore' THEN request->>'sourceVmId'
          WHEN kind='backup.restore' THEN request->>'replaceVmId' ELSE request->>'vmId' END))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot','vm.filesystem.restore','vm.storage.replicate')
        AND status IN ('queued','running','retrying'))
    OR (kind IN ('vm.delete','vm.filesystem.restore','vm.storage.replicate') AND status='recovery_required')
    OR (kind='vm.storage.replicate-peer' AND phase<>'vm_peer_replication_transfer'
        AND status IN ('queued','running','retrying','recovery_required'))
    OR (kind='vm.storage.move' AND (request->>'live'='true' OR request ? 'destinationStorageId' OR request->>'fileSource'='true') AND status='recovery_required')
    OR (kind='backup.restore' AND request ? 'replaceVmId' AND status IN ('queued','running','retrying','recovery_required'));

CREATE UNIQUE INDEX jobs_active_peer_replica_target ON jobs (organization_id,host_id,
    (request->>'vmId'),(request->>'destinationHostId'),(request->>'destinationStoreId'))
    WHERE kind='vm.storage.replicate-peer' AND status IN ('queued','running','retrying','recovery_required');

CREATE INDEX jobs_peer_replication_history ON jobs (organization_id,host_id,
    (request->>'vmId'),created_at DESC,id DESC) WHERE kind='vm.storage.replicate-peer';
