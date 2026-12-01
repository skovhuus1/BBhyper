CREATE TABLE node_bootstrap_pending_enrollments (
    preflight_id uuid PRIMARY KEY,
    manifest_id text NOT NULL,
    actor_id uuid NOT NULL REFERENCES users(id),
    version text NOT NULL,
    endpoint text NOT NULL,
    name text NOT NULL,
    datacenter text NOT NULL,
    cluster text NOT NULL,
    kernel text NOT NULL,
    credentials bytea NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    scheduled_at timestamptz,
    last_attempt timestamptz NOT NULL DEFAULT (now() - interval '30 seconds'),
    last_kernel text NOT NULL DEFAULT '',
    FOREIGN KEY (preflight_id,manifest_id) REFERENCES node_bootstrap_stages(preflight_id,manifest_id)
);
CREATE INDEX node_bootstrap_pending_probe ON node_bootstrap_pending_enrollments (last_attempt,preflight_id);
