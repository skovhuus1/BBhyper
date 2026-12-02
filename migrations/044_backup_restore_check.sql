INSERT INTO permissions (id) VALUES ('backups.test');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.test'),
    ('backup-admin', 'backups.test');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host','backup_check_on_host'));

CREATE INDEX jobs_backup_check_history ON jobs
    (organization_id,host_id,(request->>'repositoryId'),(request->>'pointId'),created_at DESC,id)
    WHERE kind='backup.check';

CREATE UNIQUE INDEX jobs_backup_check_active_host ON jobs (host_id)
    WHERE kind='backup.check' AND status IN ('queued','running','retrying');
