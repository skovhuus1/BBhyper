CREATE TABLE resource_metric_samples (
    resource_id uuid NOT NULL REFERENCES host_resources (id) ON DELETE CASCADE,
    bucket timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    counters jsonb NOT NULL,
    PRIMARY KEY (resource_id, bucket)
);

CREATE INDEX resource_metric_samples_retention_idx ON resource_metric_samples (observed_at);

INSERT INTO permissions (id) VALUES ('metrics.read');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'metrics.read'),
    ('infrastructure-operator', 'metrics.read');
