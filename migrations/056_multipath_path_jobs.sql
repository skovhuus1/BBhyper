INSERT INTO permissions (id) VALUES ('storage.multipath.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'storage.multipath.manage'),
    ('storage-admin', 'storage.multipath.manage');

CREATE UNIQUE INDEX jobs_active_multipath_change ON jobs (host_id, (request->>'wwid'))
    WHERE kind='storage.multipath.path' AND status IN ('queued','running','retrying','recovery_required');
