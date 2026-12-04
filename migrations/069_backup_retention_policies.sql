CREATE TABLE backup_retention_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    host_id uuid NOT NULL,
    repository_id uuid NOT NULL,
    vm_id uuid,
    actor_id uuid NOT NULL REFERENCES users (id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    cron text NOT NULL,
    policy jsonb NOT NULL,
    reclaim_blocks boolean NOT NULL,
    next_run_at timestamptz NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    last_outcome text NOT NULL DEFAULT '',
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections (id,organization_id) ON DELETE CASCADE,
    UNIQUE NULLS NOT DISTINCT (organization_id,host_id,repository_id,vm_id),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK (COALESCE(policy->>'vmId','') = COALESCE(vm_id::text,''))
);

CREATE INDEX backup_retention_policies_due ON backup_retention_policies (next_run_at,available_at,id) WHERE enabled;

CREATE TABLE backup_retention_policy_runs (
    policy_id uuid NOT NULL REFERENCES backup_retention_policies (id) ON DELETE CASCADE,
    scheduled_at timestamptz NOT NULL,
    actor_id uuid NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expiry_job_id uuid UNIQUE NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    collection_job_id uuid UNIQUE REFERENCES jobs (id) ON DELETE SET NULL,
    reclaim_blocks boolean NOT NULL,
    status text NOT NULL DEFAULT 'running' CHECK (status IN ('running','completed','failed','recovery_required')),
    failure text NOT NULL DEFAULT '',
    finished_at timestamptz,
    CHECK ((status IN ('completed','failed')) = (finished_at IS NOT NULL)),
    PRIMARY KEY (policy_id,scheduled_at)
);

CREATE INDEX backup_retention_policy_runs_active ON backup_retention_policy_runs (created_at,policy_id,scheduled_at)
    WHERE status IN ('running','recovery_required');
