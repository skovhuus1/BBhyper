CREATE TABLE node_bootstrap_stages (
    preflight_id uuid NOT NULL REFERENCES node_preflights(id),
    manifest_id text NOT NULL CHECK (manifest_id ~ '^[0-9a-f]{64}$'),
    actor_id uuid NOT NULL REFERENCES users(id),
    version text NOT NULL CHECK (version <> ''),
    channel text NOT NULL CHECK (channel IN ('stable','beta','development')),
    confirmed_at timestamptz NOT NULL DEFAULT now(),
    reused boolean NOT NULL,
    PRIMARY KEY (preflight_id,manifest_id)
);
