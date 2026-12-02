INSERT INTO permissions (id) VALUES ('backups.create');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.create'),
    ('backup-admin', 'backups.create');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host'));

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create')
        AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required');

CREATE INDEX jobs_backup_creation_history ON jobs
    (organization_id,host_id,(request->>'repositoryId'),created_at DESC,id)
    WHERE kind='backup.create';
