INSERT INTO permissions (id) VALUES ('vms.storage.move');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.storage.move'),
    ('storage-admin', 'vms.storage.move');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host','zfs_scrub_on_host','vm_storage_move_on_host','vm_storage_move_paused'));

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create','vm.storage.move')
        AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required');

CREATE TABLE vm_storage_move_runs (
    job_id uuid PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
    destination text NOT NULL CHECK (destination ~ '^[1-9][0-9]{0,19}$'),
    generation integer NOT NULL DEFAULT 0 CHECK (generation >= 0)
);
