CREATE TABLE peer_replication_plans (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    source_host_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    source_store_id uuid NOT NULL,
    destination_host_id uuid NOT NULL,
    destination_store_id uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES users(id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    allow_live boolean NOT NULL,
    interval_minutes integer NOT NULL CHECK (interval_minutes BETWEEN 1 AND 525600),
    rpo_minutes integer NOT NULL CHECK (rpo_minutes BETWEEN 1 AND 525600),
    next_run_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    last_outcome text NOT NULL DEFAULT '',
    last_job_id uuid REFERENCES jobs(id) ON DELETE SET NULL,
    CHECK (source_host_id <> destination_host_id),
    FOREIGN KEY (source_host_id, organization_id) REFERENCES host_connections(id, organization_id) ON DELETE CASCADE,
    FOREIGN KEY (destination_host_id, organization_id) REFERENCES host_connections(id, organization_id) ON DELETE CASCADE,
    UNIQUE (organization_id, source_host_id, vm_id, destination_host_id, destination_store_id)
);

CREATE INDEX peer_replication_plans_due ON peer_replication_plans (next_run_at, available_at, id) WHERE enabled;
CREATE INDEX jobs_peer_replication_confirmed ON jobs (organization_id, host_id, (request->>'vmId'),
    (request->>'destinationHostId'), (request->>'destinationStoreId'), created_at DESC, id DESC)
    WHERE kind='vm.storage.replicate-peer' AND status='completed';
