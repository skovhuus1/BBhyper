CREATE TABLE backup_namespace_members (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id uuid NOT NULL REFERENCES host_connections(id) ON DELETE CASCADE,
    repository_id uuid NOT NULL,
    repository_name text NOT NULL,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    access_level text NOT NULL CHECK (access_level IN ('reader','retention')),
    PRIMARY KEY (organization_id,host_id,repository_id,user_id)
);
CREATE INDEX backup_namespace_users ON backup_namespace_members (organization_id,user_id);
