INSERT INTO permissions (id) VALUES ('hosts.support.download');

INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'hosts.support.download'),
    ('infrastructure-operator', 'hosts.support.download');

CREATE INDEX jobs_support_host_idx ON jobs (organization_id, host_id, id);
