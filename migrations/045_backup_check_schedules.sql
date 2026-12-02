CREATE TABLE backup_check_schedules (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    host_id uuid NOT NULL,
    repository_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES users (id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    interval_hours smallint NOT NULL CHECK (interval_hours BETWEEN 1 AND 744),
    options jsonb NOT NULL,
    next_run_at timestamptz NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    last_outcome text NOT NULL DEFAULT '',
    last_job_id uuid REFERENCES jobs (id) ON DELETE SET NULL,
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections (id,organization_id) ON DELETE CASCADE,
    UNIQUE (organization_id,host_id,repository_id,vm_id),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL))
);

CREATE INDEX backup_check_schedules_due ON backup_check_schedules (next_run_at,available_at,id) WHERE enabled;

CREATE TABLE backup_check_schedule_runs (
    schedule_id uuid NOT NULL REFERENCES backup_check_schedules (id) ON DELETE CASCADE,
    point_id uuid NOT NULL,
    manifest_sha256 text NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    job_id uuid UNIQUE REFERENCES jobs (id) ON DELETE SET NULL,
    PRIMARY KEY (schedule_id,point_id,manifest_sha256)
);
