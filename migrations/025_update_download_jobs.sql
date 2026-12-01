INSERT INTO permissions (id) VALUES ('updates.manage');
INSERT INTO role_permissions (role_id,permission_id) VALUES ('super-admin','updates.manage');

ALTER TABLE jobs ALTER COLUMN host_id DROP NOT NULL;
ALTER TABLE jobs ADD CONSTRAINT jobs_host_scope CHECK ((host_id IS NULL) = (kind = 'update.download'));
ALTER TABLE jobs DROP CONSTRAINT jobs_status_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_status_check CHECK (status IN
    ('queued','running','retrying','completed','failed','recovery_required','canceled'));

ALTER TABLE alerts ALTER COLUMN host_id DROP NOT NULL;
ALTER TABLE alerts ADD CONSTRAINT alerts_host_scope CHECK (host_id IS NOT NULL OR kind = 'job.failed');
