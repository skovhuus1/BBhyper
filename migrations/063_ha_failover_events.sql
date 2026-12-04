ALTER TABLE host_connections ADD COLUMN ha_event_cursor jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(ha_event_cursor) = 'object');

CREATE TABLE ha_failover_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    cluster_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    handoff_id uuid NOT NULL,
    generation numeric(20,0) NOT NULL CHECK (generation BETWEEN 2 AND 18446744073709551615),
    source_agent_id uuid NOT NULL,
    destination_agent_id uuid NOT NULL,
    automatic boolean NOT NULL,
    confirmed_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (source_agent_id <> destination_agent_id),
    UNIQUE (organization_id,cluster_id,vm_id,handoff_id,generation)
);
