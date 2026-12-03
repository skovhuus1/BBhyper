INSERT INTO permissions (id) VALUES ('storage.zfs.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'storage.zfs.manage'),
    ('storage-admin', 'storage.zfs.manage');

CREATE UNIQUE INDEX jobs_active_zfs_change ON jobs (host_id, (request->>'poolGuid'), (request->>'datasetGuid'))
    WHERE kind='storage.zfs.dataset.change' AND status IN ('queued','running','retrying','recovery_required');
