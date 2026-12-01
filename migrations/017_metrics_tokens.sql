INSERT INTO permissions (id) VALUES ('metrics.export'), ('metrics.tokens.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES ('super-admin', 'metrics.tokens.manage');

CREATE TABLE api_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    created_by uuid NOT NULL REFERENCES users (id),
    permission_id text NOT NULL REFERENCES permissions (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    token_digest bytea NOT NULL UNIQUE CHECK (octet_length(token_digest) = 32),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (expires_at > created_at)
);

CREATE INDEX api_tokens_org_permission_idx ON api_tokens (organization_id, permission_id, created_at DESC);
