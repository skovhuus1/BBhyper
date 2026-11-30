CREATE TABLE installation (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton)
);
INSERT INTO installation (singleton) VALUES (true);

CREATE TABLE organizations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (name <> ''),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    email text NOT NULL UNIQUE CHECK (email = lower(email)),
    password_hash text NOT NULL,
    disabled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE roles (
    id text PRIMARY KEY,
    name text NOT NULL UNIQUE
);
INSERT INTO roles (id, name) VALUES
    ('super-admin', 'Super Administrator'),
    ('datacenter-admin', 'Datacenter Administrator'),
    ('cluster-admin', 'Cluster Administrator'),
    ('infrastructure-operator', 'Infrastructure Operator'),
    ('backup-admin', 'Backup Administrator'),
    ('network-admin', 'Network Administrator'),
    ('storage-admin', 'Storage Administrator'),
    ('support-technician', 'Support Technician'),
    ('auditor', 'Auditor'),
    ('read-only', 'Read Only'),
    ('self-service', 'Self-Service User');

CREATE TABLE permissions (
    id text PRIMARY KEY
);
INSERT INTO permissions (id) VALUES
    ('inventory.read'), ('connections.manage'), ('features.read'),
    ('tasks.read'), ('audit.read'), ('vms.power'), ('containers.power');

CREATE TABLE role_permissions (
    role_id text NOT NULL REFERENCES roles (id),
    permission_id text NOT NULL REFERENCES permissions (id),
    PRIMARY KEY (role_id, permission_id)
);
INSERT INTO role_permissions (role_id, permission_id)
SELECT 'super-admin', id FROM permissions;
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('read-only', 'inventory.read'),
    ('read-only', 'features.read'),
    ('read-only', 'tasks.read'),
    ('auditor', 'inventory.read'),
    ('auditor', 'features.read'),
    ('auditor', 'audit.read'),
    ('infrastructure-operator', 'inventory.read'),
    ('infrastructure-operator', 'features.read'),
    ('infrastructure-operator', 'tasks.read'),
    ('infrastructure-operator', 'vms.power'),
    ('infrastructure-operator', 'containers.power');

CREATE TABLE role_assignments (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role_id text NOT NULL REFERENCES roles (id),
    scope_kind text NOT NULL CHECK (scope_kind IN (
        'organization', 'datacenter', 'cluster', 'host', 'vm', 'container', 'storage', 'backup-server'
    )),
    scope_id uuid NOT NULL,
    PRIMARY KEY (user_id, role_id, scope_kind, scope_id)
);

CREATE TABLE sessions (
    token_digest bytea PRIMARY KEY CHECK (octet_length(token_digest) = 32),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_expiration_index ON sessions (expires_at);

CREATE TABLE audit_logs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    action text NOT NULL,
    subject_id uuid,
    result text NOT NULL,
    occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_org_time_index ON audit_logs (organization_id, occurred_at DESC);
