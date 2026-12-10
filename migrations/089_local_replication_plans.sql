INSERT INTO role_permissions (role_id, permission_id) VALUES ('datacenter-admin', 'vms.storage.replicate');

CREATE TABLE local_replication_plans (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    host_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    destination_pool_guid text NOT NULL CHECK (destination_pool_guid ~ '^[0-9]{1,20}$'),
    actor_id uuid NOT NULL REFERENCES users(id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    interval_minutes integer NOT NULL CHECK (interval_minutes > 0),
    rpo_minutes integer NOT NULL CHECK (rpo_minutes > 0),
    next_run_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    last_outcome text NOT NULL DEFAULT '',
    last_job_id uuid REFERENCES jobs(id) ON DELETE SET NULL,
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections(id,organization_id) ON DELETE CASCADE,
    UNIQUE (organization_id,host_id,vm_id,destination_pool_guid)
);

CREATE INDEX local_replication_plans_due ON local_replication_plans (next_run_at, available_at, id) WHERE enabled;
