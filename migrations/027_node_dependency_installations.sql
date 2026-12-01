CREATE TABLE node_dependency_installations (
    preflight_id uuid NOT NULL REFERENCES node_preflights(id),
    manifest_id text NOT NULL CHECK (manifest_id ~ '^[0-9a-f]{64}$'),
    actor_id uuid NOT NULL REFERENCES users(id),
    installed_at timestamptz NOT NULL DEFAULT now(),
    packages jsonb NOT NULL CHECK (jsonb_typeof(packages) = 'array'),
    cache_reused boolean NOT NULL,
    resumed boolean NOT NULL,
    PRIMARY KEY (preflight_id,manifest_id)
);
