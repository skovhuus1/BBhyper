INSERT INTO permissions (id) VALUES ('media.import');
INSERT INTO role_permissions (role_id, permission_id) VALUES ('super-admin', 'media.import');

ALTER TABLE jobs ADD COLUMN progress jsonb;

CREATE TABLE iso_job_sources (
    job_id uuid PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    ciphertext bytea NOT NULL
);
