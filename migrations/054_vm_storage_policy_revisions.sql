CREATE TABLE vm_storage_policy_revisions (
    policy_id uuid NOT NULL REFERENCES vm_storage_policies (id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    requirements jsonb NOT NULL CHECK (jsonb_typeof(requirements) = 'object'),
    PRIMARY KEY (policy_id, revision)
);

INSERT INTO vm_storage_policy_revisions (policy_id, revision, name, requirements)
    SELECT id, revision, name, requirements FROM vm_storage_policies;
