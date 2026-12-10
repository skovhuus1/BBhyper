INSERT INTO permissions (id) VALUES ('storage.local.manage');

INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'storage.local.manage'),
    ('storage-admin', 'storage.local.manage');

CREATE UNIQUE INDEX jobs_active_local_datastore_change ON jobs(host_id)
    WHERE kind='storage.local.change' AND status IN ('queued','running','retrying','recovery_required');
