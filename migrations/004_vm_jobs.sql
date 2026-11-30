INSERT INTO permissions (id) VALUES ('vms.create');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.create'),
    ('infrastructure-operator', 'vms.create');

ALTER TABLE host_connections ADD UNIQUE (id, organization_id);

CREATE TABLE jobs (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    host_id uuid NOT NULL,
    kind text NOT NULL,
    request jsonb NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN
        ('queued', 'running', 'retrying', 'completed', 'failed', 'recovery_required')),
    result jsonb,
    error_code text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    FOREIGN KEY (host_id, organization_id) REFERENCES host_connections (id, organization_id),
    CHECK ((status = 'running') = (lease_token IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX jobs_org_created_idx ON jobs (organization_id, created_at DESC, id);
CREATE INDEX jobs_claim_idx ON jobs (kind, available_at, id) WHERE status IN ('queued','running','retrying');

CREATE TABLE job_events (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    job_id uuid NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    status text NOT NULL,
    detail text NOT NULL DEFAULT '',
    occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX job_events_job_idx ON job_events (job_id, sequence);
