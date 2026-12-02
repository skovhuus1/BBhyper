CREATE TABLE hidden_external_isos (
    host_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    store_id text NOT NULL CHECK (store_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    relative_path text NOT NULL CHECK (octet_length(relative_path) BETWEEN 1 AND 3072),
    revision text NOT NULL CHECK (revision ~ '^[0-9a-f]{64}$'),
    hidden_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host_id, revision),
    FOREIGN KEY (host_id, organization_id) REFERENCES host_connections (id, organization_id) ON DELETE CASCADE
);
