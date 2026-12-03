CREATE TABLE vm_storage_policies (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    revision bigint NOT NULL CHECK (revision > 0),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    requirements jsonb NOT NULL CHECK (jsonb_typeof(requirements) = 'object'),
    archived_at timestamptz
);

CREATE UNIQUE INDEX vm_storage_policies_active_name
    ON vm_storage_policies (organization_id, lower(name))
    WHERE archived_at IS NULL;
