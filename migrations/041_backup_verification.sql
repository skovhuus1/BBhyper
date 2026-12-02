INSERT INTO permissions (id) VALUES ('backups.verify');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.verify'),
    ('backup-admin', 'backups.verify');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host'));

CREATE INDEX jobs_backup_verification_history ON jobs
    (organization_id,host_id,(request->>'repositoryId'),(request->>'pointId'),created_at DESC,id)
    WHERE kind='backup.verify';
