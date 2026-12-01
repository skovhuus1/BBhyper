CREATE TABLE host_update_installations (
    host_id uuid NOT NULL REFERENCES host_connections(id) ON DELETE CASCADE,
    plan_id text NOT NULL,
    manifest_id text NOT NULL,
    channel text NOT NULL CHECK (channel IN ('stable','beta','development')),
    previous_version text NOT NULL,
    version text NOT NULL,
    kernel text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (host_id,plan_id)
);
CREATE INDEX host_update_installations_recent ON host_update_installations (host_id,observed_at DESC);
