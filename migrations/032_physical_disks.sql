ALTER TABLE host_connections
    ADD COLUMN physical_disks jsonb,
    ADD COLUMN physical_disks_observed_at timestamptz,
    ADD COLUMN physical_disks_sample_id text,
    ADD COLUMN physical_disks_current boolean NOT NULL DEFAULT false;

INSERT INTO permissions (id) VALUES ('hardware.disks.read');

INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'hardware.disks.read'),
    ('storage-admin', 'hardware.disks.read');
