INSERT INTO permissions (id) VALUES ('backups.copy');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'backups.copy'),
    ('backup-admin', 'backups.copy');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host'));

CREATE INDEX jobs_backup_copy_history ON jobs
    (organization_id,host_id,(request->>'repositoryId'),(request->>'pointId'),created_at DESC,id)
    WHERE kind='backup.copy';

ALTER TABLE backup_plans ADD COLUMN copy_repository_id uuid CHECK (copy_repository_id <> repository_id);
ALTER TABLE backup_plan_runs ADD COLUMN copy_repository_id uuid;
ALTER TABLE backup_plan_runs ADD COLUMN copy_job_id uuid UNIQUE REFERENCES jobs (id);
