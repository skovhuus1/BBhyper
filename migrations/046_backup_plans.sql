CREATE TABLE backup_plans (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    host_id uuid NOT NULL,
    repository_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES users (id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    cron text NOT NULL CHECK (length(cron) BETWEEN 1 AND 128),
    restore_check jsonb,
    next_run_at timestamptz NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    last_outcome text NOT NULL DEFAULT '',
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections (id,organization_id) ON DELETE CASCADE,
    UNIQUE (organization_id,host_id,repository_id,vm_id)
);

CREATE INDEX backup_plans_due ON backup_plans (next_run_at, available_at, id) WHERE enabled;

CREATE TABLE backup_plan_runs (
    backup_job_id uuid PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    plan_id uuid NOT NULL REFERENCES backup_plans (id) ON DELETE CASCADE,
    restore_check jsonb,
    verify_job_id uuid UNIQUE REFERENCES jobs (id),
    check_job_id uuid UNIQUE REFERENCES jobs (id),
    status text NOT NULL DEFAULT 'running' CHECK (status IN ('running','completed','failed')),
    failure text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX backup_plan_runs_active ON backup_plan_runs (plan_id) WHERE status='running';
CREATE INDEX backup_plan_runs_recent ON backup_plan_runs (plan_id, created_at DESC, backup_job_id DESC);
