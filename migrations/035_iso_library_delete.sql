INSERT INTO permissions (id) VALUES ('media.delete');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'media.delete'),
    ('storage-admin', 'media.delete');

CREATE INDEX jobs_iso_peer_source_idx ON jobs ((request#>>'{peer,hostId}'))
    WHERE kind='vm.create-with-media' AND status IN ('queued','running','retrying','recovery_required');
