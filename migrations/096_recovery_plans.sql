CREATE TABLE recovery_plans (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations(id),
    primary_datacenter_id uuid NOT NULL,
    secondary_datacenter_id uuid NOT NULL,
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    configuration jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (primary_datacenter_id <> secondary_datacenter_id),
    UNIQUE (id, organization_id),
    FOREIGN KEY (primary_datacenter_id, organization_id) REFERENCES datacenters(id, organization_id),
    FOREIGN KEY (secondary_datacenter_id, organization_id) REFERENCES datacenters(id, organization_id)
);

CREATE INDEX recovery_plans_org ON recovery_plans (organization_id, updated_at DESC, id);

CREATE TABLE recovery_plan_runs (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    plan_id uuid NOT NULL,
    plan_revision uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES users(id),
    configuration jsonb NOT NULL,
    status text NOT NULL DEFAULT 'running' CHECK (status IN ('running','completed','failed')),
    available_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    actual_rpo_seconds bigint,
    rpo_target_met boolean,
    actual_rto_seconds bigint,
    rto_target_met boolean,
    FOREIGN KEY (plan_id, organization_id) REFERENCES recovery_plans(id, organization_id)
);

CREATE UNIQUE INDEX recovery_plan_active_run ON recovery_plan_runs (plan_id) WHERE status='running';
CREATE INDEX recovery_plan_runs_due ON recovery_plan_runs (available_at, id) WHERE status='running';
CREATE INDEX recovery_plan_runs_history ON recovery_plan_runs (organization_id, plan_id, started_at DESC, id DESC);

CREATE TABLE recovery_plan_run_steps (
    run_id uuid NOT NULL REFERENCES recovery_plan_runs(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    host_id uuid NOT NULL,
    job_id uuid NOT NULL UNIQUE,
    request jsonb NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','queued','completed','failed','skipped')),
    error_code text NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, position)
);
